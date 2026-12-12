package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"gowebcam/internal/config"
	"gowebcam/internal/logging"
	"gowebcam/internal/network"
	"gowebcam/internal/recorder"
	"gowebcam/internal/uploader"
	"gowebcam/internal/version"
)

func main() {
	var (
		configPath = flag.String("config", config.DefaultPath, "path to webcamd.ini")
		debug      = flag.Bool("debug", false, "enable debug logging")
		showVer    = flag.Bool("version", false, "print version and exit")
	)
	flag.Parse()

	if *showVer {
		fmt.Println(version.String())
		return
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	cfg.Path = *configPath

	log := logging.New(cfg.Logging.Level, *debug)
	log.Info("gowebcam starting", "version", version.String(), "config", cfg.Path)

	if os.Geteuid() != 0 {
		log.Warn("webcamd is not running as root; camera access, nmcli and system paths may fail")
	}

	lock, err := acquireLock(filepath.Join("/run/webcamd", "webcamd.lock"))
	if err != nil {
		log.Error("cannot acquire daemon lock", "error", err)
		os.Exit(1)
	}
	defer lock.Close()

	for _, dir := range []string{
		cfg.Recording.Directory,
		filepath.Join(cfg.Recording.Directory, ".inprogress"),
		filepath.Dir(cfg.Storage.StateFile),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			log.Error("cannot create directory", "directory", dir, "error", err)
			os.Exit(1)
		}
	}

	netMgr := network.New(cfg, log)
	up, err := uploader.New(cfg, log, netMgr)
	if err != nil {
		log.Error("cannot initialize uploader", "error", err)
		os.Exit(1)
	}
	rec, err := recorder.New(cfg, log, up.Enqueue)
	if err != nil {
		log.Error("cannot initialize recorder", "error", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	uploadDone := make(chan struct{})
	go func() {
		defer close(uploadDone)
		if err := up.Run(ctx); err != nil {
			log.Error("uploader stopped", "error", err)
		}
	}()

	if err := rec.Run(ctx); err != nil && ctx.Err() == nil {
		log.Error("recorder stopped", "error", err)
	}

	log.Info("shutting down")
	uploaderStopped := false
	select {
	case <-uploadDone:
		uploaderStopped = true
	case <-time.After(15 * time.Second):
		log.Warn("uploader did not stop in time")
	}

	// Give the final segment a chance to leave the device on a clean shutdown.
	if uploaderStopped {
		if pending := up.Pending(); len(pending) > 0 {
			log.Info("uploading pending recordings before exit", "count", len(pending))
			finalCtx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			if err := up.UploadAll(finalCtx); err != nil {
				log.Warn("final upload attempt failed", "error", err)
			}
			cancel()
		}
	}
	log.Info("gowebcam stopped")
}

func acquireLock(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("another instance appears to be running: %w", err)
	}
	_ = f.Truncate(0)
	_, _ = f.WriteString(fmt.Sprintf("%d\n", os.Getpid()))
	return f, nil
}

var _ = slog.LevelInfo
