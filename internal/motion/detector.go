package motion

import (
	"math"

	"gowebcam/internal/config"
)

// Detector implements a lightweight background-subtraction motion detector.
// It works on raw grayscale frames (one byte per pixel) and is deliberately
// dependency-free so it can be built with CGO_ENABLED=0.
type Detector struct {
	width            int
	height           int
	pixelThreshold   int
	thresholdPercent float64
	minFrames        int
	warmupFrames     int

	bg          []float32
	alpha       float32
	seen        int
	consecutive int
	ratio       float64
}

func New(cfg config.Motion) *Detector {
	warmup := cfg.WarmupSeconds * cfg.FPS
	if warmup < 0 {
		warmup = 0
	}
	return &Detector{
		width:            cfg.Width,
		height:           cfg.Height,
		pixelThreshold:   cfg.PixelThreshold,
		thresholdPercent: cfg.ThresholdPercent,
		minFrames:        cfg.MinMotionFrames,
		warmupFrames:     warmup,
		alpha:            0.05,
	}
}

func (d *Detector) FrameSize() int {
	return d.width * d.height
}

// Feed processes one grayscale frame. The frame slice is not retained.
func (d *Detector) Feed(frame []byte) bool {
	size := d.FrameSize()
	if len(frame) != size {
		return false
	}

	if d.bg == nil {
		d.bg = make([]float32, size)
		for i, v := range frame {
			d.bg[i] = float32(v)
		}
		d.seen = 1
		return false
	}

	changed := 0
	for i, v := range frame {
		diff := float64(v) - float64(d.bg[i])
		if diff < 0 {
			diff = -diff
		}
		if diff > float64(d.pixelThreshold) {
			changed++
		}
		// Slowly adapt the background so lighting changes and parked objects
		// do not trigger forever.
		d.bg[i] = d.bg[i]*(1-d.alpha) + float32(v)*d.alpha
	}

	d.seen++
	d.ratio = float64(changed) / float64(size) * 100

	if d.seen <= d.warmupFrames {
		d.consecutive = 0
		return false
	}

	if d.ratio >= d.thresholdPercent {
		d.consecutive++
	} else {
		d.consecutive = 0
	}

	return d.consecutive >= d.minFrames
}

func (d *Detector) Ratio() float64 {
	return d.ratio
}

func (d *Detector) Reset() {
	d.bg = nil
	d.seen = 0
	d.consecutive = 0
	d.ratio = 0
}

// ChangedPercent is exported for logging and tests.
func ChangedPercent(frame, background []byte) float64 {
	if len(frame) != len(background) || len(frame) == 0 {
		return math.NaN()
	}
	changed := 0
	for i := range frame {
		diff := int(frame[i]) - int(background[i])
		if diff < 0 {
			diff = -diff
		}
		if diff > 25 {
			changed++
		}
	}
	return float64(changed) / float64(len(frame)) * 100
}
