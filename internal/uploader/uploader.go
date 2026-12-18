package uploader

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"gowebcam/internal/config"
	"gowebcam/internal/disk"
	"gowebcam/internal/network"
)

const (
	StatusPending    = "pending"
	StatusUploading  = "uploading"
	StatusUploaded   = "uploaded"
	StatusFailed     = "failed"
	stateVersion     = 1
	remotePartSuffix = ".part"

	reconcileInterval = 5 * time.Minute
	retryMinInterval  = 10 * time.Second
)

type File struct {
	Name         string    `json:"name"`
	Size         int64     `json:"size"`
	Status       string    `json:"status"`
	Attempts     int       `json:"attempts,omitempty"`
	LastError    string    `json:"last_error,omitempty"`
	UploadedAt   time.Time `json:"uploaded_at,omitempty"`
	NextAttempt  time.Time `json:"next_attempt,omitempty"`
	RemoteSize   int64     `json:"remote_size,omitempty"`
	LocalDeleted bool      `json:"local_deleted,omitempty"`
}

type State struct {
	Version int              `json:"version"`
	Files   map[string]*File `json:"files"`
}

type Uploader struct {
	cfg *config.Config
	log *slog.Logger
	net *network.Manager

	mu            sync.Mutex
	state         *State
	notify        chan struct{}
	lastReconcile time.Time
	netFailures   int
}

func New(cfg *config.Config, log *slog.Logger, netMgr *network.Manager) (*Uploader, error) {
	u := &Uploader{
		cfg:    cfg,
		log:    log,
		net:    netMgr,
		notify: make(chan struct{}, 1),
	}
	if err := u.loadState(); err != nil {
		return nil, err
	}
	return u, nil
}

func (u *Uploader) loadState() error {
	u.state = &State{Version: stateVersion, Files: map[string]*File{}}
	data, err := os.ReadFile(u.cfg.Storage.StateFile)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if len(data) == 0 {
		return nil
	}
	var st State
	if err := json.Unmarshal(data, &st); err != nil {
		corrupt := u.cfg.Storage.StateFile + ".corrupt-" + time.Now().Format("20060102-150405")
		_ = os.Rename(u.cfg.Storage.StateFile, corrupt)
		u.log.Warn("state file was corrupt; starting with an empty state",
			"path", u.cfg.Storage.StateFile, "backup", corrupt, "error", err)
		return nil
	}
	if st.Files == nil {
		st.Files = map[string]*File{}
	}
	st.Version = stateVersion
	for _, f := range st.Files {
		// An upload cannot still be in flight at startup; whatever was left
		// mid-transfer is retried.
		if f.Status == StatusUploading {
			f.Status = StatusPending
			f.NextAttempt = time.Time{}
		}
	}
	u.state = &st
	return nil
}

func (u *Uploader) saveLocked() error {
	if err := os.MkdirAll(filepath.Dir(u.cfg.Storage.StateFile), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(u.state, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := u.cfg.Storage.StateFile + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, u.cfg.Storage.StateFile)
}

func (u *Uploader) Notify() {
	select {
	case u.notify <- struct{}{}:
	default:
	}
}

// Enqueue registers a newly finalized recording. Scan would find it anyway,
// but this makes the upload happen promptly.
func (u *Uploader) Enqueue(filePath string) {
	name := filepath.Base(filePath)
	info, err := os.Stat(filePath)
	if err != nil {
		u.log.Warn("enqueue stat failed", "file", filePath, "error", err)
		return
	}
	u.mu.Lock()
	f := u.state.Files[name]
	if f == nil {
		f = &File{Name: name}
		u.state.Files[name] = f
	}
	f.Size = info.Size()
	if f.Status == "" {
		f.Status = StatusPending
	}
	_ = u.saveLocked()
	u.mu.Unlock()
	u.Notify()
}

// Scan adds any recordings that are not in the state file yet.
func (u *Uploader) Scan() error {
	entries, err := os.ReadDir(u.cfg.Recording.Directory)
	if err != nil {
		return err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	changed := false
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".mp4") || strings.HasPrefix(name, ".") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		f := u.state.Files[name]
		if f == nil {
			f = &File{Name: name, Status: StatusPending, Size: info.Size()}
			u.state.Files[name] = f
			changed = true
			continue
		}
		if f.Size != info.Size() {
			f.Size = info.Size()
			changed = true
		}
		if f.LocalDeleted {
			f.LocalDeleted = false
			changed = true
		}
		if f.Status == "" {
			f.Status = StatusPending
			changed = true
		}
	}
	if changed {
		return u.saveLocked()
	}
	return nil
}

