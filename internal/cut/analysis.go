package cut

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/probe"
)

type Verdict string

const (
	Candidate  Verdict = "Candidate for stream copy"
	Adjustment Verdict = "Boundary adjustment required"
	Blocked    Verdict = "Stream copy blocked"
	Unknown    Verdict = "Analysis inconclusive"
)

type Request struct {
	Path         string
	VideoStream  int
	AudioStreams []int
	Ranges       []domain.TimeRange
	WholeSource  bool
	Settings     domain.ExportSettings
}

type Boundary struct {
	Requested                      time.Duration
	Previous, Next                 *time.Duration
	PreviousVerified, NextVerified bool
	AccessVerified                 bool
	PacketAligned                  bool
	Description                    string
}

type RangeResult struct {
	In, Out Boundary
	Verdict Verdict
	Reasons []string
}

type Report struct {
	Verdict   Verdict
	Reasons   []string
	Ranges    []RangeResult
	Container domain.Container
	Packets   int
}

type accessPoint struct {
	at             time.Duration
	pts            int64
	previousClosed bool
	leading        bool
}

type streamTiming struct {
	stream                      probe.Stream
	seen, invalid               bool
	firstStart                  time.Duration
	dts                         int64
	lastEnd, groupMin, groupEnd time.Duration
	keys                        []accessPoint
	edges                       []bool
	crossings                   []bool
}

type inspection struct {
	origin   time.Duration
	streams  map[int]*streamTiming
	video    *streamTiming
	requests []time.Duration
	packets  int
}

func newInspection(request Request, metadata probe.Metadata) (*inspection, error) {
	if err := request.Settings.Validate(); err != nil {
		return nil, err
	}
	if request.Settings.Mode != domain.StreamCopy {
		return nil, errors.New("choose stream copy to analyze lossless boundaries")
	}
	if metadata.Duration == nil || len(request.AudioStreams) > 32 {
		return nil, errors.New("analysis requires a known duration, 1–64 kept ranges and at most 32 audio streams")
	}
	ranges := request.Ranges
	if request.WholeSource {
		if len(ranges) > 0 {
			return nil, errors.New("whole-source export cannot also select cut ranges")
		}
		ranges = []domain.TimeRange{{Start: stamp(0), End: stamp(*metadata.Duration)}}
	}
	if len(ranges) == 0 || len(ranges) > 64 {
		return nil, errors.New("analysis requires a whole source or 1–64 kept ranges")
	}
	i := &inspection{streams: make(map[int]*streamTiming)}
	if metadata.StartTime != nil {
		i.origin = *metadata.StartTime
	}
	duration := *metadata.Duration
	// Decimal container duration can round below the exact final stream tick.
	for _, s := range metadata.Streams {
		if s.StartPTS == nil || s.DurationTS == nil || s.TimeBase == nil {
			continue
		}
		if *s.DurationTS < 0 || *s.StartPTS > math.MaxInt64-*s.DurationTS {
			return nil, domain.ErrTimeOverflow
		}
		end, err := timestampDuration(domain.Timestamp{Ticks: *s.StartPTS + *s.DurationTS, TimeBase: *s.TimeBase})
		if err != nil {
			return nil, err
		}
		if i.origin > 0 && end < time.Duration(math.MinInt64)+i.origin || i.origin < 0 && end > time.Duration(math.MaxInt64)+i.origin {
			return nil, domain.ErrTimeOverflow
		}
		duration = max(duration, end-i.origin)
	}
	for _, r := range ranges {
		if err := r.Validate(stamp(duration)); err != nil {
			return nil, err
		}
		start, err := timestampDuration(r.Start)
		if err != nil {
			return nil, err
		}
		end, err := timestampDuration(r.End)
		if err != nil {
			return nil, err
		}
		i.requests = append(i.requests, start, end)
	}
	ordered := slices.Clone(ranges)
	slices.SortFunc(ordered, func(a, b domain.TimeRange) int { n, _ := a.Start.Compare(b.Start); return n })
	for n := 1; n < len(ordered); n++ {
		if order, _ := ordered[n-1].End.Compare(ordered[n].Start); order > 0 {
			return nil, errors.New("kept ranges overlap")
		}
	}
	for _, index := range append([]int{request.VideoStream}, request.AudioStreams...) {
		if i.streams[index] != nil {
			return nil, errors.New("selected stream is duplicated")
		}
		for _, s := range metadata.Streams {
			if s.Index != index {
				continue
			}
			video := index == request.VideoStream
			if s.TimeBase == nil || s.TimeBase.Validate() != nil || (video && (s.Video == nil || s.Video.AttachedPicture)) || (!video && s.Audio == nil) {
				return nil, fmt.Errorf("stream #%d is not a usable selected video/audio stream", index)
			}
			timing := &streamTiming{stream: s, edges: make([]bool, len(i.requests)), crossings: make([]bool, len(i.requests))}
			i.streams[index] = timing
			if video {
				i.video = timing
			}
		}
		if i.streams[index] == nil {
			return nil, fmt.Errorf("selected stream #%d is missing", index)
		}
	}
	return i, nil
}

