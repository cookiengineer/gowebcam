package ctl

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"gowebcam/internal/camera"
	"gowebcam/internal/config"
	"gowebcam/internal/disk"
	"gowebcam/internal/network"
	"gowebcam/internal/uploader"
)

type checkResult struct {
	ok   int
	warn int
	fail int
}

func (c *checkResult) okf(format string, args ...any) {
	c.ok++
	fmt.Printf("[ ok ] "+format+"\n", args...)
}

func (c *checkResult) warnf(format string, args ...any) {
	c.warn++
	fmt.Printf("[warn] "+format+"\n", args...)
}

func (c *checkResult) failf(format string, args ...any) {
	c.fail++
	fmt.Printf("[fail] "+format+"\n", args...)
}

func Doctor(ctx context.Context, cfg *config.Config) error {
	res := &checkResult{}

	if os.Geteuid() != 0 {
		res.warnf("not running as root; some checks may be unavailable")
	} else {
		res.okf("running as root")
	}

	if _, err := os.Stat(cfg.Path); err != nil {
		res.failf("config file %s: %v", cfg.Path, err)
	} else if info, err := os.Stat(cfg.Path); err == nil && info.Mode().Perm()&0o077 != 0 {
		res.failf("config file %s is accessible by group/others (mode %04o)", cfg.Path, info.Mode().Perm())
	} else {
		res.okf("config file %s", cfg.Path)
	}

	for _, dir := range []string{
		cfg.Recording.Directory,
		filepath.Join(cfg.Recording.Directory, ".inprogress"),
		filepath.Dir(cfg.Storage.StateFile),
	} {
		if info, err := os.Stat(dir); err != nil {
			res.failf("directory %s: %v", dir, err)
		} else if !info.IsDir() {
			res.failf("%s is not a directory", dir)
		} else {
			res.okf("directory %s", dir)
		}
	}

	for _, binary := range []string{"ffmpeg", "ffprobe", "v4l2-ctl", "nmcli"} {
		if _, err := exec.LookPath(binary); err != nil {
			res.failf("%s not found in PATH", binary)
		} else {
			res.okf("%s found", binary)
		}
	}

	if _, err := os.Stat(cfg.Camera.Device); err != nil {
		res.failf("camera device %s: %v", cfg.Camera.Device, err)
	} else {
		res.okf("camera device %s", cfg.Camera.Device)
		format, err := camera.ResolveInputFormat(ctx, cfg.Camera.Device, cfg.Camera.InputFormat)
		if err != nil {
			res.warnf("camera format probe failed: %v", err)
		} else {
			res.okf("camera input format resolves to %s", format)
			encoder, err := camera.ResolveEncoder(cfg, format)
			if err != nil {
				res.failf("encoder selection: %v", err)
			} else {
				res.okf("encoder selected: %s", encoder)
				if encoder == "h264_v4l2m2m" {
					if err := camera.TestEncoder(ctx); err != nil {
						res.warnf("hardware encoder test failed (camera may be recording): %v", err)
					} else {
						res.okf("hardware h264 encoder works")
					}
				}
			}
			if err := camera.TestCapture(ctx, cfg, format); err != nil {
				if strings.Contains(strings.ToLower(err.Error()), "busy") || strings.Contains(strings.ToLower(err.Error()), "resource") {
					res.warnf("camera is busy (webcamd may be running): %v", err)
				} else {
					res.failf("camera capture test failed: %v", err)
				}
			} else {
				res.okf("camera capture test passed")
			}
		}
	}

	if free, err := disk.FreeBytes(cfg.Recording.Directory); err != nil {
		res.failf("disk free check: %v", err)
	} else if minFree, parseErr := config.ParseByteSize(cfg.Recording.FreeSpace); parseErr != nil {
		res.failf("recording.free_space: %v", parseErr)
	} else if free < minFree {
		res.failf("only %d MiB free; recording.free_space is %s", free/1024/1024, cfg.Recording.FreeSpace)
	} else {
		res.okf("disk space: %d MiB free", free/1024/1024)
	}

	now := time.Now()
	if now.Year() < 2024 {
		res.failf("system clock looks unsynchronized: %s", now.Format(time.RFC3339))
	} else {
		res.okf("system clock: %s", now.Format(time.RFC3339))
	}

	if info, err := os.Stat(cfg.Storage.KeyFile); err != nil {
		res.failf("ssh key %s: %v (run webcamctl init)", cfg.Storage.KeyFile, err)
	} else if info.Mode().Perm()&0o077 != 0 {
		res.failf("ssh key %s has insecure mode %04o", cfg.Storage.KeyFile, info.Mode().Perm())
	} else {
		res.okf("ssh key %s", cfg.Storage.KeyFile)
	}

	if info, err := os.Stat(cfg.Storage.KnownHosts); err != nil {
		res.failf("known_hosts %s: %v (run webcamctl init)", cfg.Storage.KnownHosts, err)
	} else if info.Mode().Perm()&0o077 != 0 {
		res.failf("known_hosts %s has insecure mode %04o", cfg.Storage.KnownHosts, info.Mode().Perm())
	} else {
		res.okf("known_hosts %s", cfg.Storage.KnownHosts)
	}

	netMgr := network.New(cfg, quietLogger())
	up, err := uploader.New(cfg, quietLogger(), netMgr)
	if err != nil {
		res.failf("state file: %v", err)
	} else {
		if err := up.Test(ctx); err != nil {
			res.failf("storage test: %v", err)
		} else {
			res.okf("storage test passed (%s@%s:%s)", cfg.Storage.User, cfg.Storage.Host, cfg.Storage.RemoteDir)
		}
	}

	if cfg.Network.Enabled {
		if cfg.Network.Interface == "" {
			res.failf("network recovery enabled but interface is empty")
		} else if out, err := network.Status(ctx, cfg.Network.Interface); err != nil {
			res.warnf("wifi status failed: %v", err)
		} else if strings.Contains(out, "100 (connected)") {
			res.okf("wifi %s is connected", cfg.Network.Interface)
		} else {
			res.warnf("wifi %s is not connected", cfg.Network.Interface)
		}
	} else {
		res.okf("wifi recovery disabled")
	}

	fmt.Println()
	fmt.Printf("doctor: %d ok, %d warnings, %d failures\n", res.ok, res.warn, res.fail)
	if res.fail > 0 {
		return fmt.Errorf("%d doctor check(s) failed", res.fail)
	}
	return nil
}
