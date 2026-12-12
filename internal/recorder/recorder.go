package recorder

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gowebcam/internal/camera"
	"gowebcam/internal/config"
	"gowebcam/internal/disk"
	"gowebcam/internal/motion"
)

type Recorder struct {
	cfg         *config.Config
	log         *slog.Logger
	onFile      func(string)
	inputFormat string
	encoder     string
}

func New(cfg *config.Config, log *slog.Logger, onFile func(string)) (*Recorder, error) {
	if _, err := os.Stat(cfg.Camera.Device); err != nil {
		return nil, fmt.Errorf("camera device %s: %w", cfg.Camera.Device, err)
	}
	format, err := camera.ResolveInputFormat(context.Background(), cfg.Camera.Device, cfg.Camera.InputFormat)
	if err != nil {
		return nil, err
	}
	encoder, err := camera.ResolveEncoder(cfg, format)
	if err != nil {
		return nil, err
	}
	if encoder == "h264_v4l2m2m" {
		testCtx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		err := camera.TestEncoder(testCtx)
		cancel()
		if err != nil {
			log.Warn("hardware h264 encoder unavailable; falling back to libx264", "error", err)
			encoder = "libx264"
		}
	}

	if err := os.MkdirAll(cfg.Recording.Directory, 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(cfg.Recording.Directory, ".inprogress"), 0o755); err != nil {
		return nil, err
	}

	log.Info("camera ready",
		"device", cfg.Camera.Device,
		"input_format", format,
		"encoder", encoder,
		"resolution", fmt.Sprintf("%dx%d", cfg.Camera.Width, cfg.Camera.Height),
		"fps", cfg.Camera.FPS,
		"motion_enabled", cfg.Motion.Enabled,
	)
	return &Recorder{
		cfg:         cfg,
		log:         log,
		onFile:      onFile,
		inputFormat: format,
		encoder:     encoder,
	}, nil
}

func (r *Recorder) Run(ctx context.Context) error {
	r.recoverOrphans()
	for {
		if ctx.Err() != nil {
			return nil
		}
		if err := r.checkDisk(); err != nil {
			r.log.Warn("not enough free disk space; delaying recording", "error", err)
			if !sleep(ctx, 30*time.Second) {
				return nil
			}
			continue
		}

		if !r.cfg.Motion.Enabled {
			if err := r.recordSession(ctx, true); err != nil && !errors.Is(err, context.Canceled) {
				r.log.Warn("continuous recording session failed", "error", err)
				if !sleep(ctx, 5*time.Second) {
					return nil
				}
			}
			continue
		}

		motionSeen, err := r.waitForMotion(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			r.log.Warn("motion detector failed", "error", err)
			if !sleep(ctx, 5*time.Second) {
				return nil
			}
			continue
		}
		if !motionSeen {
			continue
		}

		r.log.Info("motion detected; starting recording")
		if err := r.recordSession(ctx, false); err != nil && !errors.Is(err, context.Canceled) {
			r.log.Warn("recording session failed", "error", err)
			if !sleep(ctx, 5*time.Second) {
				return nil
			}
		}
	}
}

// recoverOrphans promotes segments left behind by a crash or power loss.
// Fragmented MP4 segments remain readable even when they were not finalized.
func (r *Recorder) recoverOrphans() {
	root := filepath.Join(r.cfg.Recording.Directory, ".inprogress")
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	recovered := 0
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(root, entry.Name())
		files, err := os.ReadDir(dir)
		failed := false
		if err == nil {
			for _, f := range files {
				if f.IsDir() || !strings.HasSuffix(f.Name(), ".mp4") {
					continue
				}
				if err := r.promoteFile(dir, f.Name()); err != nil {
					if _, statErr := os.Stat(filepath.Join(dir, f.Name())); os.IsNotExist(statErr) {
						// Invalid files are moved to .corrupt; that is handled.
						continue
					}
					r.log.Warn("orphan recovery failed; keeping directory for retry", "file", f.Name(), "directory", dir, "error", err)
					failed = true
					continue
				}
				recovered++
			}
		}
		if !failed {
			if err := os.RemoveAll(dir); err != nil {
				r.log.Warn("remove orphan directory failed", "directory", dir, "error", err)
			}
		}
	}
	if recovered > 0 {
		r.log.Info("recovered orphaned recordings", "count", recovered)
	}
}

func (r *Recorder) checkDisk() error {
	free, err := disk.FreeMB(r.cfg.Recording.Directory)
	if err != nil {
		return err
	}
	if free < uint64(r.cfg.Recording.MinFreeMB) {
		return fmt.Errorf("only %d MiB free, minimum is %d MiB", free, r.cfg.Recording.MinFreeMB)
	}
	return nil
}

