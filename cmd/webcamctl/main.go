package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gowebcam/internal/camera"
	"gowebcam/internal/config"
	"gowebcam/internal/ctl"
	"gowebcam/internal/logging"
	"gowebcam/internal/network"
	"gowebcam/internal/uploader"
	"gowebcam/internal/version"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	cmd := os.Args[1]
	args := os.Args[2:]

	switch cmd {
	case "version":
		fmt.Println(version.String())
	case "help", "-h", "--help":
		usage()
	case "init":
		cmdInit(args)
	case "show":
		cmdShow(args)
	case "set":
		cmdSet(args)
	case "doctor":
		cmdDoctor(args)
	case "camera":
		cmdCamera(args)
	case "storage":
		cmdStorage(args)
	case "wifi":
		cmdWiFi(args)
	case "recordings":
		cmdRecordings(args)
	case "upload":
		cmdUpload(args)
	case "service":
		cmdService(args)
	case "net":
		cmdNet(args)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", cmd)
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Print(`webcamctl - configure and inspect gowebcam

Usage:
  webcamctl init [options]        provision directories, SSH key, storage and Wi-Fi
  webcamctl show                  print the current configuration (secrets masked)
  webcamctl set section.key=value update one configuration value
  webcamctl doctor                run installation and connectivity checks
  webcamctl camera list|probe|test
  webcamctl storage test
  webcamctl wifi status|scan|connect
  webcamctl recordings list
  webcamctl upload [--file NAME]
  webcamctl service status|start|stop|restart|logs
  webcamctl net check|recover
  webcamctl version
`)
}

func requireRoot() {
	if os.Geteuid() != 0 {
		fmt.Fprintln(os.Stderr, "this command must be run as root (use sudo)")
		os.Exit(1)
	}
}

