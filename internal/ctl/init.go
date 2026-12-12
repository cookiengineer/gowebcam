package ctl

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gowebcam/internal/camera"
	"gowebcam/internal/config"
	"gowebcam/internal/network"
)

type InitOptions struct {
	ConfigPath string
	Reset      bool
	NoPrompt   bool

	Device      string
	Width       int
	Height      int
	FPS         int
	InputFormat string
	Encoder     string
	Bitrate     string

	RecordingDir   string
	SegmentMinutes int
	KeepLocalDays  int
	MinFreeMB      int
	Faststart      string

	Motion string

	StorageHost     string
	StoragePort     int
	StorageUser     string
	StoragePassword string
	RemoteDir       string
	KeyFile         string
	KnownHosts      string
	StateFile       string

	WiFiEnabled   string
	WiFiInterface string
	WiFiSSID      string
	WiFiPassword  string

	InstallService bool
	StartService   bool
	SkipDoctor     bool
}

func RunInit(opts InitOptions) error {
	if os.Geteuid() != 0 {
		return errors.New("webcamctl init must be run as root")
	}
	if opts.ConfigPath == "" {
		opts.ConfigPath = config.DefaultPath
	}

	cfg := config.Default()
	if _, err := os.Stat(opts.ConfigPath); err == nil {
		loaded, err := config.Load(opts.ConfigPath)
		if err != nil {
			return err
		}
		cfg = loaded
	}
	cfg.Path = opts.ConfigPath

	if opts.Reset {
		for _, p := range []string{cfg.Storage.KeyFile, cfg.Storage.KeyFile + ".pub", cfg.Storage.KnownHosts} {
			if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
		fmt.Println("Removed existing SSH key and known_hosts (--reset).")
	}

	applyInitOptions(cfg, &opts)
	if !opts.NoPrompt {
		if err := promptInit(cfg, &opts); err != nil {
			return err
		}
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	if err := prepareDirs(cfg); err != nil {
		return err
	}
	if err := cfg.Save(cfg.Path); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	fmt.Println("Generating or loading SSH key...")
	signer, publicKey, err := loadOrCreateKey(cfg.Storage.KeyFile)
	if err != nil {
		return err
	}
	fmt.Printf("Public key: %s\n", publicKey)

	if opts.StoragePassword == "" && !opts.NoPrompt {
		fmt.Println("A password is only needed if the public key is not installed on the storage server yet.")
		opts.StoragePassword = newPrompter().Secret("Storage server password (blank to skip)")
	}

	fmt.Printf("Connecting to %s@%s:%d ...\n", cfg.Storage.User, cfg.Storage.Host, cfg.Storage.Port)
	client, hostKey, err := connectProvision(cfg, signer, opts.StoragePassword)
	if err != nil {
		fmt.Println("Could not connect with the current key.")
		fmt.Println("Install this public key on the storage server, then re-run init:")
		fmt.Println("  " + publicKey)
		return err
	}
	defer client.Close()

	if err := pinHostKey(cfg, hostKey); err != nil {
		return fmt.Errorf("pin host key: %w", err)
	}
	fmt.Printf("Pinned host key in %s\n", cfg.Storage.KnownHosts)

	if err := installAuthorizedKey(client, publicKey); err != nil {
		return fmt.Errorf("install public key on storage server: %w", err)
	}
	resolvedRemote, err := remoteDir(client, cfg.Storage.RemoteDir)
	if err != nil {
		return fmt.Errorf("prepare remote directory: %w", err)
	}
	fmt.Printf("Remote backup directory: %s\n", resolvedRemote)

	if err := verifyKeyAuth(cfg, signer); err != nil {
		return fmt.Errorf("verify key-only SSH login: %w", err)
	}
	fmt.Println("SSH key authentication verified.")

	if cfg.Network.Enabled {
		fmt.Println("Configuring Wi-Fi via nmcli ...")
		if err := setupWiFi(ctx, cfg); err != nil {
			return fmt.Errorf("configure wifi: %w", err)
		}
		fmt.Printf("Wi-Fi connected on %s (connection %q)\n", cfg.Network.Interface, cfg.Network.Connection)
	} else {
		fmt.Println("Wi-Fi recovery disabled (no Wi-Fi configured).")
	}

	if err := cfg.Save(cfg.Path); err != nil {
		return err
	}
	fmt.Printf("Wrote configuration to %s\n", cfg.Path)

	if !opts.SkipDoctor {
		fmt.Println()
		if err := Doctor(ctx, cfg); err != nil {
			fmt.Println("Doctor reported problems; fix them before relying on the service.")
		}
	}

	if opts.InstallService {
		if err := InstallService(cfg, opts.StartService); err != nil {
			return err
		}
	} else {
		fmt.Println("Service installation skipped.")
	}

	fmt.Println()
	fmt.Println("Initialization complete.")
	fmt.Printf("  config:    %s\n", cfg.Path)
	fmt.Printf("  local:     %s\n", cfg.Recording.Directory)
	fmt.Printf("  remote:    %s@%s:%s\n", cfg.Storage.User, cfg.Storage.Host, resolvedRemote)
	fmt.Println("  next:      sudo webcamctl service status")
	return nil
}

func applyInitOptions(cfg *config.Config, o *InitOptions) {
	if o.Device != "" {
		cfg.Camera.Device = o.Device
	}
	if o.Width > 0 {
		cfg.Camera.Width = o.Width
	}
	if o.Height > 0 {
		cfg.Camera.Height = o.Height
	}
	if o.FPS > 0 {
		cfg.Camera.FPS = o.FPS
	}
	if o.InputFormat != "" {
		cfg.Camera.InputFormat = o.InputFormat
	}
	if o.Encoder != "" {
		cfg.Camera.Encoder = o.Encoder
	}
	if o.Bitrate != "" {
		cfg.Camera.Bitrate = o.Bitrate
	}
	if o.RecordingDir != "" {
		cfg.Recording.Directory = o.RecordingDir
	}
	if o.SegmentMinutes > 0 {
		cfg.Recording.SegmentMinutes = o.SegmentMinutes
	}
	if o.KeepLocalDays >= 0 {
		cfg.Recording.KeepLocalDays = o.KeepLocalDays
	}
	if o.MinFreeMB >= 0 {
		cfg.Recording.MinFreeMB = o.MinFreeMB
	}
	if o.Faststart != "" {
		cfg.Recording.Faststart = parseBool(o.Faststart, cfg.Recording.Faststart)
	}
	if o.Motion != "" {
		cfg.Motion.Enabled = parseBool(o.Motion, cfg.Motion.Enabled)
	}

	if o.StorageHost != "" {
		cfg.Storage.Host = o.StorageHost
	}
	if o.StoragePort > 0 {
		cfg.Storage.Port = o.StoragePort
	}
	if o.StorageUser != "" {
		cfg.Storage.User = o.StorageUser
	}
	if o.RemoteDir != "" {
		cfg.Storage.RemoteDir = o.RemoteDir
	}
	if o.KeyFile != "" {
		cfg.Storage.KeyFile = o.KeyFile
	}
	if o.KnownHosts != "" {
		cfg.Storage.KnownHosts = o.KnownHosts
	}
	if o.StateFile != "" {
		cfg.Storage.StateFile = o.StateFile
	}

	if o.WiFiSSID != "" {
		cfg.Network.SSID = o.WiFiSSID
		cfg.Network.Enabled = true
	}
	if o.WiFiInterface != "" {
		cfg.Network.Interface = o.WiFiInterface
	}
	if o.WiFiPassword != "" {
		cfg.Network.Password = o.WiFiPassword
	}
	if o.WiFiEnabled != "" {
		cfg.Network.Enabled = parseBool(o.WiFiEnabled, cfg.Network.Enabled)
	}
	if cfg.Network.SSID == "" && cfg.Network.Connection == "" {
		cfg.Network.Enabled = false
	}
}

func promptInit(cfg *config.Config, o *InitOptions) error {
	p := newPrompter()

	devices, _ := camera.ListDevices()
	if len(devices) > 0 {
		fmt.Println("Video devices:")
		for _, d := range devices {
			mark := " "
			if d.Capture {
				mark = "*"
			}
			fmt.Printf("  %s %s  %s\n", mark, d.Path, d.Name)
		}
	}
	cfg.Camera.Device = p.String("Camera device", cfg.Camera.Device)
	cfg.Camera.Width = p.Int("Width", cfg.Camera.Width)
	cfg.Camera.Height = p.Int("Height", cfg.Camera.Height)
	cfg.Camera.FPS = p.Int("Frames per second", cfg.Camera.FPS)
	cfg.Camera.InputFormat = p.String("Input format (auto/mjpeg/h264/yuyv)", cfg.Camera.InputFormat)
	cfg.Camera.Encoder = p.String("Encoder (auto/h264_v4l2m2m/copy/x264)", cfg.Camera.Encoder)
	cfg.Camera.Bitrate = p.String("Video bitrate", cfg.Camera.Bitrate)

	cfg.Recording.Directory = p.String("Local recording directory", cfg.Recording.Directory)
	cfg.Recording.SegmentMinutes = p.Int("Segment length in minutes", cfg.Recording.SegmentMinutes)
	cfg.Recording.KeepLocalDays = p.Int("Keep uploaded local copies for days (0 = forever)", cfg.Recording.KeepLocalDays)
	cfg.Recording.MinFreeMB = p.Int("Minimum free space in MiB", cfg.Recording.MinFreeMB)
	cfg.Recording.Faststart = p.Bool("Remux with faststart", cfg.Recording.Faststart)

	cfg.Motion.Enabled = p.Bool("Enable motion detection", cfg.Motion.Enabled)
	if cfg.Motion.Enabled {
		cfg.Motion.ThresholdPercent = float64(p.Int("Motion threshold percent (x100)", int(cfg.Motion.ThresholdPercent*100))) / 100
		cfg.Motion.CooldownSeconds = p.Int("Stop after this many seconds without motion", cfg.Motion.CooldownSeconds)
	}

	fmt.Println()
	fmt.Println("Storage server (SSH/SFTP):")
	cfg.Storage.Host = p.String("Host", cfg.Storage.Host)
	cfg.Storage.Port = p.Int("Port", cfg.Storage.Port)
	cfg.Storage.User = p.String("User", cfg.Storage.User)
	cfg.Storage.RemoteDir = p.String("Remote directory", cfg.Storage.RemoteDir)
	cfg.Storage.KeyFile = p.String("SSH key path", cfg.Storage.KeyFile)
	cfg.Storage.KnownHosts = p.String("known_hosts path", cfg.Storage.KnownHosts)
	cfg.Storage.StateFile = p.String("State file path", cfg.Storage.StateFile)

	fmt.Println()
	if p.Bool("Configure Wi-Fi for reconnect support", cfg.Network.Enabled) {
		ifaces, err := network.ListWiFiInterfaces(context.Background())
		if err == nil && len(ifaces) > 0 {
			fmt.Printf("Wi-Fi interfaces: %s\n", strings.Join(ifaces, ", "))
			if cfg.Network.Interface == "" {
				cfg.Network.Interface = ifaces[0]
			}
		}
		cfg.Network.Interface = p.String("Wi-Fi interface", cfg.Network.Interface)
		cfg.Network.SSID = p.String("Wi-Fi SSID", cfg.Network.SSID)
		cfg.Network.Password = p.Secret("Wi-Fi password (leave blank to keep current)")
		cfg.Network.Enabled = true
	} else {
		cfg.Network.Enabled = false
	}

	o.InstallService = p.Bool("Install systemd service", o.InstallService)
	if o.InstallService {
		o.StartService = p.Bool("Start service now", o.StartService)
	}
	return nil
}

func prepareDirs(cfg *config.Config) error {
	dirs := []string{
		filepath.Dir(cfg.Path),
		cfg.Recording.Directory,
		filepath.Join(cfg.Recording.Directory, ".inprogress"),
		filepath.Dir(cfg.Storage.StateFile),
		filepath.Dir(cfg.Storage.KeyFile),
		"/run/webcamd",
	}
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create %s: %w", dir, err)
		}
	}
	_ = os.Chmod(filepath.Dir(cfg.Path), 0o750)
	return nil
}