func (r *Recorder) waitForMotion(ctx context.Context) (bool, error) {
	proc, err := camera.Start(camera.IdleArgs(r.cfg, r.inputFormat), r.log)
	if err != nil {
		return false, err
	}

	det := motion.New(r.cfg.Motion)
	motionCh := make(chan struct{}, 1)
	frameCh := make(chan struct{}, 1)
	frozenCh := make(chan struct{}, 1)
	readerErr := make(chan error, 1)

	frameTimeout := time.Duration(r.cfg.Motion.FrameTimeoutSeconds) * time.Second
	freezeFrames := r.cfg.Motion.FrozenRestartSeconds * r.cfg.Motion.FPS

	go func() {
		var previous []byte
		identical := 0
		err := camera.ReadFrames(proc.Stdout, r.cfg.Motion.Width, r.cfg.Motion.Height, func(frame []byte) {
			select {
			case frameCh <- struct{}{}:
			default:
			}

			// A UVC stream can occasionally freeze without dropping the
			// connection. Byte-identical frames are a strong signal for that.
			if freezeFrames > 0 {
				if previous != nil && bytes.Equal(previous, frame) {
					identical++
					if identical >= freezeFrames {
						select {
						case frozenCh <- struct{}{}:
						default:
						}
					}
				} else {
					identical = 0
				}
				if cap(previous) < len(frame) {
					previous = make([]byte, len(frame))
				} else {
					previous = previous[:len(frame)]
				}
				copy(previous, frame)
			}

			if det.Feed(frame) {
				r.log.Debug("motion threshold crossed", "changed_percent", det.Ratio())
				select {
				case motionCh <- struct{}{}:
				default:
				}
			}
		})
		readerErr <- err
	}()

	var frameTimer *time.Timer
	var frameTimeoutCh <-chan time.Time
	if frameTimeout > 0 {
		frameTimer = time.NewTimer(frameTimeout)
		defer frameTimer.Stop()
		frameTimeoutCh = frameTimer.C
	}

	var idleTimer *time.Timer
	var idleRestartCh <-chan time.Time
	if r.cfg.Motion.IdleRestartMinutes > 0 {
		idleTimer = time.NewTimer(time.Duration(r.cfg.Motion.IdleRestartMinutes) * time.Minute)
		defer idleTimer.Stop()
		idleRestartCh = idleTimer.C
	}

	for {
		select {
		case <-ctx.Done():
			_ = proc.Stop(10 * time.Second)
			return false, ctx.Err()
		case <-motionCh:
			_ = proc.Stop(10 * time.Second)
			return true, nil
		case <-frameCh:
			if frameTimer != nil {
				if !frameTimer.Stop() {
					select {
					case <-frameTimer.C:
					default:
					}
				}
				frameTimer.Reset(frameTimeout)
			}
		case <-frameTimeoutCh:
			r.log.Warn("no frames from camera; restarting idle detector",
				"timeout_seconds", r.cfg.Motion.FrameTimeoutSeconds)
			_ = proc.Stop(10 * time.Second)
			return false, nil
		case <-frozenCh:
			r.log.Warn("camera image has been static; restarting idle detector",
				"seconds", r.cfg.Motion.FrozenRestartSeconds)
			_ = proc.Stop(10 * time.Second)
			return false, nil
		case <-idleRestartCh:
			r.log.Info("periodic idle detector restart",
				"minutes", r.cfg.Motion.IdleRestartMinutes)
			_ = proc.Stop(10 * time.Second)
			return false, nil
		case <-proc.Done():
			err := proc.Wait()
			return false, fmt.Errorf("idle ffmpeg exited: %w", err)
		case err := <-readerErr:
			if errors.Is(err, io.EOF) {
				select {
				case <-proc.Done():
					return false, fmt.Errorf("idle ffmpeg exited: %w", proc.Wait())
				case <-time.After(2 * time.Second):
				}
			}
			_ = proc.Stop(10 * time.Second)
			return false, fmt.Errorf("read idle frames: %w", err)
		}
	}
}

func (r *Recorder) recordSession(ctx context.Context, continuous bool) error {
	if err := r.checkDisk(); err != nil {
		return err
	}

	tmpDir, err := os.MkdirTemp(filepath.Join(r.cfg.Recording.Directory, ".inprogress"), "session-")
	if err != nil {
		return err
	}
	pattern := filepath.Join(tmpDir, "%Y-%m-%d_%H-%M-%S.mp4")

	proc, err := camera.Start(camera.RecordArgs(r.cfg, r.inputFormat, r.encoder, pattern), r.log)
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return err
	}

	det := motion.New(r.cfg.Motion)
	motionCh := make(chan struct{}, 1)
	readerErr := make(chan error, 1)
	go func() {
		err := camera.ReadFrames(proc.Stdout, r.cfg.Motion.Width, r.cfg.Motion.Height, func(frame []byte) {
			if det.Feed(frame) {
				select {
				case motionCh <- struct{}{}:
				default:
				}
			}
		})
		readerErr <- err
	}()

	promoted := map[string]bool{}
	lastMotion := time.Now()
	cooldown := time.Duration(r.cfg.Motion.CooldownSeconds) * time.Second
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	r.log.Info("recording session started", "directory", tmpDir, "continuous", continuous)
	sessionErr := error(nil)