func loadConfig(path string) *config.Config {
	cfg, err := config.Load(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	return cfg
}

func cmdInit(args []string) {
	requireRoot()
	fs := flag.NewFlagSet("init", flag.ExitOnError)
	var opts ctl.InitOptions
	fs.StringVar(&opts.ConfigPath, "config", config.DefaultPath, "configuration file")
	fs.BoolVar(&opts.NoPrompt, "non-interactive", false, "do not prompt; use flags and defaults")
	fs.BoolVar(&opts.Reset, "reset", false, "remove the SSH key and known_hosts before provisioning")
	fs.StringVar(&opts.Device, "device", "", "camera device (default /dev/video0)")
	fs.IntVar(&opts.Width, "width", 0, "video width (720p = 1280, 1080p = 1920)")
	fs.IntVar(&opts.Height, "height", 0, "video height (720p = 720, 1080p = 1080)")
	fs.IntVar(&opts.FPS, "fps", 0, "video frames per second")
	fs.StringVar(&opts.InputFormat, "input-format", "", "auto, mjpeg, h264 or yuyv")
	fs.StringVar(&opts.Encoder, "encoder", "", "auto, h264_v4l2m2m, copy or x264")
	fs.StringVar(&opts.Bitrate, "bitrate", "", "video bitrate, e.g. 4M")
	fs.StringVar(&opts.RecordingDir, "recording-dir", "", "local recording directory")
	fs.IntVar(&opts.SegmentMinutes, "segment-minutes", 0, "segment length in minutes")
	fs.IntVar(&opts.KeepLocalDays, "keep-local-days", -1, "days to keep uploaded local copies (0 = forever)")
	fs.IntVar(&opts.MinFreeMB, "min-free-mb", -1, "minimum free disk space in MiB")
	fs.StringVar(&opts.Faststart, "faststart", "", "remux uploads with faststart (true/false)")
	fs.StringVar(&opts.Motion, "motion", "", "enable motion detection (true/false)")
	fs.StringVar(&opts.StorageHost, "storage-host", "", "storage server host")
	fs.IntVar(&opts.StoragePort, "storage-port", 0, "storage server SSH port")
	fs.StringVar(&opts.StorageUser, "storage-user", "", "storage server SSH user")
	fs.StringVar(&opts.StoragePassword, "storage-password", "", "password used once to install the public key (not stored)")
	fs.StringVar(&opts.RemoteDir, "remote-dir", "", "remote backup directory")
	fs.StringVar(&opts.KeyFile, "key-file", "", "SSH private key path")
	fs.StringVar(&opts.KnownHosts, "known-hosts", "", "known_hosts path")
	fs.StringVar(&opts.StateFile, "state-file", "", "uploader state file")
	fs.StringVar(&opts.WiFiEnabled, "wifi-enabled", "", "enable Wi-Fi recovery (true/false)")
	fs.StringVar(&opts.WiFiInterface, "wifi-interface", "", "Wi-Fi interface")
	fs.StringVar(&opts.WiFiSSID, "wifi-ssid", "", "Wi-Fi SSID")
	fs.StringVar(&opts.WiFiPassword, "wifi-password", "", "Wi-Fi password")
	fs.BoolVar(&opts.InstallService, "install-service", true, "install the systemd unit")
	fs.BoolVar(&opts.StartService, "start-service", true, "start the service after installing")
	fs.BoolVar(&opts.SkipDoctor, "skip-doctor", false, "skip the doctor checks")
	_ = fs.Parse(args)

	if err := ctl.RunInit(opts); err != nil {
		fmt.Fprintln(os.Stderr, "init failed:", err)
		os.Exit(1)
	}
}

func cmdShow(args []string) {
	requireRoot()
	fs := flag.NewFlagSet("show", flag.ExitOnError)
	path := fs.String("config", config.DefaultPath, "configuration file")
	_ = fs.Parse(args)
	cfg := loadConfig(*path)
	printConfig(cfg)
}

func printConfig(cfg *config.Config) {
	fmt.Printf("[camera]\n")
	fmt.Printf("device = %s\nwidth = %d\nheight = %d\nfps = %d\ninput_format = %s\nencoder = %s\nbitrate = %s\n\n",
		cfg.Camera.Device, cfg.Camera.Width, cfg.Camera.Height, cfg.Camera.FPS,
		cfg.Camera.InputFormat, cfg.Camera.Encoder, cfg.Camera.Bitrate)
	fmt.Printf("[recording]\ndirectory = %s\nsegment_minutes = %d\nkeep_local_days = %d\nmin_free_mb = %d\nfaststart = %t\n\n",
		cfg.Recording.Directory, cfg.Recording.SegmentMinutes, cfg.Recording.KeepLocalDays,
		cfg.Recording.MinFreeMB, cfg.Recording.Faststart)
	fmt.Printf("[motion]\nenabled = %t\nwidth = %d\nheight = %d\nfps = %d\nthreshold_percent = %g\npixel_threshold = %d\ncooldown_seconds = %d\nwarmup_seconds = %d\nmin_motion_frames = %d\n\n",
		cfg.Motion.Enabled, cfg.Motion.Width, cfg.Motion.Height, cfg.Motion.FPS,
		cfg.Motion.ThresholdPercent, cfg.Motion.PixelThreshold, cfg.Motion.CooldownSeconds,
		cfg.Motion.WarmupSeconds, cfg.Motion.MinMotionFrames)
	fmt.Printf("[storage]\nhost = %s\nport = %d\nuser = %s\nremote_dir = %s\nkey_file = %s\nknown_hosts = %s\nstate_file = %s\nverify = %s\nreconcile_minutes = %d\nretry_min_seconds = %d\nretry_max_seconds = %d\n\n",
		cfg.Storage.Host, cfg.Storage.Port, cfg.Storage.User, cfg.Storage.RemoteDir,
		cfg.Storage.KeyFile, cfg.Storage.KnownHosts, cfg.Storage.StateFile, cfg.Storage.Verify,
		cfg.Storage.ReconcileMinutes, cfg.Storage.RetryMinSeconds, cfg.Storage.RetryMaxSeconds)
	password := ""
	if cfg.Network.Password != "" {
		password = "********"
	}
	fmt.Printf("[network]\nenabled = %t\ninterface = %s\nssid = %s\npassword = %s\nconnection = %s\ncheck_host = %s\ncheck_port = %d\nreconnect_after_failures = %d\nreconnect_cooldown_seconds = %d\nrestart_networkmanager = %t\n\n",
		cfg.Network.Enabled, cfg.Network.Interface, cfg.Network.SSID, password,
		cfg.Network.Connection, cfg.Network.CheckHost, cfg.Network.CheckPort,
		cfg.Network.ReconnectAfterFailures, cfg.Network.ReconnectCooldownSeconds,
		cfg.Network.RestartNetworkManager)
	fmt.Printf("[logging]\nlevel = %s\n", cfg.Logging.Level)
}

func cmdSet(args []string) {
	requireRoot()
	fs := flag.NewFlagSet("set", flag.ExitOnError)
	path := fs.String("config", config.DefaultPath, "configuration file")
	_ = fs.Parse(args)
	rest := fs.Args()
	if len(rest) != 1 {
		fmt.Fprintln(os.Stderr, "usage: webcamctl set [--config path] section.key=value")
		os.Exit(2)
	}
	parts := strings.SplitN(rest[0], "=", 2)
	if len(parts) != 2 {
		fmt.Fprintln(os.Stderr, "expected section.key=value")
		os.Exit(2)
	}
	keyParts := strings.SplitN(parts[0], ".", 2)
	if len(keyParts) != 2 {
		fmt.Fprintln(os.Stderr, "expected section.key=value")
		os.Exit(2)
	}
	if err := config.Set(*path, keyParts[0], keyParts[1], parts[1]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("updated %s in %s\n", parts[0], *path)
}

func cmdDoctor(args []string) {
	requireRoot()
	fs := flag.NewFlagSet("doctor", flag.ExitOnError)
	path := fs.String("config", config.DefaultPath, "configuration file")
	_ = fs.Parse(args)
	cfg := loadConfig(*path)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := ctl.Doctor(ctx, cfg); err != nil {
		os.Exit(1)
	}
}

func cmdCamera(args []string) {
	requireRoot()
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: webcamctl camera list|probe|test")
		os.Exit(2)
	}
	sub := args[0]
	fs := flag.NewFlagSet("camera "+sub, flag.ExitOnError)
	path := fs.String("config", config.DefaultPath, "configuration file")
	device := fs.String("device", "", "override camera device")
	_ = fs.Parse(args[1:])
	cfg := loadConfig(*path)
	if *device != "" {
		cfg.Camera.Device = *device
	}

	switch sub {
	case "list":
		devices, err := camera.ListDevices()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		for _, d := range devices {
			mark := " "
			if d.Capture {
				mark = "*"
			}
			fmt.Printf("%s %s  %s\n", mark, d.Path, d.Name)
		}
	case "probe":
		out, err := camera.ProbeFormats(context.Background(), cfg.Camera.Device)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println(out)
	case "test":
		format, err := camera.ResolveInputFormat(context.Background(), cfg.Camera.Device, cfg.Camera.InputFormat)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if err := camera.TestCapture(context.Background(), cfg, format); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("camera capture test passed")
	default:
		fmt.Fprintln(os.Stderr, "usage: webcamctl camera list|probe|test")
		os.Exit(2)
	}
}

func cmdStorage(args []string) {
	requireRoot()
	if len(args) != 1 || args[0] != "test" {
		fmt.Fprintln(os.Stderr, "usage: webcamctl storage test")
		os.Exit(2)
	}
	fs := flag.NewFlagSet("storage test", flag.ExitOnError)
	path := fs.String("config", config.DefaultPath, "configuration file")
	_ = fs.Parse(args[1:])
	cfg := loadConfig(*path)
	log := logging.New(cfg.Logging.Level, false)
	netMgr := network.New(cfg, log)
	up, err := uploader.New(cfg, log, netMgr)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := up.Test(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "storage test failed:", err)
		os.Exit(1)
	}
	fmt.Println("storage test passed")
}

