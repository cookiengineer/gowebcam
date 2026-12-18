package camera

import (
	"strings"
	"testing"
	"time"

	"gowebcam/internal/config"
)

func TestResolveEncoder(t *testing.T) {
	cfg := config.Default()
	cfg.Camera.Encoder = "auto"
	enc, err := ResolveEncoder(cfg, "mjpeg")
	if err != nil || enc != "h264_v4l2m2m" {
		t.Fatalf("auto/mjpeg = %q, %v", enc, err)
	}
	enc, err = ResolveEncoder(cfg, "h264")
	if err != nil || enc != "copy" {
		t.Fatalf("auto/h264 = %q, %v", enc, err)
	}

	cfg.Camera.Encoder = "copy"
	if _, err := ResolveEncoder(cfg, "mjpeg"); err == nil {
		t.Fatal("copy with mjpeg should fail")
	}

	cfg.Camera.Encoder = "x264"
	enc, err = ResolveEncoder(cfg, "mjpeg")
	if err != nil || enc != "libx264" {
		t.Fatalf("x264 = %q, %v", enc, err)
	}
}

func TestIdleArgs(t *testing.T) {
	cfg := config.Default()
	args := strings.Join(IdleArgs(cfg, "mjpeg"), " ")
	for _, want := range []string{
		"-f v4l2",
		"-input_format mjpeg",
		"-video_size 1280x720",
		"fps=5,scale=160:120",
		"-f rawvideo -pix_fmt gray pipe:1",
	} {
		if !strings.Contains(args, want) {
			t.Errorf("idle args missing %q: %s", want, args)
		}
	}
}

func TestRecordArgs(t *testing.T) {
	cfg := config.Default()
	pattern := "/tmp/session/%Y-%m-%d_%H-%M-%S.mp4"
	args := strings.Join(RecordArgs(cfg, "mjpeg", "h264_v4l2m2m", pattern, 10*time.Minute), " ")
	for _, want := range []string{
		"-c:v h264_v4l2m2m",
		"-b:v 4M",
		"-segment_time 600",
		"-segment_format mp4",
		"-strftime 1",
		pattern,
		"-f rawvideo -pix_fmt gray pipe:1",
	} {
		if !strings.Contains(args, want) {
			t.Errorf("record args missing %q: %s", want, args)
		}
	}
}

func TestRecordArgsCopy(t *testing.T) {
	cfg := config.Default()
	args := strings.Join(RecordArgs(cfg, "h264", "copy", "/tmp/x-%Y.mp4", time.Minute), " ")
	if !strings.Contains(args, "-c:v copy") {
		t.Fatalf("copy args missing -c:v copy: %s", args)
	}
	if strings.Contains(args, "-pix_fmt yuv420p") {
		t.Fatalf("copy args must not force a pixel format: %s", args)
	}
}