loop:
	for {
		select {
		case <-ctx.Done():
			sessionErr = ctx.Err()
			break loop
		case <-motionCh:
			lastMotion = time.Now()
		case err := <-readerErr:
			if errors.Is(err, io.EOF) {
				sessionErr = nil
			} else {
				r.log.Warn("reading recording motion stream failed", "error", err)
				sessionErr = err
			}
			break loop
		case <-proc.Done():
			waitErr := proc.Wait()
			if waitErr != nil {
				r.log.Warn("recording ffmpeg exited unexpectedly", "error", waitErr)
			}
			sessionErr = waitErr
			break loop
		case <-ticker.C:
			r.promoteCompleted(tmpDir, false, promoted)
			if err := r.checkDisk(); err != nil {
				r.log.Warn("low disk space during recording; stopping session", "error", err)
				break loop
			}
			if !continuous && time.Since(lastMotion) >= cooldown {
				r.log.Info("no motion during cooldown; stopping recording",
					"idle_seconds", int(time.Since(lastMotion).Seconds()))
				break loop
			}
		}
	}

	_ = proc.Stop(20 * time.Second)
	r.promoteCompleted(tmpDir, true, promoted)
	if err := os.RemoveAll(tmpDir); err != nil {
		r.log.Warn("remove session temp dir failed", "directory", tmpDir, "error", err)
	}
	r.log.Info("recording session finished", "directory", tmpDir)
	if errors.Is(sessionErr, context.Canceled) {
		return context.Canceled
	}
	return sessionErr
}

func (r *Recorder) promoteCompleted(tmpDir string, all bool, promoted map[string]bool) {
	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		return
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".mp4") {
			continue
		}
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	if !all && len(names) > 0 {
		// The newest segment may still be open; only the earlier ones are closed.
		names = names[:len(names)-1]
	}
	for _, name := range names {
		if promoted[name] {
			continue
		}
		if err := r.promoteFile(tmpDir, name); err != nil {
			r.log.Warn("promote recording failed", "file", name, "error", err)
			continue
		}
		promoted[name] = true
	}
}

func (r *Recorder) promoteFile(tmpDir, name string) error {
	src := filepath.Join(tmpDir, name)
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if info.Size() < 1024 {
		return fmt.Errorf("file too small to finalize: %d bytes", info.Size())
	}
	if !camera.ValidateFile(context.Background(), src) {
		corruptDir := filepath.Join(r.cfg.Recording.Directory, ".corrupt")
		if err := os.MkdirAll(corruptDir, 0o755); err != nil {
			return err
		}
		dst := filepath.Join(corruptDir, time.Now().Format("20060102-150405")+"-"+name)
		if err := os.Rename(src, dst); err != nil {
			return err
		}
		return fmt.Errorf("invalid mp4 moved to %s", dst)
	}

	finalName := uniqueName(r.cfg.Recording.Directory, name)
	finalPath := filepath.Join(r.cfg.Recording.Directory, finalName)

	if r.cfg.Recording.Faststart {
		tmpOut := filepath.Join(r.cfg.Recording.Directory, "."+finalName+".faststart")
		_ = os.Remove(tmpOut)
		if err := camera.RemuxFaststart(context.Background(), src, tmpOut); err != nil {
			r.log.Warn("faststart remux failed; keeping original", "file", name, "error", err)
			_ = os.Remove(tmpOut)
		} else {
			if err := os.Rename(tmpOut, finalPath); err != nil {
				_ = os.Remove(tmpOut)
				return err
			}
			_ = os.Remove(src)
			_ = os.Chmod(finalPath, 0o644)
			r.afterPromote(finalPath, finalName)
			return nil
		}
	}

	if err := os.Rename(src, finalPath); err != nil {
		return err
	}
	_ = os.Chmod(finalPath, 0o644)
	r.afterPromote(finalPath, finalName)
	return nil
}

func (r *Recorder) afterPromote(finalPath, finalName string) {
	r.log.Info("recording finalized", "file", finalName, "path", finalPath)
	if r.onFile != nil {
		r.onFile(finalPath)
	}
}

func uniqueName(dir, name string) string {
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	for i := 0; i < 100; i++ {
		candidate := name
		if i > 0 {
			candidate = fmt.Sprintf("%s-%02d%s", base, i, ext)
		}
		if _, err := os.Stat(filepath.Join(dir, candidate)); os.IsNotExist(err) {
			return candidate
		}
	}
	return fmt.Sprintf("%s-%d%s", base, time.Now().UnixNano(), ext)
}

func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}
