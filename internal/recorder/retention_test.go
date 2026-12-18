package recorder

import (
	"testing"
	"time"
)

func TestMotionTrackerNoMotionIsDiscarded(t *testing.T) {
	tracker := newMotionTracker(5, 2*time.Second)
	base := time.Date(2026, 12, 18, 12, 0, 0, 0, time.Local)
	for i := 0; i < 10; i++ {
		tracker.Feed(base.Add(time.Duration(i)*200*time.Millisecond), false)
	}
	if got := tracker.Verdict(base, base.Add(time.Minute)); got != verdictDiscard {
		t.Fatalf("verdict = %v, want discard", got)
	}
}

func TestMotionTrackerShortBlipIsDiscarded(t *testing.T) {
	tracker := newMotionTracker(5, 2*time.Second)
	base := time.Date(2026, 12, 18, 12, 0, 0, 0, time.Local)
	for i := 0; i < 4; i++ {
		tracker.Feed(base.Add(time.Duration(i)*200*time.Millisecond), true)
	}
	tracker.Feed(base.Add(4*200*time.Millisecond), false)
	if got := tracker.Verdict(base, base.Add(time.Minute)); got != verdictDiscard {
		t.Fatalf("verdict = %v, want discard for a sub-2s blip", got)
	}
}

func TestMotionTrackerContinuousMotionIsKept(t *testing.T) {
	tracker := newMotionTracker(5, 2*time.Second)
	base := time.Date(2026, 12, 18, 12, 0, 0, 0, time.Local)
	for i := 0; i < 10; i++ {
		tracker.Feed(base.Add(time.Duration(i)*200*time.Millisecond), true)
	}
	if got := tracker.Verdict(base, base.Add(time.Minute)); got != verdictKeep {
		t.Fatalf("verdict = %v, want keep", got)
	}
}

func TestMotionTrackerPendingUntilEventResolves(t *testing.T) {
	tracker := newMotionTracker(5, 2*time.Second)
	base := time.Date(2026, 12, 18, 12, 0, 0, 0, time.Local)
	tracker.Feed(base, true)
	if got := tracker.Verdict(base, base.Add(time.Minute)); got != verdictPending {
		t.Fatalf("verdict = %v, want pending while event is active", got)
	}
	tracker.Feed(base.Add(200*time.Millisecond), false)
	if got := tracker.Verdict(base, base.Add(time.Minute)); got != verdictDiscard {
		t.Fatalf("verdict = %v, want discard after short event ends", got)
	}
}

func TestMotionTrackerEventAcrossBoundaryKeepsBothSegments(t *testing.T) {
	tracker := newMotionTracker(5, 2*time.Second)
	base := time.Date(2026, 12, 18, 12, 0, 0, 0, time.Local)
	start := base.Add(59 * time.Second)
	for i := 0; i < 12; i++ {
		tracker.Feed(start.Add(time.Duration(i)*200*time.Millisecond), true)
	}
	tracker.Finish()

	first := [2]time.Time{base, base.Add(time.Minute)}
	second := [2]time.Time{base.Add(time.Minute), base.Add(2 * time.Minute)}
	if got := tracker.Verdict(first[0], first[1]); got != verdictKeep {
		t.Fatalf("first segment verdict = %v, want keep", got)
	}
	if got := tracker.Verdict(second[0], second[1]); got != verdictKeep {
		t.Fatalf("second segment verdict = %v, want keep", got)
	}
}

func TestMotionTrackerContinuousMotionKeepsAllChunks(t *testing.T) {
	tracker := newMotionTracker(5, 2*time.Second)
	base := time.Date(2026, 12, 18, 12, 0, 0, 0, time.Local)
	for i := 0; i < 5*60*4; i++ {
		tracker.Feed(base.Add(time.Duration(i)*200*time.Millisecond), true)
	}
	tracker.Finish()
	for i := 0; i < 4; i++ {
		start := base.Add(time.Duration(i) * time.Minute)
		end := start.Add(time.Minute)
		if got := tracker.Verdict(start, end); got != verdictKeep {
			t.Fatalf("chunk %d verdict = %v, want keep", i, got)
		}
	}
}

func TestMotionTrackerCooldownTailChunkIsDiscarded(t *testing.T) {
	tracker := newMotionTracker(5, 2*time.Second)
	base := time.Date(2026, 12, 18, 12, 0, 0, 0, time.Local)
	for i := 0; i < 12; i++ {
		tracker.Feed(base.Add(time.Duration(i)*200*time.Millisecond), true)
	}
	tracker.Finish()

	if got := tracker.Verdict(base, base.Add(time.Minute)); got != verdictKeep {
		t.Fatalf("motion chunk verdict = %v, want keep", got)
	}
	tail := base.Add(time.Minute)
	if got := tracker.Verdict(tail, tail.Add(time.Minute)); got != verdictDiscard {
		t.Fatalf("tail chunk verdict = %v, want discard", got)
	}
}

func TestMotionTrackerPruneBefore(t *testing.T) {
	tracker := newMotionTracker(5, 2*time.Second)
	base := time.Date(2026, 12, 18, 12, 0, 0, 0, time.Local)
	for i := 0; i < 12; i++ {
		tracker.Feed(base.Add(time.Duration(i)*200*time.Millisecond), true)
	}
	tracker.Finish()
	tracker.PruneBefore(base.Add(time.Minute))
	if got := tracker.Verdict(base, base.Add(time.Minute)); got != verdictDiscard {
		t.Fatalf("old event survived pruning: verdict = %v", got)
	}
}

func TestSegmentStart(t *testing.T) {
	ts, err := segmentStart("2026-12-18_12-34-56.mp4")
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 12, 18, 12, 34, 56, 0, time.Local)
	if !ts.Equal(want) {
		t.Fatalf("segmentStart = %v, want %v", ts, want)
	}
}