func cmdWiFi(args []string) {
	requireRoot()
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: webcamctl wifi status|scan|connect")
		os.Exit(2)
	}
	sub := args[0]
	fs := flag.NewFlagSet("wifi "+sub, flag.ExitOnError)
	path := fs.String("config", config.DefaultPath, "configuration file")
	iface := fs.String("interface", "", "Wi-Fi interface")
	ssid := fs.String("ssid", "", "Wi-Fi SSID")
	password := fs.String("password", "", "Wi-Fi password")
	save := fs.Bool("save", false, "persist the Wi-Fi settings in the configuration")
	_ = fs.Parse(args[1:])
	cfg := loadConfig(*path)
	if *iface == "" {
		*iface = cfg.Network.Interface
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	switch sub {
	case "status":
		if *iface == "" {
			ifaces, err := network.ListWiFiInterfaces(ctx)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			fmt.Println(strings.Join(ifaces, "\n"))
			return
		}
		out, err := network.Status(ctx, *iface)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println(out)
	case "scan":
		out, err := network.Scan(ctx, *iface)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println(out)
	case "connect":
		if *ssid == "" {
			fmt.Fprintln(os.Stderr, "--ssid is required")
			os.Exit(2)
		}
		if *iface == "" {
			ifaces, err := network.ListWiFiInterfaces(ctx)
			if err != nil || len(ifaces) == 0 {
				fmt.Fprintln(os.Stderr, "no Wi-Fi interface found")
				os.Exit(1)
			}
			*iface = ifaces[0]
		}
		out, err := network.Connect(ctx, *iface, *ssid, *password)
		if err != nil {
			fmt.Fprintln(os.Stderr, err, out)
			os.Exit(1)
		}
		if err := network.VerifyConnected(ctx, *iface); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		name := network.ConnectionName(ctx, *iface)
		if name != "" {
			if err := network.SetRouteMetric(ctx, name); err != nil {
				fmt.Fprintf(os.Stderr, "warning: could not lower Wi-Fi route priority: %v\n", err)
			} else if err := network.VerifyConnected(ctx, *iface); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
		}
		if *save {
			cfg.Network.Enabled = true
			cfg.Network.Interface = *iface
			cfg.Network.SSID = *ssid
			if *password != "" {
				cfg.Network.Password = *password
			}
			cfg.Network.Connection = name
			if err := cfg.Save(*path); err != nil {
				fmt.Fprintln(os.Stderr, "save configuration:", err)
				os.Exit(1)
			}
			fmt.Printf("saved Wi-Fi settings to %s; run 'webcamctl service restart' to apply\n", *path)
		}
		fmt.Printf("connected %s on %s\n", *ssid, *iface)
	default:
		fmt.Fprintln(os.Stderr, "usage: webcamctl wifi status|scan|connect")
		os.Exit(2)
	}
}

