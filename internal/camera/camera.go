package camera

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"gowebcam/internal/config"
)

type Device struct {
	Path    string
	Name    string
	Capture bool
}

// ListDevices returns the video devices known to the kernel, with a best-effort
// indication of which ones expose capture capability.
func ListDevices() ([]Device, error) {
	paths, err := filepath.Glob("/sys/class/video4linux/video*")
	if err != nil {
		return nil, err
	}
	sort.Strings(paths)

	devices := make([]Device, 0, len(paths))
	for _, sys := range paths {
		nameBytes, _ := os.ReadFile(filepath.Join(sys, "name"))
		name := strings.TrimSpace(string(nameBytes))
		path := "/dev/" + filepath.Base(sys)

		capture := true
		if capsBytes, err := os.ReadFile(filepath.Join(sys, "device_caps")); err == nil {
			capsText := strings.TrimSpace(string(capsBytes))
			capsText = strings.TrimPrefix(capsText, "0x")
			if caps, err := strconv.ParseUint(capsText, 16, 64); err == nil {
				const (
					capVideoCapture       = 0x00000001
					capVideoCaptureMPlane = 0x00001000
					capMetaCapture        = 0x00800000
				)
				capture = (caps&capVideoCapture != 0 || caps&capVideoCaptureMPlane != 0) && caps&capMetaCapture == 0
			}
		}

		devices = append(devices, Device{Path: path, Name: name, Capture: capture})
	}
	return devices, nil
}

func FirstCaptureDevice() string {
	devices, err := ListDevices()
	if err != nil {
		return "/dev/video0"
	}
	for _, d := range devices {
		if d.Capture {
			return d.Path
		}
	}
	return "/dev/video0"
}

// ProbeFormats asks v4l2-ctl, falling back to ffmpeg, for the supported formats.
func ProbeFormats(ctx context.Context, device string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	out, err := exec.CommandContext(ctx, "v4l2-ctl", "-d", device, "--list-formats-ext").CombinedOutput()
	if err == nil && len(out) > 0 {
		return string(out), nil
	}

	out2, err2 := exec.CommandContext(ctx, "ffmpeg", "-hide_banner", "-f", "v4l2", "-list_formats", "all", "-i", device).CombinedOutput()
	if len(out2) > 0 {
		return string(out2), nil
	}
	if err != nil {
		return "", fmt.Errorf("probe %s: %v: %s", device, err, strings.TrimSpace(string(out)))
	}
	return "", fmt.Errorf("probe %s: %v", device, err2)
}

func ResolveInputFormat(ctx context.Context, device, requested string) (string, error) {
	format := strings.ToLower(strings.TrimSpace(requested))
	if format != "" && format != "auto" {
		return format, nil
	}

	output, err := ProbeFormats(ctx, device)
	if err != nil {
		return "", err
	}
	upper := strings.ToUpper(output)
	switch {
	case strings.Contains(upper, "MJPG"), strings.Contains(upper, "MJPEG"):
		return "mjpeg", nil
	case strings.Contains(upper, "H264"):
		return "h264", nil
	case strings.Contains(upper, "YUYV"):
		return "yuyv", nil
	default:
		return "", fmt.Errorf("no supported input format found for %s", device)
	}
}

// ResolveEncoder maps "auto" to the best available encoder for the input format.
func ResolveEncoder(cfg *config.Config, inputFormat string) (string, error) {
	encoder := strings.ToLower(strings.TrimSpace(cfg.Camera.Encoder))
	switch encoder {
	case "", "auto":
		if inputFormat == "h264" {
			return "copy", nil
		}
		return "h264_v4l2m2m", nil
	case "copy":
		if inputFormat != "h264" {
			return "", fmt.Errorf("encoder=copy requires input_format=h264, got %s", inputFormat)
		}
		return "copy", nil
	case "x264":
		return "libx264", nil
	case "h264_v4l2m2m":
		return "h264_v4l2m2m", nil
	default:
		return "", fmt.Errorf("unsupported encoder %q", encoder)
	}
}

func inputArgs(cfg *config.Config, inputFormat string) []string {
	args := []string{
		"-f", "v4l2",
		"-thread_queue_size", "512",
		"-input_format", inputFormat,
		"-video_size", fmt.Sprintf("%dx%d", cfg.Camera.Width, cfg.Camera.Height),
		"-framerate", strconv.Itoa(cfg.Camera.FPS),
	}
	if inputFormat == "h264" {
		args = append(args, "-fflags", "+genpts")
	}
	args = append(args, "-i", cfg.Camera.Device)
	return args
}

func motionFilter(cfg *config.Config) string {
	return fmt.Sprintf("fps=%d,scale=%d:%d:flags=fast_bilinear,format=gray",
		cfg.Motion.FPS, cfg.Motion.Width, cfg.Motion.Height)
}

func baseArgs() []string {
	return []string{"ffmpeg", "-hide_banner", "-loglevel", "warning", "-nostdin"}
}

// IdleArgs returns the ffmpeg command used while waiting for motion. It only
// decodes a tiny grayscale stream and writes it to stdout.
func IdleArgs(cfg *config.Config, inputFormat string) []string {
	args := append(baseArgs(), inputArgs(cfg, inputFormat)...)
	args = append(args,
		"-map", "0:v", "-an",
		"-vf", motionFilter(cfg),
		"-f", "rawvideo", "-pix_fmt", "gray", "pipe:1",
	)
	return args
}

