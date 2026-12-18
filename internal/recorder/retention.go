package recorder

import (
	"path/filepath"
	"sync"
	"time"
)

const (
	// Motion sessions always roll over in one-minute chunks so a retained clip
	// contains at most about one minute of padding around an event.
	motionSegmentDuration = time.Minute

	// A clip is kept only when continuous motion lasts at least this long.
	motionRetainDuration = 2 * time.Second

	// Wait briefly after a chunk closes before deciding on it so buffered
	// grayscale frames have been processed.
	segmentSettleDelay = 2 * time.Second
)

type segmentVerdict int

const (
	verdictPending segmentVerdict = iota
	verdictDiscard
	verdictKeep
)

type motionEvent struct {
	start     time.Time
	end       time.Time
	active    bool
	qualified bool
}

// motionTracker turns frame-level motion results into contiguous motion
// events. An event qualifies for retention once it has lasted for
// motionRetainDuration.
type motionTracker struct {
	mu            sync.Mutex
	frameInterval time.Duration
	minDuration   time.Duration
	events        []motionEvent
	active        int
}

func newMotionTracker(fps int, minDuration time.Duration) *motionTracker {
	if fps < 1 {
		fps = 1
	}
	return &motionTracker{
		frameInterval: time.Second / time.Duration(fps),
		minDuration:   minDuration,
		active:        -1,
	}
}

// Feed records one motion detection result at time at.
func (t *motionTracker) Feed(at time.Time, motion bool) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if motion {
		if t.active < 0 {
			t.events = append(t.events, motionEvent{
				start:  at,
				end:    at.Add(t.frameInterval),
				active: true,
			})
			t.active = len(t.events) - 1
		} else {
			t.events[t.active].end = at.Add(t.frameInterval)
		}
		ev := &t.events[t.active]
		if ev.end.Sub(ev.start) >= t.minDuration {
			ev.qualified = true
		}
		return
	}
	t.finishActiveLocked()
}

// Finish closes any ongoing motion event. Used when the recording stream ends.
func (t *motionTracker) Finish() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.finishActiveLocked()
}

func (t *motionTracker) finishActiveLocked() {
	if t.active >= 0 {
		t.events[t.active].active = false
		t.active = -1
	}
}

// Verdict decides whether the segment covering [start, end) should be kept.
// Pending means an active, not-yet-qualified event touches the segment; the
// decision must wait until that event either reaches the duration threshold or
// ends.
func (t *motionTracker) Verdict(start, end time.Time) segmentVerdict {
	t.mu.Lock()
	defer t.mu.Unlock()

	pending := false
	for i := range t.events {
		ev := &t.events[i]
		if !ev.end.After(start) || !ev.start.Before(end) {
			continue
		}
		if ev.qualified {
			return verdictKeep
		}
		if ev.active {
			pending = true
		}
	}
	if pending {
		return verdictPending
	}
	return verdictDiscard
}

// PruneBefore drops finished events that ended at or before cutoff. They can
// no longer overlap any future segment.
func (t *motionTracker) PruneBefore(cutoff time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()

	kept := t.events[:0]
	for _, ev := range t.events {
		if !ev.active && !ev.end.After(cutoff) {
			continue
		}
		kept = append(kept, ev)
	}
	t.events = kept
	if t.active >= 0 {
		t.active = -1
		for i := range t.events {
			if t.events[i].active {
				t.active = i
				break
			}
		}
	}
}

func segmentStart(name string) (time.Time, error) {
	base := name[:len(name)-len(filepath.Ext(name))]
	return time.ParseInLocation("2006-01-02_15-04-05", base, time.Local)
}
