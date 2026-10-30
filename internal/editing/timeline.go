package editing

import (
	"cmp"
	"slices"
	"sort"
	"time"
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
	if segments.Len() == 0 {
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
