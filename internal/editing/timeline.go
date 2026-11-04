package editing

import (
	"cmp"
	"slices"
	"sort"
	"time"

	"video-editor/internal/domain"
)

type TimelineClip struct {
	Start, End             time.Duration
	SourceStart, SourceEnd time.Duration
}

type Timeline struct {
	segments       *Segments
	clips          []TimelineClip
	sourceOrder    []int
	revision       uint64
	sourceDuration time.Duration
	duration       time.Duration
	ready          bool
	err            error
}

func (t *Timeline) Sync(segments *Segments, sourceDuration time.Duration) {
	if t.ready && t.segments == segments && t.revision == segments.Revision() && t.sourceDuration == sourceDuration {
		return
	}
	t.ready, t.revision, t.sourceDuration = true, segments.Revision(), sourceDuration
	t.segments = segments
	t.clips, t.sourceOrder, t.duration = t.clips[:0], t.sourceOrder[:0], 0
	t.err = segments.Validate(sourceDuration)
	if t.err != nil || sourceDuration <= 0 {
		return
	}
	if segments.WholeSource() {
		t.clips = append(t.clips, TimelineClip{End: sourceDuration, SourceEnd: sourceDuration})
		t.sourceOrder = append(t.sourceOrder, 0)
		t.duration = sourceDuration
		return
	}
	for index := range segments.Len() {
		start, end := segments.At(index)
		next := t.duration + (end - start)
		t.clips = append(t.clips, TimelineClip{Start: t.duration, End: next, SourceStart: start, SourceEnd: end})
		t.sourceOrder = append(t.sourceOrder, index)
		t.duration = next
	}
	slices.SortFunc(t.sourceOrder, func(a, b int) int {
		return cmp.Compare(t.clips[a].SourceStart, t.clips[b].SourceStart)
	})
}

func (t *Timeline) refresh() bool {
	if t.segments == nil {
		return false
	}
	t.Sync(t.segments, t.sourceDuration)
	return t.err == nil
}

func (t *Timeline) fragment(index int, start, end time.Duration) segment {
	clip := segment{TimeRange: domain.TimeRange{Start: timestamp(start), End: timestamp(end)}}
	if !t.segments.WholeSource() {
		original := t.segments.items[index]
		clip.muted, clip.gains = original.muted, original.gains
		clip.detached = original.detached
	}
	return clip
}

func (t *Timeline) replace(first, last int, ranges []segment) {
	s := t.segments
	s.record()
	if s.WholeSource() {
		s.items = append(make([]segment, 0, len(ranges)), ranges...)
	} else {
		s.items = slices.Replace(s.items, first, last, ranges...)
	}
	s.recount()
}

func (t *Timeline) Split(position time.Duration) (right int, changed bool) {
	if !t.refresh() {
		return 0, false
	}
	source, index, ok := t.SourceTime(position)
	if !ok {
		return 0, false
	}
	clip := t.At(index)
	if position <= clip.Start || position >= clip.End {
		return 0, false
	}
	t.replace(index, index+1, []segment{
		t.fragment(index, clip.SourceStart, source),
		t.fragment(index, source, clip.SourceEnd),
	})
	return index + 1, true
}

// DeleteRange removes an interval in edited time and preserves the source
// fragments on either side in their existing playback order.
func (t *Timeline) DeleteRange(start, end time.Duration) bool {
	if !t.refresh() || start < 0 || start >= end || end > t.duration {
		return false
	}
	first, last := t.Visible(start, end)
	left, right := t.At(first), t.At(last-1)
	var kept [2]segment
	n := 0
	if start > left.Start {
		kept[n] = t.fragment(first, left.SourceStart, left.SourceStart+(start-left.Start))
		n++
	}
	if end < right.End {
		kept[n] = t.fragment(last-1, right.SourceStart+(end-right.Start), right.SourceEnd)
		n++
	}
	t.replace(first, last, kept[:n])
	return true
}

func (t *Timeline) TrimLimits(index int) (start, end time.Duration) {
	clip := t.At(index)
	order := sort.Search(len(t.sourceOrder), func(i int) bool {
		return t.At(t.sourceOrder[i]).SourceStart >= clip.SourceStart
	})
	end = t.sourceDuration
	if order > 0 {
		start = t.At(t.sourceOrder[order-1]).SourceEnd
	}
	if order+1 < len(t.sourceOrder) {
		end = t.At(t.sourceOrder[order+1]).SourceStart
	}
	return start, end
}

func (t *Timeline) Trim(index int, start, end time.Duration) bool {
	if !t.refresh() || index < 0 || index >= t.Len() {
		return false
	}
	clip := t.At(index)
	lo, hi := t.TrimLimits(index)
	if start < lo || end > hi || start >= end || start == clip.SourceStart && end == clip.SourceEnd {
		return false
	}
	t.replace(index, index+1, []segment{t.fragment(index, start, end)})
	return true
}

func (t *Timeline) Len() int                  { return len(t.clips) }
func (t *Timeline) Duration() time.Duration   { return t.duration }
func (t *Timeline) At(index int) TimelineClip { return t.clips[index] }
func (t *Timeline) Err() error                { return t.err }

func (t *Timeline) Visible(start, end time.Duration) (first, last int) {
	first = sort.Search(len(t.clips), func(index int) bool { return t.clips[index].End > start })
	if end <= start {
		return first, first
	}
	last = sort.Search(len(t.clips), func(index int) bool { return t.clips[index].Start >= end })
	return first, max(first, last)
}

func (t *Timeline) SourceTime(position time.Duration) (source time.Duration, index int, ok bool) {
	if position < 0 || position > t.duration || len(t.clips) == 0 {
		return 0, -1, false
	}
	if position == t.duration {
		index = len(t.clips) - 1
		return t.clips[index].SourceEnd, index, true
	}
	index = sort.Search(len(t.clips), func(index int) bool { return t.clips[index].End > position })
	clip := t.clips[index]
	return clip.SourceStart + (position - clip.Start), index, true
}

func (t *Timeline) TimelineTime(source time.Duration) (position time.Duration, index int, ok bool) {
	if source < 0 || len(t.sourceOrder) == 0 {
		return 0, -1, false
	}
	order := sort.Search(len(t.sourceOrder), func(order int) bool {
		return t.clips[t.sourceOrder[order]].SourceEnd > source
	})
	if order == len(t.sourceOrder) {
		index = t.sourceOrder[order-1]
		clip := t.clips[index]
		if source == t.sourceDuration && source == clip.SourceEnd {
			return clip.End, index, true
		}
		return 0, -1, false
	}
	index = t.sourceOrder[order]
	clip := t.clips[index]
	if source < clip.SourceStart {
		return 0, -1, false
	}
	return clip.Start + (source - clip.SourceStart), index, true
}