func (u *Uploader) Run(ctx context.Context) error {
	if err := u.Scan(); err != nil {
		u.log.Warn("initial recording scan failed", "error", err)
	}
	u.reconcile(ctx)

	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-u.notify:
		case <-ticker.C:
		}

		if err := u.Scan(); err != nil {
			u.log.Warn("recording scan failed", "error", err)
		}
		if time.Since(u.lastReconcile) >= reconcileInterval {
			u.reconcile(ctx)
		}
		u.Cleanup()

		name, ok := u.nextEligible()
		if !ok {
			continue
		}
		if err := u.UploadOne(ctx, name); err != nil {
			u.log.Warn("upload failed", "file", name, "error", err)
		}
	}
}

func (u *Uploader) nextEligible() (string, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	names := make([]string, 0, len(u.state.Files))
	for name := range u.state.Files {
		names = append(names, name)
	}
	sort.Strings(names)
	now := time.Now()
	for _, name := range names {
		f := u.state.Files[name]
		if f.LocalDeleted || (f.Status != StatusPending && f.Status != StatusFailed) {
			continue
		}
		if !f.NextAttempt.IsZero() && now.Before(f.NextAttempt) {
			continue
		}
		if _, err := os.Stat(filepath.Join(u.cfg.Recording.Directory, name)); err != nil {
			// The local copy was removed (for example by an operator). There
			// is nothing left to upload, so stop retrying it.
			f.LocalDeleted = true
			f.LastError = "local file missing: " + err.Error()
			_ = u.saveLocked()
			continue
		}
		return name, true
	}
	return "", false
}

func (u *Uploader) UploadOne(ctx context.Context, name string) error {
	u.mu.Lock()
	f := u.state.Files[name]
	if f == nil {
		u.mu.Unlock()
		return fmt.Errorf("unknown file %q", name)
	}
	if f.Status == StatusUploading {
		u.mu.Unlock()
		return nil
	}
	f.Status = StatusUploading
	f.LastError = ""
	_ = u.saveLocked()
	localPath := filepath.Join(u.cfg.Recording.Directory, name)
	size := f.Size
	u.mu.Unlock()

	fail := func(err error) error {
		u.mu.Lock()
		f.Attempts++
		f.Status = StatusFailed
		f.LastError = err.Error()
		f.NextAttempt = time.Now().Add(u.backoff(f.Attempts))
		_ = u.saveLocked()
		u.mu.Unlock()

		if network.IsNetworkError(err) && ctx.Err() == nil {
			u.netFailures++
			if u.netFailures >= u.cfg.Network.ReconnectAfterFailures {
				u.log.Warn("upload network failure threshold reached", "failures", u.netFailures)
				if recErr := u.net.Recover(ctx); recErr != nil {
					u.log.Warn("network recovery failed", "error", recErr)
				}
			}
		} else if ctx.Err() == nil {
			u.netFailures = 0
		}
		return err
	}

	file, err := os.Open(localPath)
	if err != nil {
		return fail(err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return fail(err)
	}
	if info.Size() != size {
		size = info.Size()
	}

	conn, err := u.dial(ctx)
	if err != nil {
		return fail(err)
	}
	defer conn.Close()

	// Abort an in-flight transfer when the daemon is shutting down instead of
	// making systemd wait for a slow uplink.
	uploadStop := make(chan struct{})
	defer close(uploadStop)
	go func() {
		select {
		case <-ctx.Done():
			if conn.netConn != nil {
				_ = conn.netConn.Close()
			}
		case <-uploadStop:
		}
	}()

	remoteDir, err := u.ensureRemoteDir(conn)
	if err != nil {
		return fail(err)
	}

	finalPath := path.Join(remoteDir, name)
	if remoteInfo, err := conn.sftp.Stat(finalPath); err == nil && remoteInfo.Size() == size {
		u.markUploaded(name, size)
		return nil
	}

	tmpPath := finalPath + remotePartSuffix
	_ = conn.sftp.Remove(tmpPath)

	remote, err := conn.sftp.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return fail(err)
	}

	u.log.Info("uploading recording", "file", name, "size", size)
	if conn.netConn != nil {
		_ = conn.netConn.SetDeadline(time.Now().Add(2 * time.Hour))
		defer conn.netConn.SetDeadline(time.Time{})
	}
	localHash := sha256.New()
	progress := &progressReader{r: file, name: name, total: size, log: u.log}
	written, copyErr := io.Copy(io.MultiWriter(remote, localHash), progress)
	closeErr := remote.Close()
	if copyErr != nil {
		_ = conn.sftp.Remove(tmpPath)
		return fail(copyErr)
	}
	if closeErr != nil {
		_ = conn.sftp.Remove(tmpPath)
		return fail(closeErr)
	}
	if written != size {
		_ = conn.sftp.Remove(tmpPath)
		return fail(fmt.Errorf("short upload: wrote %d of %d bytes", written, size))
	}

	if err := conn.sftp.PosixRename(tmpPath, finalPath); err != nil {
		_ = conn.sftp.Remove(finalPath)
		if err2 := conn.sftp.Rename(tmpPath, finalPath); err2 != nil {
			_ = conn.sftp.Remove(tmpPath)
			return fail(fmt.Errorf("rename %s: %v (fallback: %v)", finalPath, err, err2))
		}
	}

	remoteInfo, err := conn.sftp.Stat(finalPath)
	if err != nil {
		return fail(fmt.Errorf("stat uploaded file: %w", err))
	}
	if remoteInfo.Size() != size {
		return fail(fmt.Errorf("remote size mismatch: got %d, want %d", remoteInfo.Size(), size))
	}

	if strings.EqualFold(u.cfg.Storage.Verify, "sha256") {
		if err := verifyRemoteSHA256(conn.ssh, finalPath, hex.EncodeToString(localHash.Sum(nil))); err != nil {
			return fail(err)
		}
	}

	u.markUploaded(name, size)
	u.log.Info("uploaded recording", "file", name, "size", size)
	return nil
}

