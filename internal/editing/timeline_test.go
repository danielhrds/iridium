package editing

import (
	"slices"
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

func TestTimelineEditsPreserveSourceOrderAndUndo(t *testing.T) {
	const second = time.Second
	var segments Segments
	var timeline Timeline
	timeline.Sync(&segments, 30*second)
	if _, ok := timeline.Split(5 * second); !ok || segments.Len() != 2 {
		t.Fatal("split did not materialize the two source ranges")
	}
	if _, ok := timeline.Split(5 * second); ok {
		t.Fatal("split at a seam created an empty clip")
	}
	if !segments.Undo() || !segments.WholeSource() || segments.CanUndo() {
		t.Fatal("split required more than one undo")
	}
	for _, bounds := range [][2]time.Duration{{20, 25}, {0, 5}, {10, 12}} {
		if err := segments.Add(bounds[0]*second, bounds[1]*second, 30*second); err != nil {
			t.Fatal(err)
		}
	}
	if !timeline.DeleteRange(3*second, 11*second) || segments.Len() != 2 || segments.Duration() != 4*second {
		t.Fatal("deletion did not close the gap across reordered ranges")
	}
	for i, want := range [][2]time.Duration{{20, 23}, {11, 12}} {
		start, end := segments.At(i)
		if start != want[0]*second || end != want[1]*second {
			t.Fatalf("kept clip %d is %s to %s", i, start, end)
		}
	}
	if !segments.Undo() || segments.Len() != 3 || !segments.Redo() {
		t.Fatal("interval deletion was not one reversible edit")
	}
	if timeline.Trim(1, 10*second, 21*second) {
		t.Fatal("trim overlapped a source range elsewhere in the edited sequence")
	}
	if !timeline.Trim(1, 10*second, 12*second) || segments.Duration() != 5*second {
		t.Fatal("trim did not extend to the available source")
	}
	if !timeline.DeleteRange(0, 5*second) || !segments.Empty() {
		t.Fatal("deleting all clips did not leave an explicitly empty timeline")
	}
	timeline.Sync(&segments, 30*second)
	if timeline.Len() != 0 || timeline.Duration() != 0 || !segments.Undo() || !segments.Redo() || !segments.Empty() {
		t.Fatal("empty timeline did not survive projection and history")
	}
}

func TestTimelineProjectionThroughRepeatedEdits(t *testing.T) {
	const tick = time.Millisecond + time.Nanosecond
	const duration = 30 * tick
	type span struct{ start, end time.Duration }
	initial := []span{{20, 26}, {0, 6}, {12, 16}}
	var segments Segments
	for _, clip := range initial {
		if err := segments.Add(clip.start*tick, clip.end*tick, duration); err != nil {
			t.Fatal(err)
		}
	}
	var timeline Timeline
	timeline.Sync(&segments, duration)
	splitAt := func(at time.Duration, wantRight int) bool {
		right, ok := timeline.Split(at)
		return ok && right == wantRight
	}
	states := []struct {
		name  string
		edit  func() bool
		clips []span
	}{
		{"initial", nil, initial},
		{"split first", func() bool { return splitAt(3*tick, 1) }, []span{{20, 23}, {23, 26}, {0, 6}, {12, 16}}},
		{"delete across reordered clips", func() bool { return timeline.DeleteRange(5*tick, 9*tick) }, []span{{20, 23}, {23, 25}, {3, 6}, {12, 16}}},
		{"split shortened clip", func() bool { return splitAt(6*tick, 3) }, []span{{20, 23}, {23, 25}, {3, 4}, {4, 6}, {12, 16}}},
		{"delete exactly on seams", func() bool { return timeline.DeleteRange(3*tick, 8*tick) }, []span{{20, 23}, {12, 16}}},
		{"trim remaining clip", func() bool { return timeline.Trim(1, 11*tick, 15*tick) }, []span{{20, 23}, {11, 15}}},
	}
	check := func(phase string, state int) {
		t.Helper()
		step := states[state]
		timeline.Sync(&segments, duration)
		if timeline.Err() != nil || timeline.Len() != len(step.clips) {
			t.Fatalf("%s %s: got %d clips, error %v", phase, step.name, timeline.Len(), timeline.Err())
		}
		var edited time.Duration
		for index, span := range step.clips {
			start, end := span.start*tick, span.end*tick
			want := TimelineClip{Start: edited, End: edited + end - start, SourceStart: start, SourceEnd: end}
			if got := timeline.At(index); got != want {
				t.Fatalf("%s %s: clip %d = %+v, want %+v", phase, step.name, index, got, want)
			}
			for _, offset := range []time.Duration{0, (end - start) / 2, end - start - 1} {
				source, clip, ok := timeline.SourceTime(edited + offset)
				position, reverseClip, reverseOK := timeline.TimelineTime(start + offset)
				if !ok || !reverseOK || source != start+offset || position != edited+offset || clip != index || reverseClip != index {
					t.Fatalf("%s %s: broken time mapping at clip %d offset %s", phase, step.name, index, offset)
				}
			}
			edited = want.End
		}
		if timeline.Duration() != edited || segments.Duration() != edited {
			t.Fatalf("%s %s: duration = %s / %s, want %s", phase, step.name, timeline.Duration(), segments.Duration(), edited)
		}
		end, index, ok := timeline.SourceTime(edited)
		if !ok || index != len(step.clips)-1 || end != step.clips[index].end*tick {
			t.Fatalf("%s %s: edited end maps to source %s in clip %d, valid %t", phase, step.name, end, index, ok)
		}
		for source := time.Duration(0); source <= duration; source += tick {
			kept := slices.ContainsFunc(step.clips, func(clip span) bool { return source >= clip.start*tick && source < clip.end*tick })
			if _, _, ok := timeline.TimelineTime(source); ok != kept {
				t.Fatalf("%s %s: source %s mapped=%t, want %t", phase, step.name, source, ok, kept)
			}
		}
	}
	for index, state := range states {
		if state.edit != nil && !state.edit() {
			t.Fatalf("%s was rejected", state.name)
		}
		check("edit", index)
	}
	for index := len(states) - 2; index >= 0; index-- {
		if !segments.Undo() {
			t.Fatalf("cannot undo to %s", states[index].name)
		}
		check("undo", index)
	}
	for index := 1; index < len(states); index++ {
		if !segments.Redo() {
			t.Fatalf("cannot redo %s", states[index].name)
		}
		check("redo", index)
	}
}

func TestRejectedTimelineEditsPreservePendingRedo(t *testing.T) {
	const second = time.Second
	const duration = 8 * second
	var segments Segments
	for _, bounds := range [][2]time.Duration{{4, 7}, {0, 2}} {
		if err := segments.Add(bounds[0]*second, bounds[1]*second, duration); err != nil {
			t.Fatal(err)
		}
	}
	var timeline Timeline
	timeline.Sync(&segments, duration)
	if _, ok := timeline.Split(second); !ok {
		t.Fatal("could not set up split")
	}
	split := segments.Ranges()
	if !segments.Undo() {
		t.Fatal("could not set up pending redo")
	}
	original, revision := segments.Ranges(), segments.Revision()
	splitAt := func(at time.Duration) bool {
		_, ok := timeline.Split(at)
		return ok
	}
	for _, test := range []struct {
		name string
		edit func() bool
	}{
		{"split before start", func() bool { return splitAt(-1) }},
		{"split at start", func() bool { return splitAt(0) }},
		{"split at seam", func() bool { return splitAt(3 * second) }},
		{"split at end", func() bool { return splitAt(5 * second) }},
		{"split after end", func() bool { return splitAt(5*second + 1) }},
		{"delete zero length", func() bool { return timeline.DeleteRange(second, second) }},
		{"delete inverted", func() bool { return timeline.DeleteRange(2*second, second) }},
		{"delete before start", func() bool { return timeline.DeleteRange(-1, second) }},
		{"delete after end", func() bool { return timeline.DeleteRange(second, 5*second+1) }},
		{"trim zero length", func() bool { return timeline.Trim(1, second, second) }},
		{"trim overlaps reordered clip", func() bool { return timeline.Trim(1, 0, 4*second+1) }},
		{"trim outside source", func() bool { return timeline.Trim(0, 4*second, duration+1) }},
	} {
		if test.edit() || segments.Revision() != revision || !slices.Equal(segments.Ranges(), original) || !segments.CanRedo() {
			t.Fatalf("%s altered the edit or its history", test.name)
		}
	}
	if !segments.Redo() || !slices.Equal(segments.Ranges(), split) {
		t.Fatal("redo no longer restores the exact split")
	}
}

func BenchmarkTimelineVisible(b *testing.B) {
	const count = 100000
	segments := Segments{items: make([]segment, count)}
	for index := range count {
		start := time.Duration(count-index-1) * 2 * time.Second
		segments.items[index].TimeRange = domain.TimeRange{Start: timestamp(start), End: timestamp(start + time.Second)}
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
