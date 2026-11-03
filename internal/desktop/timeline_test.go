package desktop

import (
	"slices"
	"testing"
	"time"

	"video-editor/internal/editing"
)

func TestTimelineViewport(t *testing.T) {
	const duration = 10 * time.Hour
	var view timelineViewport
	if view.span(duration) != duration {
		t.Fatal("initial view did not fit the timeline")
	}
	view.setZoom(1000, .75, duration)
	if view.position(.75, duration) != duration*3/4 {
		t.Fatal("zoom lost its anchor")
	}
	view.start = duration
	span := view.span(duration)
	if view.position(1, duration) != duration || view.start != duration-span {
		t.Fatal("scroll escaped the timeline")
	}
	view.setZoom(1, 0, duration)
	if view.start != 0 || view.span(duration) != duration {
		t.Fatal("show all did not restore the complete timeline")
	}
	for _, minimum := range []time.Duration{1, 251 * time.Microsecond, 16 * time.Millisecond, 3 * time.Second, time.Hour} {
		if step := timelineTickStep(minimum); step < minimum || step > minimum*3 {
			t.Fatalf("tick spacing for %s: %s", minimum, step)
		}
	}
}

func TestThumbnailZoomLevelsReuseSamples(t *testing.T) {
	const duration = 64 * time.Second
	var segments editing.Segments
	var timeline editing.Timeline
	timeline.Sync(&segments, duration)
	coarse := timelineThumbnailSlots(nil, &timeline, 0, duration, 8)
	fine := timelineThumbnailSlots(nil, &timeline, 0, duration/2, 8)
	if len(coarse) < 2 || len(fine) <= len(coarse)/2 {
		t.Fatalf("expected finer samples after zoom, got %d coarse and %d fine", len(coarse), len(fine))
	}
	for _, slot := range coarse {
		if slot.start >= duration/2 {
			break
		}
		if !slices.ContainsFunc(fine, func(other thumbnailSlot) bool { return other.source == slot.source }) {
			t.Fatalf("zoom discarded the existing sample at %s", slot.source)
		}
	}
}
