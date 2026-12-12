package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultIsValid(t *testing.T) {
	if err := Default().Validate(); err != nil {
		t.Fatalf("default config is invalid: %v", err)
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "webcamd.ini")
	cfg := Default()
	cfg.Camera.Width = 1920
	cfg.Camera.Height = 1080
	cfg.Camera.Bitrate = "8M"
	cfg.Network.Enabled = true
	cfg.Network.SSID = "test-net"
	cfg.Network.Password = "p@ss;word#with spaces"
	cfg.Network.CheckHost = "192.168.0.30"
	cfg.Motion.CooldownSeconds = 15

	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("config mode = %04o, want 0600", info.Mode().Perm())
	}

	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Camera.Width != 1920 || loaded.Camera.Height != 1080 || loaded.Camera.Bitrate != "8M" {
		t.Fatalf("camera did not round-trip: %+v", loaded.Camera)
	}
	if loaded.Network.Password != "p@ss;word#with spaces" || loaded.Network.SSID != "test-net" {
		t.Fatalf("network did not round-trip: %+v", loaded.Network)
	}
	if loaded.Motion.CooldownSeconds != 15 {
		t.Fatalf("motion did not round-trip: %+v", loaded.Motion)
	}
}

func TestInvalidConfigRejected(t *testing.T) {
	cfg := Default()
	cfg.Camera.Width = 0
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected validation error for width=0")
	}

	cfg = Default()
	cfg.Storage.Port = 0
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected validation error for port=0")
	}

	cfg = Default()
	cfg.Network.Enabled = true
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected validation error for enabled network without SSID")
	}
}

func TestSetValidatesAndUpdates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "webcamd.ini")
	if err := Default().Save(path); err != nil {
		t.Fatal(err)
	}
	if err := Set(path, "camera", "width", "1920"); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Camera.Width != 1920 {
		t.Fatalf("width = %d, want 1920", cfg.Camera.Width)
	}
	if err := Set(path, "camera", "width", "not-a-number"); err == nil {
		t.Fatal("expected invalid value to be rejected")
	}
}

func TestSetCanAddKnownKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "webcamd.ini")
	if err := Default().Save(path); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data = []byte(strings.ReplaceAll(string(data), "frame_timeout_seconds = 10\n", ""))
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Set(path, "motion", "frame_timeout_seconds", "12"); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Motion.FrameTimeoutSeconds != 12 {
		t.Fatalf("frame timeout = %d, want 12", cfg.Motion.FrameTimeoutSeconds)
	}
	if err := Set(path, "motion", "not_a_real_key", "1"); err == nil {
		t.Fatal("unknown key should be rejected")
	}
}