func (u *Uploader) markUploaded(name string, size int64) {
	u.mu.Lock()
	defer u.mu.Unlock()
	f := u.state.Files[name]
	if f == nil {
		return
	}
	f.Status = StatusUploaded
	f.Size = size
	f.RemoteSize = size
	f.Attempts = 0
	f.LastError = ""
	f.NextAttempt = time.Time{}
	f.UploadedAt = time.Now()
	_ = u.saveLocked()
	u.netFailures = 0
	u.Notify()
}

type progressReader struct {
	r     io.Reader
	name  string
	total int64
	read  int64
	last  time.Time
	log   *slog.Logger
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.read += int64(n)
	now := time.Now()
	if p.last.IsZero() {
		p.last = now
	}
	if p.total > 0 && now.Sub(p.last) >= 5*time.Second {
		p.log.Info("upload progress",
			"file", p.name,
			"bytes", p.read,
			"total", p.total,
			"percent", fmt.Sprintf("%.1f", float64(p.read)/float64(p.total)*100),
		)
		p.last = now
	}
	return n, err
}

func (u *Uploader) backoff(attempts int) time.Duration {
	min := retryMinInterval
	max := time.Duration(u.cfg.Storage.RetryForSeconds) * time.Second
	if attempts < 1 {
		attempts = 1
	}
	d := min
	for i := 1; i < attempts && d < max; i++ {
		d *= 2
	}
	if d > max {
		d = max
	}
	return d
}

type connection struct {
	ssh     *ssh.Client
	sftp    *sftp.Client
	netConn net.Conn
}

func (c *connection) Close() {
	if c.sftp != nil {
		_ = c.sftp.Close()
	}
	if c.ssh != nil {
		_ = c.ssh.Close()
	}
}