// RecordArgs returns the ffmpeg command used for an active recording session.
// It writes MP4 segments of segmentDuration into pattern and simultaneously
// emits the low-resolution grayscale frames used for continued motion
// detection.
func RecordArgs(cfg *config.Config, inputFormat, encoder, pattern string, segmentDuration time.Duration) []string {
	args := append(baseArgs(), inputArgs(cfg, inputFormat)...)
	args = append(args, "-map", "0:v", "-an")

	switch encoder {
	case "copy":
		args = append(args, "-c:v", "copy")
	case "libx264":
		args = append(args,
			"-c:v", "libx264", "-preset", "ultrafast", "-tune", "zerolatency",
			"-b:v", cfg.Camera.Bitrate, "-pix_fmt", "yuv420p",
			"-g", strconv.Itoa(cfg.Camera.FPS*2),
		)
	default:
		args = append(args,
			"-c:v", "h264_v4l2m2m",
			"-b:v", cfg.Camera.Bitrate,
			"-pix_fmt", "yuv420p",
			"-g", strconv.Itoa(cfg.Camera.FPS*2),
		)
	}

	args = append(args,
		"-f", "segment",
		"-segment_time", strconv.Itoa(int(segmentDuration/time.Second)),
		"-reset_timestamps", "1",
		"-segment_format", "mp4",
		"-strftime", "1",
		pattern,
		"-map", "0:v", "-an",
		"-vf", motionFilter(cfg),
		"-f", "rawvideo", "-pix_fmt", "gray", "pipe:1",
	)
	return args
}

// ReadFrames reads fixed-size grayscale frames from r and invokes fn for each.
func ReadFrames(r io.Reader, width, height int, fn func([]byte)) error {
	size := width * height
	if size <= 0 {
		return errors.New("invalid frame size")
	}
	buf := make([]byte, size)
	for {
		if _, err := io.ReadFull(r, buf); err != nil {
			return err
		}
		fn(buf)
	}
}

type Process struct {
	cmd     *exec.Cmd
	Stdout  io.ReadCloser
	log     *slog.Logger
	done    chan struct{}
	waitErr error
	once    sync.Once
}

func Start(args []string, log *slog.Logger) (*Process, error) {
	if len(args) == 0 {
		return nil, errors.New("empty command")
	}
	cmd := exec.Command(args[0], args[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}

	p := &Process{cmd: cmd, Stdout: stdout, log: log, done: make(chan struct{})}

	go func() {
		scanner := bufio.NewScanner(stderr)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			lower := strings.ToLower(line)
			if strings.Contains(lower, "error") || strings.Contains(lower, "failed") ||
				strings.Contains(lower, "unable") || strings.Contains(lower, "invalid") {
				log.Warn("ffmpeg", "message", line)
			} else {
				log.Debug("ffmpeg", "message", line)
			}
		}
	}()

	go func() {
		p.waitErr = cmd.Wait()
		close(p.done)
	}()

	return p, nil
}

func (p *Process) Wait() error {
	<-p.done
	return p.waitErr
}

func (p *Process) Done() <-chan struct{} {
	return p.done
}

// Stop asks ffmpeg to finalize its outputs and waits up to timeout. If it does
// not exit, the whole process group is killed.
func (p *Process) Stop(timeout time.Duration) error {
	p.once.Do(func() {
		if p.cmd.Process != nil {
			_ = p.cmd.Process.Signal(syscall.SIGINT)
			select {
			case <-p.done:
				return
			case <-time.After(timeout):
				_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
				<-p.done
			}
		}
	})
	return p.waitErr
}

func ValidateFile(ctx context.Context, path string) bool {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ffprobe",
		"-v", "error",
		"-select_streams", "v:0",
		"-show_entries", "stream=codec_name",
		"-of", "csv=p=0",
		path,
	).Output()
	return err == nil && strings.TrimSpace(string(out)) != ""
}

// RemuxFaststart rewrites an MP4 so its index is at the front, which makes the
// uploaded file seekable without downloading it completely. dst must not exist.
func RemuxFaststart(ctx context.Context, src, dst string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ffmpeg",
		"-hide_banner", "-loglevel", "error", "-nostdin",
		"-i", src,
		"-c", "copy",
		"-movflags", "+faststart",
		"-f", "mp4",
		"-y", dst,
	).CombinedOutput()
	if err != nil {
		return fmt.Errorf("faststart remux: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func TestCapture(ctx context.Context, cfg *config.Config, inputFormat string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	args := append(baseArgs(), inputArgs(cfg, inputFormat)...)
	args = append(args, "-t", "1", "-f", "null", "-")
	out, err := exec.CommandContext(ctx, args[0], args[1:]...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("capture test: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func TestEncoder(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ffmpeg",
		"-hide_banner", "-loglevel", "error", "-nostdin",
		"-f", "lavfi", "-i", "testsrc=size=320x240:rate=10",
		"-t", "1", "-c:v", "h264_v4l2m2m", "-pix_fmt", "yuv420p",
		"-f", "null", "-",
	).CombinedOutput()
	if err != nil {
		return fmt.Errorf("h264_v4l2m2m test: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
