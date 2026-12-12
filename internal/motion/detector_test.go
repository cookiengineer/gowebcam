package motion

import (
	"testing"

	"gowebcam/internal/config"
)

func testConfig(w, h int) config.Motion {
	return config.Motion{
		Enabled:          true,
		Width:            w,
		Height:           h,
		FPS:              5,
		ThresholdPercent: 10,
		PixelThreshold:   10,
		CooldownSeconds:  60,
		WarmupSeconds:    0,
		MinMotionFrames:  1,
	}
}

func TestStaticSceneDoesNotTrigger(t *testing.T) {
	d := New(testConfig(4, 4))
	frame := make([]byte, 16)
	for i := range frame {
		frame[i] = 100
	}
	for i := 0; i < 20; i++ {
		if d.Feed(frame) {
			t.Fatalf("static scene triggered motion on frame %d", i)
		}
	}
}

func TestMovingObjectTriggers(t *testing.T) {
	d := New(testConfig(4, 4))
	bg := make([]byte, 16)
	for i := 0; i < 5; i++ {
		if d.Feed(bg) {
			t.Fatalf("initial background triggered motion")
		}
	}
	moved := make([]byte, 16)
	for i := 0; i < 8; i++ {
		moved[i] = 255
	}
	if !d.Feed(moved) {
		t.Fatalf("expected motion, ratio=%f", d.Ratio())
	}
}

func TestWarmupIgnoresMotion(t *testing.T) {
	cfg := testConfig(4, 4)
	cfg.WarmupSeconds = 1 // 5 frames at 5 fps
	cfg.MinMotionFrames = 1
	d := New(cfg)
	bg := make([]byte, 16)
	moved := make([]byte, 16)
	for i := range moved {
		moved[i] = 255
	}
	if d.Feed(bg) {
		t.Fatal("initial frame triggered")
	}
	for i := 0; i < 4; i++ {
		if d.Feed(moved) {
			t.Fatalf("motion during warmup on frame %d", i)
		}
	}
	if !d.Feed(moved) {
		t.Fatal("motion after warmup did not trigger")
	}
}

func TestWrongFrameSizeIgnored(t *testing.T) {
	d := New(testConfig(4, 4))
	if d.Feed(make([]byte, 15)) {
		t.Fatal("wrong-size frame triggered motion")
	}
}

func TestReset(t *testing.T) {
	d := New(testConfig(4, 4))
	bg := make([]byte, 16)
	d.Feed(bg)
	d.Reset()
	if d.Ratio() != 0 {
		t.Fatalf("ratio after reset = %f", d.Ratio())
	}
	if d.Feed(bg) {
		t.Fatal("first frame after reset should initialize background")
	}
}