func setupWiFi(ctx context.Context, cfg *config.Config) error {
	if cfg.Network.SSID == "" && cfg.Network.Connection == "" {
		return errors.New("network.ssid is empty")
	}
	if out, err := network.EnableRadio(ctx); err != nil {
		return fmt.Errorf("enable wifi radio: %w: %s", err, out)
	}
	if cfg.Network.Interface == "" {
		ifaces, err := network.ListWiFiInterfaces(ctx)
		if err != nil {
			return err
		}
		if len(ifaces) == 0 {
			return errors.New("no Wi-Fi interface found")
		}
		cfg.Network.Interface = ifaces[0]
	}
	if cfg.Network.SSID != "" {
		if out, err := network.Connect(ctx, cfg.Network.Interface, cfg.Network.SSID, cfg.Network.Password); err != nil {
			return fmt.Errorf("nmcli connect: %w: %s", err, out)
		}
	} else if cfg.Network.Connection != "" {
		if out, err := network.ConnectionUp(ctx, cfg.Network.Connection); err != nil {
			return fmt.Errorf("nmcli connection up: %w: %s", err, out)
		}
	}
	if err := network.VerifyConnected(ctx, cfg.Network.Interface); err != nil {
		return err
	}
	if name := network.ConnectionName(ctx, cfg.Network.Interface); name != "" {
		cfg.Network.Connection = name
		if err := network.SetRouteMetric(ctx, name); err != nil {
			fmt.Printf("warning: could not lower Wi-Fi route priority: %v\n", err)
		} else {
			fmt.Printf("Wi-Fi route metric set to %d (LAN stays preferred).\n", network.WiFiRouteMetric)
			if err := network.VerifyConnected(ctx, cfg.Network.Interface); err != nil {
				return fmt.Errorf("wifi after route metric change: %w", err)
			}
		}
	}
	cfg.Network.Enabled = true
	return nil
}

func parseBool(s string, def bool) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return def
	}
}
