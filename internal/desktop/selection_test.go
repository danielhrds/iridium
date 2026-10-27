package desktop

import (
	"testing"
	"time"
)

func TestRangeSelectionValidation(t *testing.T) {
	var s rangeSelection
	if s.set(0, time.Second) == nil {
		t.Fatal("selection accepted without a duration")
	}
	s.updateDuration(10 * time.Second)
	if s.start() != 0 || s.end() != 10*time.Second {
		t.Fatal("initial selection did not include the whole video")
	}
	start := time.Second + 16666667*time.Nanosecond
	if err := s.set(start, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	previous := s.interval
	for _, interval := range [][2]time.Duration{{-1, time.Second}, {time.Second, time.Second}, {2 * time.Second, time.Second}, {0, 11 * time.Second}} {
		if s.set(interval[0], interval[1]) == nil || s.interval != previous {
			t.Fatalf("invalid selection changed accepted range: %v", interval)
		}
	}
	if s.start() != start || s.length() != 5*time.Second-start {
		t.Fatal("source timestamp precision was lost")
	}
	length, err := s.interval.Duration()
	if err != nil {
		t.Fatal(err)
	}
	if order, err := length.Compare(selectionTimestamp(s.length())); err != nil || order != 0 {
		t.Fatal("displayed duration disagrees with domain range")
	}
}

func TestRangeMarkerBounds(t *testing.T) {
	var s rangeSelection
	s.updateDuration(6 * time.Second)
	s.drag(selectionIn, 2*time.Second)
	s.drag(selectionOut, 4*time.Second)
	s.drag(selectionIn, 5*time.Second)
	if s.start() != 4*time.Second-time.Millisecond {
		t.Fatal("In crossed Out")
	}
	s.drag(selectionOut, 0)
	if s.end() != 4*time.Second {
		t.Fatal("Out crossed In")
	}
	s.drag(selectionIn, -time.Second)
	s.drag(selectionOut, 9*time.Second)
	if s.start() != 0 || s.end() != s.duration {
		t.Fatal("markers exceeded source bounds")
	}
	if err := s.interval.Validate(selectionTimestamp(s.duration)); err != nil {
		t.Fatal(err)
	}
}

func TestSelectionDurationRefinement(t *testing.T) {
	var s rangeSelection
	s.updateDuration(10 * time.Second)
	s.updateDuration(12 * time.Second)
	if s.end() != 12*time.Second {
		t.Fatal("whole-video selection did not follow refined duration")
	}
	if err := s.set(2*time.Second, 8*time.Second); err != nil {
		t.Fatal(err)
	}
	s.updateDuration(9 * time.Second)
	if s.start() != 2*time.Second || s.end() != 8*time.Second {
		t.Fatal("duration refinement overwrote selected interval")
	}
	s.updateDuration(time.Second)
	if s.start() != 0 || s.end() != time.Second {
		t.Fatal("shortened duration left invalid selection")
	}
}
