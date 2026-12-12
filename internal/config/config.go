package config

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/ini.v1"
)

const DefaultPath = "/etc/webcamd/webcamd.ini"

type Config struct {
	Path      string
	Camera    Camera
	Recording Recording
	Motion    Motion
	Storage   Storage
	Network   Network
	Logging   Logging
}

type Camera struct {
	Device      string
	Width       int
	Height      int
	FPS         int
	InputFormat string // auto, mjpeg, h264, yuyv
	Encoder     string // auto, h264_v4l2m2m, copy, x264
	Bitrate     string
}

type Recording struct {
	Directory      string
	SegmentMinutes int
	KeepLocalDays  int
	MinFreeMB      int
	Faststart      bool
}

type Motion struct {
	Enabled              bool
	Width                int
	Height               int
	FPS                  int
	ThresholdPercent     float64
	PixelThreshold       int
	CooldownSeconds      int
	WarmupSeconds        int
	MinMotionFrames      int
	FrameTimeoutSeconds  int
	FrozenRestartSeconds int
	IdleRestartMinutes   int
}

type Storage struct {
	Host             string
	Port             int
	User             string
	RemoteDir        string
	KeyFile          string
	KnownHosts       string
	StateFile        string
	Verify           string // size, sha256
	ReconcileMinutes int
	RetryMinSeconds  int
	RetryMaxSeconds  int
}

type Network struct {
	Enabled                  bool
	Interface                string
	SSID                     string
	Password                 string
	Connection               string
	CheckHost                string
	CheckPort                int
	ReconnectAfterFailures   int
	ReconnectCooldownSeconds int
	RestartNetworkManager    bool
}

type Logging struct {
	Level string
}

var bitratePattern = regexp.MustCompile(`^[0-9]+[kKmM]?$`)

func Default() *Config {
	return &Config{
		Path: DefaultPath,
		Camera: Camera{
			Device:      "/dev/video0",
			Width:       1280,
			Height:      720,
			FPS:         30,
			InputFormat: "mjpeg",
			Encoder:     "auto",
			Bitrate:     "4M",
		},
		Recording: Recording{
			Directory:      "/opt/webcamd",
			SegmentMinutes: 10,
			KeepLocalDays:  3,
			MinFreeMB:      1000,
			Faststart:      true,
		},
		Motion: Motion{
			Enabled:              true,
			Width:                160,
			Height:               120,
			FPS:                  5,
			ThresholdPercent:     1.5,
			PixelThreshold:       25,
			CooldownSeconds:      60,
			WarmupSeconds:        3,
			MinMotionFrames:      2,
			FrameTimeoutSeconds:  10,
			FrozenRestartSeconds: 60,
			IdleRestartMinutes:   10,
		},
		Storage: Storage{
			Host:             "127.0.0.1",
			Port:             22,
			User:             "admin",
			RemoteDir:        "/home/admin/Webcam_Backup",
			KeyFile:          "/etc/webcamd/id_ed25519",
			KnownHosts:       "/etc/webcamd/known_hosts",
			StateFile:        "/var/lib/webcamd/state.json",
			Verify:           "size",
			ReconcileMinutes: 5,
			RetryMinSeconds:  5,
			RetryMaxSeconds:  300,
		},
		Network: Network{
			Enabled:                  false,
			Interface:                "wlan1",
			CheckPort:                22,
			ReconnectAfterFailures:   3,
			ReconnectCooldownSeconds: 60,
			RestartNetworkManager:    false,
		},
		Logging: Logging{Level: "info"},
	}
}