func (u *Uploader) dial(ctx context.Context) (*connection, error) {
	keyData, err := os.ReadFile(u.cfg.Storage.KeyFile)
	if err != nil {
		return nil, fmt.Errorf("read ssh key: %w", err)
	}
	signer, err := ssh.ParsePrivateKey(keyData)
	if err != nil {
		return nil, fmt.Errorf("parse ssh key %s: %w", u.cfg.Storage.KeyFile, err)
	}
	hostKeyCallback, err := knownhosts.New(u.cfg.Storage.KnownHosts)
	if err != nil {
		return nil, fmt.Errorf("load known_hosts: %w", err)
	}

	addr := net.JoinHostPort(u.cfg.Storage.Host, strconv.Itoa(u.cfg.Storage.Port))
	dialer := net.Dialer{Timeout: 10 * time.Second}
	netConn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	_ = netConn.SetDeadline(time.Now().Add(20 * time.Second))

	sshConfig := &ssh.ClientConfig{
		User:            u.cfg.Storage.User,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: hostKeyCallback,
		Timeout:         10 * time.Second,
	}
	sshConn, chans, reqs, err := ssh.NewClientConn(netConn, addr, sshConfig)
	if err != nil {
		_ = netConn.Close()
		return nil, err
	}
	_ = netConn.SetDeadline(time.Time{})
	client := ssh.NewClient(sshConn, chans, reqs)

	sftpClient, err := sftp.NewClient(client)
	if err != nil {
		_ = client.Close()
		return nil, err
	}
	return &connection{ssh: client, sftp: sftpClient, netConn: netConn}, nil
}

func (u *Uploader) ensureRemoteDir(conn *connection) (string, error) {
	remote := u.cfg.Storage.RemoteDir
	if strings.HasPrefix(remote, "~/") {
		wd, err := conn.sftp.Getwd()
		if err != nil {
			return "", err
		}
		remote = path.Join(wd, strings.TrimPrefix(remote, "~/"))
	}
	if err := conn.sftp.MkdirAll(remote); err != nil {
		return "", fmt.Errorf("create remote dir %s: %w", remote, err)
	}
	return remote, nil
}

func (u *Uploader) reconcile(ctx context.Context) {
	u.lastReconcile = time.Now()
	conn, err := u.dial(ctx)
	if err != nil {
		u.log.Warn("reconcile failed: cannot connect", "error", err)
		return
	}
	defer conn.Close()

	remoteDir, err := u.ensureRemoteDir(conn)
	if err != nil {
		u.log.Warn("reconcile failed", "error", err)
		return
	}
	remoteEntries, err := conn.sftp.ReadDir(remoteDir)
	if err != nil {
		u.log.Warn("reconcile readdir failed", "error", err)
		return
	}
	remoteSizes := make(map[string]int64, len(remoteEntries))
	for _, entry := range remoteEntries {
		if entry.IsDir() {
			continue
		}
		if strings.HasSuffix(entry.Name(), remotePartSuffix) {
			_ = conn.sftp.Remove(path.Join(remoteDir, entry.Name()))
			continue
		}
		remoteSizes[entry.Name()] = entry.Size()
	}

	u.mu.Lock()
	changed := false
	now := time.Now()
	for name, f := range u.state.Files {
		if f.LocalDeleted {
			continue
		}
		localPath := filepath.Join(u.cfg.Recording.Directory, name)
		info, err := os.Stat(localPath)
		if err != nil {
			if !f.LocalDeleted {
				f.LocalDeleted = true
				changed = true
			}
			continue
		}
		remoteSize, exists := remoteSizes[name]
		if exists && remoteSize == info.Size() {
			if f.Status != StatusUploaded {
				f.Status = StatusUploaded
				f.UploadedAt = now
				f.RemoteSize = remoteSize
				f.Attempts = 0
				f.LastError = ""
				f.NextAttempt = time.Time{}
				changed = true
			}
			continue
		}
		if f.Status == StatusUploaded {
			f.Status = StatusPending
			f.NextAttempt = time.Time{}
			f.LastError = "remote copy missing or size mismatch"
			changed = true
		}
	}
	if changed {
		_ = u.saveLocked()
	}
	u.mu.Unlock()
	u.log.Debug("reconcile complete", "remote_files", len(remoteSizes))
}

