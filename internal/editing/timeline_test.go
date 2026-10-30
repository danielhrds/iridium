package editing

import (
	"testing"
	"time"

	"video-editor/internal/domain"
)

func TestTimelineMapping(t *testing.T) {
	var segments Segments
	for _, bounds := range [][2]time.Duration{{20, 25}, {0, 5}, {10, 12}} {
		if err := segments.Add(bounds[0]*time.Second, bounds[1]*time.Second, 30*time.Second); err != nil {
			t.Fatal(err)
		}
	}
	var timeline Timeline
	timeline.Sync(&segments, 30*time.Second)
	for _, test := range []struct{ edited, source time.Duration }{{0, 20}, {4, 24}, {5, 0}, {9, 4}, {10, 10}, {11, 11}, {12, 12}} {
		source, _, ok := timeline.SourceTime(test.edited * time.Second)
		if !ok || source != test.source*time.Second {
			t.Fatalf("edited %s: source %s, valid %t", test.edited*time.Second, source, ok)
		}
		if test.edited < 12 {
			position, _, ok := timeline.TimelineTime(source)
			if !ok || position != test.edited*time.Second {
				t.Fatalf("source %s: edited %s, valid %t", source, position, ok)
			}
		}
	}
	if _, _, ok := timeline.TimelineTime(7 * time.Second); ok {
		t.Fatal("removed source interval appeared on the edited timeline")
	}
	if first, last := timeline.Visible(5*time.Second, 10*time.Second); first != 1 || last != 2 {
		t.Fatalf("half-open viewport: [%d,%d)", first, last)
	}
	segments.Remove(0)
	timeline.Sync(&segments, 30*time.Second)
	if timeline.Duration() != 7*time.Second {
		t.Fatal("timeline did not follow segment revision")
	}
	segments.Undo()
	timeline.Sync(&segments, 30*time.Second)
	if timeline.Duration() != 12*time.Second {
		t.Fatal("timeline did not follow undo")
	}
	var replacement Segments
	for index := range 5 {
		if err := replacement.Add(time.Duration(index*2)*time.Second, time.Duration(index*2+1)*time.Second, 30*time.Second); err != nil {
			t.Fatal(err)
		}
	}
	timeline.Sync(&replacement, 30*time.Second)
	if timeline.Duration() != 5*time.Second {
		t.Fatal("timeline retained a different sequence with the same revision")
	}
}

func TestTimelineWholeSourceAndPrecision(t *testing.T) {
	var segments Segments
	var timeline Timeline
	duration := 28*time.Second + 333333333*time.Nanosecond
	timeline.Sync(&segments, duration)
	if timeline.Len() != 1 || timeline.Duration() != duration {
		t.Fatal("empty keep list did not show the complete source")
	}
	for _, position := range []time.Duration{0, 1, duration - 1, duration} {
		source, _, ok := timeline.SourceTime(position)
		edited, _, reverseOK := timeline.TimelineTime(source)
		if !ok || !reverseOK || source != position || edited != position {
			t.Fatalf("nanosecond round trip at %s: %s / %s", position, source, edited)
		}
	}
	timeline.Sync(&segments, duration/2)
	if timeline.Duration() != duration/2 {
		t.Fatal("source duration change was ignored")
	}
}

func BenchmarkTimelineVisible(b *testing.B) {
	const count = 100000
	segments := Segments{items: make([]domain.TimeRange, count)}
	for index := range count {
		start := time.Duration(count-index-1) * 2 * time.Second
		segments.items[index] = domain.TimeRange{Start: timestamp(start), End: timestamp(start + time.Second)}
	}
	var timeline Timeline
	timeline.Sync(&segments, 2*count*time.Second)
	b.ReportAllocs()
	b.ResetTimer()
	for index := 0; index < b.N; index++ {
		start := time.Duration(index%(count-10)) * time.Second
		first, last := timeline.Visible(start, start+10*time.Second)
		if last-first != 10 {
			b.Fatal("visibility query visited the wrong range")
		}
		timeline.TimelineTime(timeline.At(first).SourceStart)
	}
}
