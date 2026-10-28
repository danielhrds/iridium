package cut

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"math"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/ffmpeg"
	"video-editor/internal/mediatools"
	"video-editor/internal/probe"
)

type StreamBounds struct {
	Index       int
	Kind, Codec string
	Start, End  time.Duration
}

type VideoBoundaryError struct {
	Range RangeResult
	Index int
}

func (*VideoBoundaryError) Error() string {
	return "Choose a verified video boundary below before exporting. Applying it changes the kept range."
}

type trimStream struct {
	metadata                probe.Stream
	firstPTS, endDTS, shift int64
	minPTS, maxEnd          time.Duration
	count                   int
	digest                  hash.Hash
	timing                  packetTiming
}

// TrimPlan captures one source and one range. Its packet bounds are immutable.
type TrimPlan struct {
	request    Request
	identity   os.FileInfo
	streams    []trimStream
	start, end time.Duration
	Adjusted   bool
}

func (p *TrimPlan) Bounds() []StreamBounds {
	result := make([]StreamBounds, len(p.streams))
	for n, s := range p.streams {
		result[n] = StreamBounds{Index: s.metadata.Index, Kind: s.metadata.Type, Codec: s.metadata.Codec, Start: s.minPTS, End: s.maxEnd}
	}
	return result
}

func (p *TrimPlan) Requested() (time.Duration, time.Duration) { return p.start, p.end }

func PrepareTrim(parent context.Context, tools mediatools.Paths, request Request) (*TrimPlan, error) {
	if len(request.Ranges) != 1 {
		return nil, errors.New("select exactly one kept range for this export")
	}
	plans, err := prepareTrims(parent, tools, request, false)
	if err != nil {
		return nil, err
	}
	return plans[0], nil
}