func Load(path string) (*Config, error) {
	if path == "" {
		path = DefaultPath
	}
	cfg := Default()
	cfg.Path = path

	f, err := ini.LoadSources(ini.LoadOptions{IgnoreInlineComment: true}, path)
	if err != nil {
		return nil, fmt.Errorf("load %s: %w", path, err)
	}

	l := &loader{f: f}
	cfg.Camera.Device = l.str("camera", "device", cfg.Camera.Device)
	cfg.Camera.Width = l.integer("camera", "width", cfg.Camera.Width)
	cfg.Camera.Height = l.integer("camera", "height", cfg.Camera.Height)
	cfg.Camera.FPS = l.integer("camera", "fps", cfg.Camera.FPS)
	cfg.Camera.InputFormat = l.str("camera", "input_format", cfg.Camera.InputFormat)
	cfg.Camera.Encoder = l.str("camera", "encoder", cfg.Camera.Encoder)
	cfg.Camera.Bitrate = l.str("camera", "bitrate", cfg.Camera.Bitrate)

	cfg.Recording.Directory = l.str("recording", "directory", cfg.Recording.Directory)
	cfg.Recording.SegmentMinutes = l.integer("recording", "segment_minutes", cfg.Recording.SegmentMinutes)
	cfg.Recording.KeepLocalDays = l.integer("recording", "keep_local_days", cfg.Recording.KeepLocalDays)
	cfg.Recording.MinFreeMB = l.integer("recording", "min_free_mb", cfg.Recording.MinFreeMB)
	cfg.Recording.Faststart = l.boolean("recording", "faststart", cfg.Recording.Faststart)

	cfg.Motion.Enabled = l.boolean("motion", "enabled", cfg.Motion.Enabled)
	cfg.Motion.Width = l.integer("motion", "width", cfg.Motion.Width)
	cfg.Motion.Height = l.integer("motion", "height", cfg.Motion.Height)
	cfg.Motion.FPS = l.integer("motion", "fps", cfg.Motion.FPS)
	cfg.Motion.ThresholdPercent = l.float("motion", "threshold_percent", cfg.Motion.ThresholdPercent)
	cfg.Motion.PixelThreshold = l.integer("motion", "pixel_threshold", cfg.Motion.PixelThreshold)
	cfg.Motion.CooldownSeconds = l.integer("motion", "cooldown_seconds", cfg.Motion.CooldownSeconds)
	cfg.Motion.WarmupSeconds = l.integer("motion", "warmup_seconds", cfg.Motion.WarmupSeconds)
	cfg.Motion.MinMotionFrames = l.integer("motion", "min_motion_frames", cfg.Motion.MinMotionFrames)
	cfg.Motion.FrameTimeoutSeconds = l.integer("motion", "frame_timeout_seconds", cfg.Motion.FrameTimeoutSeconds)
	cfg.Motion.FrozenRestartSeconds = l.integer("motion", "frozen_restart_seconds", cfg.Motion.FrozenRestartSeconds)
	cfg.Motion.IdleRestartMinutes = l.integer("motion", "idle_restart_minutes", cfg.Motion.IdleRestartMinutes)

	cfg.Storage.Host = l.str("storage", "host", cfg.Storage.Host)
	cfg.Storage.Port = l.integer("storage", "port", cfg.Storage.Port)
	cfg.Storage.User = l.str("storage", "user", cfg.Storage.User)
	cfg.Storage.RemoteDir = l.str("storage", "remote_dir", cfg.Storage.RemoteDir)
	cfg.Storage.KeyFile = l.str("storage", "key_file", cfg.Storage.KeyFile)
	cfg.Storage.KnownHosts = l.str("storage", "known_hosts", cfg.Storage.KnownHosts)
	cfg.Storage.StateFile = l.str("storage", "state_file", cfg.Storage.StateFile)
	cfg.Storage.Verify = l.str("storage", "verify", cfg.Storage.Verify)
	cfg.Storage.ReconcileMinutes = l.integer("storage", "reconcile_minutes", cfg.Storage.ReconcileMinutes)
	cfg.Storage.RetryMinSeconds = l.integer("storage", "retry_min_seconds", cfg.Storage.RetryMinSeconds)
	cfg.Storage.RetryMaxSeconds = l.integer("storage", "retry_max_seconds", cfg.Storage.RetryMaxSeconds)

	cfg.Network.Enabled = l.boolean("network", "enabled", cfg.Network.Enabled)
	cfg.Network.Interface = l.str("network", "interface", cfg.Network.Interface)
	cfg.Network.SSID = l.str("network", "ssid", cfg.Network.SSID)
	cfg.Network.Password = l.str("network", "password", cfg.Network.Password)
	cfg.Network.Connection = l.str("network", "connection", cfg.Network.Connection)
	cfg.Network.CheckHost = l.str("network", "check_host", cfg.Network.CheckHost)
	cfg.Network.CheckPort = l.integer("network", "check_port", cfg.Network.CheckPort)
	cfg.Network.ReconnectAfterFailures = l.integer("network", "reconnect_after_failures", cfg.Network.ReconnectAfterFailures)
	cfg.Network.ReconnectCooldownSeconds = l.integer("network", "reconnect_cooldown_seconds", cfg.Network.ReconnectCooldownSeconds)
	cfg.Network.RestartNetworkManager = l.boolean("network", "restart_networkmanager", cfg.Network.RestartNetworkManager)

	cfg.Logging.Level = l.str("logging", "level", cfg.Logging.Level)

	if len(l.errs) > 0 {
		parts := make([]string, 0, len(l.errs))
		for _, err := range l.errs {
			parts = append(parts, err.Error())
		}
		return nil, fmt.Errorf("invalid configuration %s:\n  - %s", path, strings.Join(parts, "\n  - "))
	}

	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func (c *Config) Validate() error {
	var errs []string
	add := func(format string, args ...any) { errs = append(errs, fmt.Sprintf(format, args...)) }

	if c.Camera.Device == "" {
		add("camera.device must not be empty")
	}
	if c.Camera.Width < 16 || c.Camera.Width > 7680 || c.Camera.Height < 16 || c.Camera.Height > 4320 {
		add("camera.width/height out of range")
	}
	if c.Camera.FPS < 1 || c.Camera.FPS > 120 {
		add("camera.fps must be between 1 and 120")
	}
	switch strings.ToLower(c.Camera.InputFormat) {
	case "auto", "mjpeg", "h264", "yuyv":
	default:
		add("camera.input_format must be auto, mjpeg, h264 or yuyv")
	}
	switch strings.ToLower(c.Camera.Encoder) {
	case "auto", "h264_v4l2m2m", "copy", "x264":
	default:
		add("camera.encoder must be auto, h264_v4l2m2m, copy or x264")
	}
	if !bitratePattern.MatchString(c.Camera.Bitrate) {
		add("camera.bitrate must look like 4M or 2000k")
	}

	if !filepath.IsAbs(c.Recording.Directory) {
		add("recording.directory must be absolute")
	}
	if c.Recording.SegmentMinutes < 1 || c.Recording.SegmentMinutes > 240 {
		add("recording.segment_minutes must be between 1 and 240")
	}
	if c.Recording.KeepLocalDays < 0 {
		add("recording.keep_local_days must not be negative")
	}
	if c.Recording.MinFreeMB < 0 {
		add("recording.min_free_mb must not be negative")
	}

	if c.Motion.Width < 16 || c.Motion.Width > 1920 || c.Motion.Height < 16 || c.Motion.Height > 1080 {
		add("motion.width/height out of range")
	}
	if c.Motion.FPS < 1 || c.Motion.FPS > 30 {
		add("motion.fps must be between 1 and 30")
	}
	if c.Motion.ThresholdPercent <= 0 || c.Motion.ThresholdPercent > 100 {
		add("motion.threshold_percent must be between 0 and 100")
	}
	if c.Motion.PixelThreshold < 0 || c.Motion.PixelThreshold > 255 {
		add("motion.pixel_threshold must be between 0 and 255")
	}
	if c.Motion.CooldownSeconds < 0 {
		add("motion.cooldown_seconds must not be negative")
	}
	if c.Motion.WarmupSeconds < 0 {
		add("motion.warmup_seconds must not be negative")
	}
	if c.Motion.MinMotionFrames < 1 {
		add("motion.min_motion_frames must be at least 1")
	}
	if c.Motion.FrameTimeoutSeconds < 0 {
		add("motion.frame_timeout_seconds must not be negative")
	}
	if c.Motion.FrozenRestartSeconds < 0 {
		add("motion.frozen_restart_seconds must not be negative")
	}
	if c.Motion.IdleRestartMinutes < 0 {
		add("motion.idle_restart_minutes must not be negative")
	}

	if c.Storage.Host == "" {
		add("storage.host must not be empty")
	}
	if c.Storage.Port < 1 || c.Storage.Port > 65535 {
		add("storage.port out of range")
	}
	if c.Storage.User == "" {
		add("storage.user must not be empty")
	}
	if !strings.HasPrefix(c.Storage.RemoteDir, "/") && !strings.HasPrefix(c.Storage.RemoteDir, "~/") {
		add("storage.remote_dir must be absolute or start with ~/")
	}
	if c.Storage.KeyFile == "" {
		add("storage.key_file must not be empty")
	}
	if c.Storage.KnownHosts == "" {
		add("storage.known_hosts must not be empty")
	}
	if !filepath.IsAbs(c.Storage.StateFile) {
		add("storage.state_file must be absolute")
	}
	switch strings.ToLower(c.Storage.Verify) {
	case "size", "sha256":
	default:
		add("storage.verify must be size or sha256")
	}
	if c.Storage.ReconcileMinutes < 1 {
		add("storage.reconcile_minutes must be at least 1")
	}
	if c.Storage.RetryMinSeconds < 1 || c.Storage.RetryMaxSeconds < c.Storage.RetryMinSeconds {
		add("storage retry seconds are invalid")
	}

	if c.Network.Enabled {
		if c.Network.Interface == "" {
			add("network.interface must not be empty when network recovery is enabled")
		}
		if c.Network.SSID == "" && c.Network.Connection == "" {
			add("network.ssid or network.connection must be set when network recovery is enabled")
		}
	}
	if c.Network.CheckPort < 1 || c.Network.CheckPort > 65535 {
		add("network.check_port out of range")
	}
	if c.Network.ReconnectAfterFailures < 1 {
		add("network.reconnect_after_failures must be at least 1")
	}
	if c.Network.ReconnectCooldownSeconds < 0 {
		add("network.reconnect_cooldown_seconds must not be negative")
	}

	switch strings.ToLower(c.Logging.Level) {
	case "debug", "info", "warn", "warning", "error":
	default:
		add("logging.level must be debug, info, warn or error")
	}

	if len(errs) > 0 {
		return fmt.Errorf("invalid configuration:\n  - %s", strings.Join(errs, "\n  - "))
	}
	return nil
}

func (c *Config) toINI() *ini.File {
	f := ini.Empty()
	set := func(section, key, value string) {
		f.Section(section).Key(key).SetValue(value)
	}

	set("camera", "device", c.Camera.Device)
	set("camera", "width", strconv.Itoa(c.Camera.Width))
	set("camera", "height", strconv.Itoa(c.Camera.Height))
	set("camera", "fps", strconv.Itoa(c.Camera.FPS))
	set("camera", "input_format", c.Camera.InputFormat)
	set("camera", "encoder", c.Camera.Encoder)
	set("camera", "bitrate", c.Camera.Bitrate)

	set("recording", "directory", c.Recording.Directory)
	set("recording", "segment_minutes", strconv.Itoa(c.Recording.SegmentMinutes))
	set("recording", "keep_local_days", strconv.Itoa(c.Recording.KeepLocalDays))
	set("recording", "min_free_mb", strconv.Itoa(c.Recording.MinFreeMB))
	set("recording", "faststart", strconv.FormatBool(c.Recording.Faststart))

	set("motion", "enabled", strconv.FormatBool(c.Motion.Enabled))
	set("motion", "width", strconv.Itoa(c.Motion.Width))
	set("motion", "height", strconv.Itoa(c.Motion.Height))
	set("motion", "fps", strconv.Itoa(c.Motion.FPS))
	set("motion", "threshold_percent", strconv.FormatFloat(c.Motion.ThresholdPercent, 'f', -1, 64))
	set("motion", "pixel_threshold", strconv.Itoa(c.Motion.PixelThreshold))
	set("motion", "cooldown_seconds", strconv.Itoa(c.Motion.CooldownSeconds))
	set("motion", "warmup_seconds", strconv.Itoa(c.Motion.WarmupSeconds))
	set("motion", "min_motion_frames", strconv.Itoa(c.Motion.MinMotionFrames))
	set("motion", "frame_timeout_seconds", strconv.Itoa(c.Motion.FrameTimeoutSeconds))
	set("motion", "frozen_restart_seconds", strconv.Itoa(c.Motion.FrozenRestartSeconds))
	set("motion", "idle_restart_minutes", strconv.Itoa(c.Motion.IdleRestartMinutes))

	set("storage", "host", c.Storage.Host)
	set("storage", "port", strconv.Itoa(c.Storage.Port))
	set("storage", "user", c.Storage.User)
	set("storage", "remote_dir", c.Storage.RemoteDir)
	set("storage", "key_file", c.Storage.KeyFile)
	set("storage", "known_hosts", c.Storage.KnownHosts)
	set("storage", "state_file", c.Storage.StateFile)
	set("storage", "verify", c.Storage.Verify)
	set("storage", "reconcile_minutes", strconv.Itoa(c.Storage.ReconcileMinutes))
	set("storage", "retry_min_seconds", strconv.Itoa(c.Storage.RetryMinSeconds))
	set("storage", "retry_max_seconds", strconv.Itoa(c.Storage.RetryMaxSeconds))

	set("network", "enabled", strconv.FormatBool(c.Network.Enabled))
	set("network", "interface", c.Network.Interface)
	set("network", "ssid", c.Network.SSID)
	set("network", "password", c.Network.Password)
	set("network", "connection", c.Network.Connection)
	set("network", "check_host", c.Network.CheckHost)
	set("network", "check_port", strconv.Itoa(c.Network.CheckPort))
	set("network", "reconnect_after_failures", strconv.Itoa(c.Network.ReconnectAfterFailures))
	set("network", "reconnect_cooldown_seconds", strconv.Itoa(c.Network.ReconnectCooldownSeconds))
	set("network", "restart_networkmanager", strconv.FormatBool(c.Network.RestartNetworkManager))

	set("logging", "level", c.Logging.Level)

	return f
}

func (c *Config) Save(path string) error {
	if path == "" {
		path = c.Path
	}
	if path == "" {
		path = DefaultPath
	}
	f := c.toINI()
	var buf bytes.Buffer
	if _, err := f.WriteTo(&buf); err != nil {
		return err
	}
	return writeFileAtomic(path, buf.Bytes(), 0o600)
}

// Set updates a single section.key in the file, validates the result and only
// then replaces the original file.
func Set(path, section, key, value string) error {
	if path == "" {
		path = DefaultPath
	}
	schema := Default().toINI()
	schemaSec, err := schema.GetSection(section)
	if err != nil {
		return fmt.Errorf("unknown section %q", section)
	}
	if _, err := schemaSec.GetKey(key); err != nil {
		return fmt.Errorf("unknown key %s.%s", section, key)
	}
	f, err := ini.LoadSources(ini.LoadOptions{IgnoreInlineComment: true}, path)
	if err != nil {
		return err
	}
	f.Section(section).Key(key).SetValue(value)

	var buf bytes.Buffer
	if _, err := f.WriteTo(&buf); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(filepath.Dir(path), ".webcamd-ini-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if _, err := Load(tmpName); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

type loader struct {
	f    *ini.File
	errs []error
}

func (l *loader) key(section, name string) *ini.Key {
	return l.f.Section(section).Key(name)
}

func (l *loader) str(section, name, def string) string {
	k := l.key(section, name)
	if k.Value() == "" {
		return def
	}
	return k.Value()
}

func (l *loader) integer(section, name string, def int) int {
	k := l.key(section, name)
	if k.Value() == "" {
		return def
	}
	v, err := k.Int()
	if err != nil {
		l.errs = append(l.errs, fmt.Errorf("%s.%s: %w", section, name, err))
		return def
	}
	return v
}

func (l *loader) boolean(section, name string, def bool) bool {
	k := l.key(section, name)
	if k.Value() == "" {
		return def
	}
	v, err := k.Bool()
	if err != nil {
		l.errs = append(l.errs, fmt.Errorf("%s.%s: %w", section, name, err))
		return def
	}
	return v
}

func (l *loader) float(section, name string, def float64) float64 {
	k := l.key(section, name)
	if k.Value() == "" {
		return def
	}
	v, err := k.Float64()
	if err != nil {
		l.errs = append(l.errs, fmt.Errorf("%s.%s: %w", section, name, err))
		return def
	}
	return v
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".webcamd-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}