func cmdRecordings(args []string) {
	if len(args) == 0 || args[0] != "list" {
		fmt.Fprintln(os.Stderr, "usage: webcamctl recordings list")
		os.Exit(2)
	}
	fs := flag.NewFlagSet("recordings list", flag.ExitOnError)
	path := fs.String("config", config.DefaultPath, "configuration file")
	_ = fs.Parse(args[1:])
	cfg := loadConfig(*path)
	entries, err := os.ReadDir(cfg.Recording.Directory)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".mp4") {
			continue
		}
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	for _, name := range names {
		info, err := os.Stat(filepath.Join(cfg.Recording.Directory, name))
		if err != nil {
			continue
		}
		fmt.Printf("%s  %8s  %s\n", name, humanSize(info.Size()), info.ModTime().Format("2006-01-02 15:04:05"))
	}
}

func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

func cmdUpload(args []string) {
	requireRoot()
	fs := flag.NewFlagSet("upload", flag.ExitOnError)
	path := fs.String("config", config.DefaultPath, "configuration file")
	file := fs.String("file", "", "upload only this recording")
	_ = fs.Parse(args)
	cfg := loadConfig(*path)
	log := logging.New(cfg.Logging.Level, false)
	netMgr := network.New(cfg, log)
	up, err := uploader.New(cfg, log, netMgr)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	if *file != "" {
		if err := up.Scan(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		err = up.UploadOne(ctx, filepath.Base(*file))
	} else {
		err = up.UploadAll(ctx)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "upload failed:", err)
		os.Exit(1)
	}
	fmt.Println("upload complete")
}

func cmdService(args []string) {
	requireRoot()
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: webcamctl service status|start|stop|restart|enable|disable|logs")
		os.Exit(2)
	}
	if err := ctl.ServiceAction(args[0]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func cmdNet(args []string) {
	requireRoot()
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: webcamctl net check|recover")
		os.Exit(2)
	}
	fs := flag.NewFlagSet("net "+args[0], flag.ExitOnError)
	path := fs.String("config", config.DefaultPath, "configuration file")
	_ = fs.Parse(args[1:])
	cfg := loadConfig(*path)
	log := logging.New(cfg.Logging.Level, false)
	netMgr := network.New(cfg, log)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	switch args[0] {
	case "check":
		if err := netMgr.Check(ctx); err != nil {
			fmt.Fprintln(os.Stderr, "network check failed:", err)
			os.Exit(1)
		}
		fmt.Println("network check passed")
	case "recover":
		if err := netMgr.Recover(ctx); err != nil {
			fmt.Fprintln(os.Stderr, "network recovery failed:", err)
			os.Exit(1)
		}
		fmt.Println("network recovery complete")
	default:
		fmt.Fprintln(os.Stderr, "usage: webcamctl net check|recover")
		os.Exit(2)
	}
}