func prepareTrims(parent context.Context, tools mediatools.Paths, request Request, mergeAdjacent bool) ([]*TrimPlan, error) {
	ctx, cancel := context.WithTimeout(parent, 90*time.Second)
	defer cancel()
	path, err := filepath.Abs(request.Path)
	if err != nil {
		return nil, err
	}
	request.Path = path
	identity, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	report, err := Inspect(ctx, tools, request)
	if err != nil {
		return nil, err
	}
	if report.Verdict == Blocked || report.Verdict == Unknown || len(report.Ranges) != len(request.Ranges) {
		return nil, fmt.Errorf("cannot prepare stream copy: %s; %s", report.Verdict, strings.Join(report.Reasons, " "))
	}
	for n, r := range report.Ranges {
		if !r.In.PacketAligned || !r.Out.PacketAligned {
			return nil, &VideoBoundaryError{Range: r, Index: n}
		}
	}
	if mergeAdjacent {
		var ranges []domain.TimeRange
		var reports []RangeResult
		for n, r := range report.Ranges {
			last := len(ranges) - 1
			if last >= 0 && reports[last].Out.Requested == r.In.Requested {
				ranges[last].End = request.Ranges[n].End
				reports[last].Out = r.Out
			} else {
				ranges = append(ranges, request.Ranges[n])
				reports = append(reports, r)
			}
		}
		request.Ranges, report.Ranges = ranges, reports
	}
	binary, err := mediatools.DiscoverFFprobe(ctx, tools.FFprobe)
	if err != nil {
		return nil, err
	}
	metadata, err := probe.Read(ctx, binary.Path, path)
	if err != nil {
		return nil, err
	}
	origin := time.Duration(0)
	if metadata.StartTime != nil {
		origin = *metadata.StartTime
	}
	request.AudioStreams = slices.Clone(request.AudioStreams)
	request.Ranges = slices.Clone(request.Ranges)
	indices := append([]int{request.VideoStream}, request.AudioStreams...)
	streams := make([]probe.Stream, 0, len(indices))
	slots := make(map[int]int, len(indices))
	for _, index := range indices {
		for _, s := range metadata.Streams {
			if s.Index == index {
				slots[index] = len(streams)
				streams = append(streams, s)
			}
		}
	}
	if len(streams) != len(indices) {
		return nil, errors.New("source stream layout changed")
	}
	plans := make([]*TrimPlan, len(report.Ranges))
	for n, r := range report.Ranges {
		part := request
		part.Ranges = slices.Clone(request.Ranges[n : n+1])
		p := &TrimPlan{request: part, identity: identity, start: r.In.Requested, end: r.Out.Requested}
		for _, s := range streams {
			p.streams = append(p.streams, trimStream{metadata: s, digest: sha256.New()})
		}
		plans[n] = p
	}
	err = probe.ScanPacketHashes(ctx, binary.Path, path, func(packet probe.Packet) error {
		slot, selected := slots[packet.Stream]
		if !selected {
			return nil
		}
		if packet.PTS == nil || packet.DTS == nil || packet.Duration == nil || *packet.Duration <= 0 || *packet.PTS > math.MaxInt64-*packet.Duration || *packet.DTS > math.MaxInt64-*packet.Duration {
			return errors.New("source packet has unusable timing")
		}
		base := *streams[slot].TimeBase
		a, err := timestampDuration(domain.Timestamp{Ticks: *packet.PTS, TimeBase: base})
		if err != nil {
			return err
		}
		b, err := timestampDuration(domain.Timestamp{Ticks: *packet.PTS + *packet.Duration, TimeBase: base})
		if err != nil {
			return err
		}
		a, b = a-origin, b-origin
		for _, plan := range plans {
			s := &plan.streams[slot]
			// Preserve whole overlapping audio packets and their original offsets.
			// Their extra content at either edge must be accepted before export.
			outside := a < plan.start || b > plan.end
			if s.metadata.Audio != nil {
				outside = b <= plan.start || a >= plan.end
			}
			if outside {
				continue
			}
			if s.count == 0 {
				s.firstPTS = *packet.PTS
				s.minPTS = a
				s.maxEnd = b
				s.endDTS = *packet.DTS + *packet.Duration
			}
			s.minPTS, s.maxEnd = min(s.minPTS, a), max(s.maxEnd, b)
			s.endDTS = max(s.endDTS, *packet.DTS+*packet.Duration)
			s.count++
			if !strings.HasPrefix(packet.Hash, "SHA256:") || len(packet.Hash) != 71 {
				return errors.New("missing packet SHA256")
			}
			_, _ = s.digest.Write([]byte(packet.Hash))
			if err := s.timing.observe(packet, base); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, plan := range plans {
		for n := range plan.streams {
			s := &plan.streams[n]
			if s.count == 0 {
				return nil, fmt.Errorf("no complete packets from stream #%d fit this range", s.metadata.Index)
			}
			s.shift, err = sourceTicks(plan.start+origin, *s.metadata.TimeBase)
			if err != nil {
				return nil, err
			}
			if s.minPTS != plan.start || s.maxEnd != plan.end {
				plan.Adjusted = true
			}
		}
		if err := validateMkvAudioBoundaries(plan); err != nil {
			return nil, err
		}
	}
	if err = plans[0].checkSource(); err != nil {
		return nil, err
	}
	return plans, nil
}

func validateMkvAudioBoundaries(plan *TrimPlan) error {
	if plan.request.Settings.Container != domain.MKV {
		return nil
	}
	for _, stream := range plan.streams {
		if stream.metadata.Audio != nil && (stream.minPTS < plan.start || stream.maxEnd > plan.end) {
			return fmt.Errorf("Matroska cannot safely present audio packets crossing a cut boundary in stream #%d; choose MP4 or align the range to audio packet boundaries", stream.metadata.Index)
		}
	}
	return nil
}

func sourceTicks(at time.Duration, base domain.Rational) (int64, error) {
	var n, d, r big.Int
	n.Mul(big.NewInt(int64(at)), big.NewInt(base.Denominator))
	d.Mul(big.NewInt(int64(time.Second)), big.NewInt(base.Numerator))
	n.QuoRem(&n, &d, &r)
	r.Abs(&r).Lsh(&r, 1)
	if r.Cmp(&d) >= 0 {
		if at < 0 {
			n.Sub(&n, big.NewInt(1))
		} else {
			n.Add(&n, big.NewInt(1))
		}
	}
	if !n.IsInt64() {
		return 0, domain.ErrTimeOverflow
	}
	return n.Int64(), nil
}

func (p *TrimPlan) checkSource() error {
	current, err := os.Stat(p.request.Path)
	if err != nil || !os.SameFile(p.identity, current) || p.identity.Size() != current.Size() || !p.identity.ModTime().Equal(current.ModTime()) {
		return errors.New("source changed since planning; prepare the export again")
	}
	return nil
}

type TrimResult struct {
	Path     string
	Streams  []StreamBounds
	Duration time.Duration
	Ranges   []JoinedRange
}

type packetEdges struct {
	firstPTS, firstDTS, maxPTS, maxPTSDTS, maxDuration int64
	firstKnown, maxKnown                               bool
}

func ExportTrim(parent context.Context, tools mediatools.Paths, plan *TrimPlan, destination string, acceptAdjusted bool, status func(string)) (result TrimResult, err error) {
	if plan == nil {
		return result, errors.New("prepare an export first")
	}
	if plan.Adjusted && !acceptAdjusted {
		return result, errors.New("accept the displayed packet-boundary adjustments before exporting")
	}
	if err = plan.checkSource(); err != nil {
		return result, err
	}
	destination, err = filepath.Abs(destination)
	if err != nil {
		return result, err
	}
	if !strings.EqualFold(filepath.Ext(destination), "."+string(plan.request.Settings.Container)) {
		return result, errors.New("destination extension must match the chosen MP4/MKV container")
	}
	if _, err = os.Lstat(destination); !os.IsNotExist(err) {
		return result, errors.New("destination already exists or cannot be inspected; choose a new filename")
	}
	ctx, cancel := context.WithTimeout(parent, 30*time.Minute)
	defer cancel()
	encoder, err := mediatools.DiscoverFFmpeg(ctx, tools.FFmpeg)
	if err != nil {
		return result, err
	}
	probeTool, err := mediatools.DiscoverFFprobe(ctx, tools.FFprobe)
	if err != nil {
		return result, err
	}
	workspace, err := ffmpeg.NewWorkspace(filepath.Dir(destination))
	if err != nil {
		return result, err
	}
	defer func() { err = errors.Join(err, workspace.Close()) }()
	if status != nil {
		status("Copying selected streams...")
	}
	output, err := workspace.Run(ctx, ffmpeg.Request{Executable: encoder.Path, Arguments: plan.arguments(), OutputName: "trim." + string(plan.request.Settings.Container)})
	if err != nil {
		return result, err
	}
	if status != nil {
		status("Checking exported packets and playback...")
	}
	result, err = plan.verify(ctx, probeTool.Path, output.OutputPath)
	if err != nil {
		return TrimResult{}, err
	}
	_, err = workspace.Run(ctx, ffmpeg.Request{Executable: encoder.Path, Arguments: []string{"-v", "error", "-xerror", "-err_detect", "explode", "-threads", "2", "-protocol_whitelist", "file", "-i", output.OutputPath, "-map", "0:v", "-map", "0:a?", "-f", "null"}, OutputName: "decode-check.null"})
	if err != nil {
		return TrimResult{}, fmt.Errorf("export decoding failed: %w", err)
	}
	if err = plan.checkSource(); err != nil {
		return TrimResult{}, err
	}
	if err = ctx.Err(); err != nil {
		return TrimResult{}, err
	}
	// Same-volume hard-link creation is atomic and cannot replace an existing
	// destination. Workspace cleanup removes only its temporary link afterward.
	if err = os.Link(output.OutputPath, destination); err != nil {
		return TrimResult{}, fmt.Errorf("cannot publish export without overwriting: %w", err)
	}
	result.Path = destination
	return result, nil
}

func (p *TrimPlan) arguments() []string {
	origin := p.streams[0].firstPTS
	absolute, _ := timestampDuration(domain.Timestamp{Ticks: origin, TimeBase: *p.streams[0].metadata.TimeBase})
	args := []string{"-v", "error", "-copyts", "-seek_timestamp", "1", "-ss", fmt.Sprintf("%.9f", absolute.Seconds()), "-protocol_whitelist", "file", "-i", p.request.Path}
	for _, s := range p.streams {
		args = append(args, "-map", fmt.Sprintf("0:%d", s.metadata.Index))
	}
	args = append(args, "-map_metadata", "0", "-map_chapters", "-1", "-c", "copy", "-avoid_negative_ts", "disabled")
	for n, s := range p.streams {
		b := s.metadata.TimeBase
		filter := fmt.Sprintf("setts=time_base=%d/%d:prescale=1:pts=PTS:dts=DTS,trim=start=%d:end=%d:end_type=dts:trim_packets=0,setts=pts=PTS-(%d):dts=DTS-(%d)", b.Numerator, b.Denominator, s.firstPTS, s.endDTS, s.shift, s.shift)
		args = append(args, fmt.Sprintf("-bsf:%d", n), filter)
	}
	format := "mp4"
	if p.request.Settings.Container == domain.MKV {
		format = "matroska"
	}
	return append(args, "-f", format)
}

func (p *TrimPlan) verify(ctx context.Context, executable, path string) (TrimResult, error) {
	metadata, err := probe.Read(ctx, executable, path)
	if err != nil {
		return TrimResult{}, err
	}
	result, _, err := p.verifyMetadata(ctx, executable, path, metadata)
	return result, err
}

func (p *TrimPlan) verifyMetadata(ctx context.Context, executable, path string, metadata probe.Metadata) (TrimResult, []packetEdges, error) {
	if len(metadata.Streams) != len(p.streams) {
		return TrimResult{}, nil, errors.New("export stream count differs from the plan")
	}
	type summary struct {
		digest   hash.Hash
		count    int
		min, max time.Duration
		dts      int64
		seen     bool
		hasDTS   bool
		timing   packetTiming
	}
	sums := make([]summary, len(p.streams))
	edges := make([]packetEdges, len(p.streams))
	for n, stream := range metadata.Streams {
		source := p.streams[n].metadata
		if stream.Codec != source.Codec || stream.Type != source.Type || stream.TimeBase == nil || (source.Video != nil && (stream.Video == nil || stream.Video.Width != source.Video.Width || stream.Video.Height != source.Video.Height)) || (source.Audio != nil && (stream.Audio == nil || stream.Audio.Channels != source.Audio.Channels)) {
			return TrimResult{}, nil, errors.New("export changed a selected stream's codec or layout")
		}
		sums[n].digest = sha256.New()
	}
	err := probe.ScanPacketHashes(ctx, executable, path, func(packet probe.Packet) error {
		if packet.Stream < 0 || packet.Stream >= len(sums) || packet.PTS == nil || packet.Duration == nil || *packet.Duration <= 0 || *packet.PTS > math.MaxInt64-*packet.Duration {
			return errors.New("export has invalid packet timing")
		}
		s := &sums[packet.Stream]
		edge := &edges[packet.Stream]
		base := *metadata.Streams[packet.Stream].TimeBase
		if err := s.timing.observe(packet, base); err != nil {
			return err
		}
		if packet.DTS != nil && s.hasDTS && *packet.DTS <= s.dts {
			return errors.New("export decode timestamps do not increase")
		}
		a, err := timestampDuration(domain.Timestamp{Ticks: *packet.PTS, TimeBase: base})
		if err != nil {
			return err
		}
		b, err := timestampDuration(domain.Timestamp{Ticks: *packet.PTS + *packet.Duration, TimeBase: base})
		if err != nil {
			return err
		}
		if !s.seen {
			s.min, s.max = a, b
			edge.firstPTS = *packet.PTS
			if packet.DTS != nil {
				edge.firstDTS, edge.firstKnown = *packet.DTS, true
			}
		}
		if !s.seen || *packet.PTS > edge.maxPTS {
			edge.maxPTS, edge.maxDuration, edge.maxKnown = *packet.PTS, *packet.Duration, packet.DTS != nil
			if packet.DTS != nil {
				edge.maxPTSDTS = *packet.DTS
			}
		}
		s.min, s.max = min(s.min, a), max(s.max, b)
		s.seen = true
		// Matroska does not store DTS; ffprobe may not reconstruct the first
		// reordered packets. Compare decode timestamps only when represented.
		if packet.DTS != nil {
			s.dts, s.hasDTS = *packet.DTS, true
		}
		s.count++
		_, _ = s.digest.Write([]byte(packet.Hash))
		return nil
	})
	if err != nil {
		return TrimResult{}, nil, err
	}
	result := TrimResult{}
	for n, s := range sums {
		expected := p.streams[n]
		if s.count != expected.count || !slices.Equal(s.digest.Sum(nil), expected.digest.Sum(nil)) {
			return TrimResult{}, nil, fmt.Errorf("stream #%d exported packets differ from the accepted plan", expected.metadata.Index)
		}
		sourceTick, _ := timestampDuration(domain.Timestamp{Ticks: 1, TimeBase: *expected.metadata.TimeBase})
		outputTick, _ := timestampDuration(domain.Timestamp{Ticks: 1, TimeBase: *metadata.Streams[n].TimeBase})
		tolerance := max(sourceTick, outputTick) + time.Nanosecond
		audio := expected.metadata.Audio != nil
		if err := s.timing.check(expected.timing, tolerance, audio, audio || !strings.Contains(metadata.Format, "matroska")); err != nil {
			return TrimResult{}, nil, fmt.Errorf("stream #%d packet timing: %w", expected.metadata.Index, err)
		}
		if absDuration(s.min-(expected.minPTS-p.start)) > tolerance || absDuration(s.max-(expected.maxEnd-p.start)) > tolerance {
			return TrimResult{}, nil, fmt.Errorf("stream #%d actual bounds %s to %s differ from planned %s to %s (timestamp precision %s)", expected.metadata.Index, s.min+p.start, s.max+p.start, expected.minPTS, expected.maxEnd, tolerance)
		}
		result.Streams = append(result.Streams, StreamBounds{Index: expected.metadata.Index, Kind: expected.metadata.Type, Codec: expected.metadata.Codec, Start: s.min + p.start, End: s.max + p.start})
		if n == 0 {
			result.Duration = s.max - s.min
		}
	}
	return result, edges, nil
}

func absDuration(value time.Duration) time.Duration {
	if value == time.Duration(math.MinInt64) {
		return time.Duration(math.MaxInt64)
	}
	if value < 0 {
		return -value
	}
	return value
}