func (i *inspection) packet(p probe.Packet) error {
	i.packets++
	s := i.streams[p.Stream]
	if s == nil {
		return nil
	}
	if p.PTS == nil || p.DTS == nil || p.Duration == nil || *p.Duration <= 0 || strings.Contains(p.Flags, "C") || (s == i.video && strings.Contains(p.Flags, "D")) {
		s.invalid = true
		return nil
	}
	if *p.PTS > math.MaxInt64-*p.Duration {
		return errors.New("packet timestamp overflow")
	}
	start, err := timestampDuration(domain.Timestamp{Ticks: *p.PTS, TimeBase: *s.stream.TimeBase})
	if err != nil {
		return err
	}
	end, err := timestampDuration(domain.Timestamp{Ticks: *p.PTS + *p.Duration, TimeBase: *s.stream.TimeBase})
	if err != nil || (i.origin > 0 && start < time.Duration(math.MinInt64)+i.origin) || (i.origin < 0 && end > time.Duration(math.MaxInt64)+i.origin) {
		return errors.New("packet time cannot be represented")
	}
	start, end = start-i.origin, end-i.origin
	if s != i.video && end <= 0 {
		return nil
	}
	if !s.seen {
		s.firstStart = start
	}
	if s.seen && *p.DTS <= s.dts {
		s.invalid = true
	}
	for n, at := range i.requests {
		if at == start || at == end {
			s.edges[n] = true
		}
		if start < at && at < end {
			s.crossings[n] = true
		}
	}
	if s == i.video {
		if strings.Contains(p.Flags, "K") {
			if len(s.keys) == 100_000 {
				return errors.New("analysis exceeds the 100,000-keyframe limit")
			}
			closed := len(s.keys) > 0 && s.groupMin >= s.keys[len(s.keys)-1].at && s.groupEnd <= start
			s.keys = append(s.keys, accessPoint{at: start, pts: *p.PTS, previousClosed: closed})
			s.groupMin, s.groupEnd = start, end
		} else if len(s.keys) > 0 {
			s.groupMin, s.groupEnd = min(s.groupMin, start), max(s.groupEnd, end)
			if start < s.keys[len(s.keys)-1].at {
				s.keys[len(s.keys)-1].leading = true
			}
		}
	}
	s.seen, s.dts, s.lastEnd = true, *p.DTS, max(s.lastEnd, end)
	return nil
}

func (i *inspection) boundary(at time.Duration) Boundary {
	b := Boundary{Requested: at}
	for _, key := range i.video.keys {
		if key.at <= at && (b.Previous == nil || key.at > *b.Previous) {
			x := key.at
			b.Previous = &x
		}
		if key.at >= at && (b.Next == nil || key.at < *b.Next) {
			x := key.at
			b.Next = &x
		}
	}
	return b
}

func stamp(at time.Duration) domain.Timestamp {
	return domain.Timestamp{Ticks: int64(at), TimeBase: domain.Rational{Numerator: 1, Denominator: int64(time.Second)}}
}

func timestampDuration(at domain.Timestamp) (time.Duration, error) {
	ticks, err := domain.RescaleTicks(at.Ticks, at.TimeBase, domain.Rational{Numerator: 1, Denominator: int64(time.Second)})
	return time.Duration(ticks), err
}