// Cleanup removes local copies that have been uploaded and are older than the
// retention period, and frees space when the filesystem runs low.
func (u *Uploader) Cleanup() {
	keepDays := u.cfg.Recording.KeepLocalDays
	free, err := disk.FreeBytes(u.cfg.Recording.Directory)
	if err != nil {
		u.log.Warn("disk free check failed", "error", err)
		return
	}
	minFree, err := config.ParseByteSize(u.cfg.Recording.FreeSpace)
	if err != nil {
		u.log.Warn("invalid recording free space", "error", err)
		return
	}

	u.mu.Lock()
	defer u.mu.Unlock()

	type candidate struct {
		name     string
		uploaded time.Time
	}
	var candidates []candidate
	for name, f := range u.state.Files {
		if f.Status != StatusUploaded || f.LocalDeleted {
			continue
		}
		if _, err := os.Stat(filepath.Join(u.cfg.Recording.Directory, name)); err != nil {
			f.LocalDeleted = true
			continue
		}
		candidates = append(candidates, candidate{name: name, uploaded: f.UploadedAt})
	}
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].uploaded.Before(candidates[j].uploaded)
	})

	changed := false
	for _, c := range candidates {
		remove := false
		if keepDays > 0 && !c.uploaded.IsZero() && time.Since(c.uploaded) > time.Duration(keepDays)*24*time.Hour {
			remove = true
		}
		if free < minFree {
			remove = true
		}
		if !remove {
			continue
		}
		if err := os.Remove(filepath.Join(u.cfg.Recording.Directory, c.name)); err != nil {
			u.log.Warn("remove old recording failed", "file", c.name, "error", err)
			continue
		}
		u.state.Files[c.name].LocalDeleted = true
		changed = true
		reason := "disk space"
		if keepDays > 0 && !c.uploaded.IsZero() && time.Since(c.uploaded) > time.Duration(keepDays)*24*time.Hour {
			reason = "retention"
		}
		u.log.Info("removed local recording copy", "file", c.name, "reason", reason)
		if free < minFree {
			if newFree, err := disk.FreeBytes(u.cfg.Recording.Directory); err == nil {
				free = newFree
			}
		}
	}
	if changed {
		_ = u.saveLocked()
	}
}

func (u *Uploader) Pending() []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	var names []string
	for name, f := range u.state.Files {
		if f.Status != StatusUploaded && !f.LocalDeleted {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// UploadAll is used by webcamctl and ignores the normal backoff timers.
func (u *Uploader) UploadAll(ctx context.Context) error {
	if err := u.Scan(); err != nil {
		return err
	}
	u.reconcile(ctx)

	u.mu.Lock()
	names := make([]string, 0, len(u.state.Files))
	for name, f := range u.state.Files {
		if f.Status != StatusUploaded && !f.LocalDeleted {
			names = append(names, name)
		}
	}
	u.mu.Unlock()
	sort.Strings(names)

	var firstErr error
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := u.UploadOne(ctx, name); err != nil {
			u.log.Warn("upload failed", "file", name, "error", err)
			if firstErr == nil {
				firstErr = err
			}
			if network.IsNetworkError(err) {
				break
			}
		}
	}
	return firstErr
}

func (u *Uploader) Test(ctx context.Context) error {
	conn, err := u.dial(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	remoteDir, err := u.ensureRemoteDir(conn)
	if err != nil {
		return err
	}
	name := ".webcamd-test-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	remotePath := path.Join(remoteDir, name)
	f, err := conn.sftp.Create(remotePath)
	if err != nil {
		return err
	}
	if _, err := f.Write([]byte("webcamd test\n")); err != nil {
		f.Close()
		_ = conn.sftp.Remove(remotePath)
		return err
	}
	if err := f.Close(); err != nil {
		_ = conn.sftp.Remove(remotePath)
		return err
	}
	info, err := conn.sftp.Stat(remotePath)
	if err != nil {
		return err
	}
	if info.Size() != int64(len("webcamd test\n")) {
		_ = conn.sftp.Remove(remotePath)
		return fmt.Errorf("remote test file has unexpected size %d", info.Size())
	}
	if err := conn.sftp.Remove(remotePath); err != nil {
		return err
	}
	return nil
}

func verifyRemoteSHA256(client *ssh.Client, remotePath, want string) error {
	session, err := client.NewSession()
	if err != nil {
		return err
	}
	defer session.Close()
	out, err := session.Output("sha256sum -- " + shellQuote(remotePath))
	if err != nil {
		return fmt.Errorf("remote sha256sum: %w", err)
	}
	fields := strings.Fields(string(out))
	if len(fields) == 0 {
		return errors.New("remote sha256sum returned no output")
	}
	if !strings.EqualFold(fields[0], want) {
		return fmt.Errorf("remote checksum mismatch: got %s, want %s", fields[0], want)
	}
	return nil
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
