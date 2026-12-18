package uploader

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gowebcam/internal/config"
	"gowebcam/internal/network"
)

func testUploader(t *testing.T, dir string) *Uploader {
	t.Helper()
	cfg := config.Default()
	cfg.Recording.Directory = dir
	cfg.Storage.StateFile = filepath.Join(dir, "state", "state.json")
	cfg.Recording.KeepLocalDays = 1
	cfg.Recording.FreeSpace = "0MB"
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	u, err := New(cfg, log, network.New(cfg, log))
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestScanRegistersRecordings(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"2026-01-01_10-00-00.mp4", "2026-01-01_10-10-00.mp4"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("data"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "ignore.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	u := testUploader(t, dir)
	if err := u.Scan(); err != nil {
		t.Fatal(err)
	}
	if len(u.state.Files) != 2 {
		t.Fatalf("registered %d files, want 2", len(u.state.Files))
	}
	for name, f := range u.state.Files {
		if f.Status != StatusPending {
			t.Errorf("%s status = %q, want pending", name, f.Status)
		}
	}
}

func TestCleanupRemovesOldUploadedCopies(t *testing.T) {
	dir := t.TempDir()
	oldName := "2026-01-01_10-00-00.mp4"
	pendingName := "2026-01-01_10-10-00.mp4"
	for _, name := range []string{oldName, pendingName} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("data"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	u := testUploader(t, dir)
	if err := u.Scan(); err != nil {
		t.Fatal(err)
	}

	u.mu.Lock()
	u.state.Files[oldName].Status = StatusUploaded
	u.state.Files[oldName].UploadedAt = time.Now().Add(-48 * time.Hour)
	if err := u.saveLocked(); err != nil {
		u.mu.Unlock()
		t.Fatal(err)
	}
	u.mu.Unlock()

	u.Cleanup()

	if _, err := os.Stat(filepath.Join(dir, oldName)); !os.IsNotExist(err) {
		t.Fatalf("old uploaded file still exists (err=%v)", err)
	}
	if _, err := os.Stat(filepath.Join(dir, pendingName)); err != nil {
		t.Fatalf("pending file was removed: %v", err)
	}
	if !u.state.Files[oldName].LocalDeleted {
		t.Fatal("state did not record local deletion")
	}

	u2 := testUploader(t, dir)
	if !u2.state.Files[oldName].LocalDeleted {
		t.Fatal("local deletion did not persist")
	}
}

func TestScanIgnoresSubdirectories(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".inprogress", "session-1"), 0o755); err != nil {
		t.Fatal(err)
	}
	u := testUploader(t, dir)
	if err := u.Scan(); err != nil {
		t.Fatal(err)
	}
	if len(u.state.Files) != 0 {
		t.Fatalf("registered %d files from subdirectory", len(u.state.Files))
	}
}

func TestUploadingStateIsResetOnLoad(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state", "state.json")
	if err := os.MkdirAll(filepath.Dir(statePath), 0o755); err != nil {
		t.Fatal(err)
	}
	data := `{"version":1,"files":{"x.mp4":{"name":"x.mp4","status":"uploading"}}}`
	if err := os.WriteFile(statePath, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Recording.Directory = dir
	cfg.Storage.StateFile = statePath
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	u, err := New(cfg, log, network.New(cfg, log))
	if err != nil {
		t.Fatal(err)
	}
	if got := u.state.Files["x.mp4"].Status; got != StatusPending {
		t.Fatalf("status after load = %q, want pending", got)
	}
}

func TestMissingLocalCopyIsNotRetried(t *testing.T) {
	dir := t.TempDir()
	u := testUploader(t, dir)
	u.mu.Lock()
	u.state.Files["gone.mp4"] = &File{Name: "gone.mp4", Status: StatusPending}
	if err := u.saveLocked(); err != nil {
		u.mu.Unlock()
		t.Fatal(err)
	}
	u.mu.Unlock()

	if name, ok := u.nextEligible(); ok {
		t.Fatalf("missing file %q was considered eligible", name)
	}
	if !u.state.Files["gone.mp4"].LocalDeleted {
		t.Fatal("missing local file was not marked LocalDeleted")
	}
	if len(u.Pending()) != 0 {
		t.Fatalf("Pending() still contains missing files: %v", u.Pending())
	}
}
