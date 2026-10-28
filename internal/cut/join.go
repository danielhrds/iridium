package cut

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/ffmpeg"
	"video-editor/internal/mediatools"
	"video-editor/internal/probe"
)

type JoinedRange struct {
	SourceStart, SourceEnd time.Duration
	OutputStart, OutputEnd time.Duration
	Streams                []StreamBounds
}

// JoinPlan captures ordered ranges from one source, including whole audio packets.
type JoinPlan struct {
	parts     []*TrimPlan
	durations []time.Duration
	duration  time.Duration
	count     int
	Adjusted  bool
}

func PrepareJoin(ctx context.Context, tools mediatools.Paths, request Request) (*JoinPlan, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	if len(request.Ranges) < 2 {
		return nil, errors.New("keep at least two ranges to join")
	}
	parts, err := prepareTrims(ctx, tools, request, true)
	if err != nil {
		return nil, err
	}
	if request.Settings.Container != domain.MP4 {
		intermediate := request
		intermediate.Settings.Container = domain.MP4
		if err := checkContainer(ctx, tools, parts[0].request.Path, intermediate); err != nil {
			return nil, fmt.Errorf("these streams cannot be joined by the supported stream-copy path; export ranges separately: %w", err)
		}
	}
	p := &JoinPlan{parts: parts, count: len(request.Ranges)}
	for _, part := range parts {
		start, end := part.start, part.end
		for _, stream := range part.streams {
			start, end = min(start, stream.minPTS), max(end, stream.maxEnd)
		}
		normalize, err := ceilMicroseconds(part.start - start)
		if err != nil {
			return nil, err
		}
		duration, err := ceilMicroseconds(end - part.start + normalize)
		if err != nil || p.duration > time.Duration(math.MaxInt64)-duration {
			return nil, domain.ErrTimeOverflow
		}
		p.durations = append(p.durations, duration)
		p.duration += duration
		p.Adjusted = p.Adjusted || part.Adjusted || normalize != 0 || duration != part.end-part.start
	}
	return p, nil
}

func ceilMicroseconds(value time.Duration) (time.Duration, error) {
	if value < 0 || value > time.Duration(math.MaxInt64)-(time.Microsecond-1) {
		return 0, domain.ErrTimeOverflow
	}
	return (value + time.Microsecond - 1) / time.Microsecond * time.Microsecond, nil
}

func microsecondsText(value time.Duration) string {
	if value < 0 {
		return fmt.Sprintf("-%d.%06d", -(value / time.Second), -(value % time.Second / time.Microsecond))
	}
	return fmt.Sprintf("%d.%06d", value/time.Second, value%time.Second/time.Microsecond)
}

func (p *JoinPlan) Duration() time.Duration { return p.duration }
func (p *JoinPlan) Count() int              { return p.count }

func (p *JoinPlan) Ranges() []JoinedRange {
	ranges := make([]JoinedRange, len(p.parts))
	var offset time.Duration
	for n, part := range p.parts {
		ranges[n] = JoinedRange{SourceStart: part.start, SourceEnd: part.end, OutputStart: offset, OutputEnd: offset + p.durations[n], Streams: part.Bounds()}
		offset += p.durations[n]
	}
	return ranges
}

type joinedPart struct {
	metadata       probe.Metadata
	result         TrimResult
	offset, origin time.Duration
}

func ExportJoin(parent context.Context, tools mediatools.Paths, plan *JoinPlan, destination string, acceptAdjusted bool, status func(string)) (result TrimResult, err error) {
	if plan == nil || len(plan.parts) == 0 {
		return result, errors.New("prepare kept ranges before joining")
	}
	if plan.Adjusted && !acceptAdjusted {
		return result, errors.New("accept the shown packet bounds and join spacing before exporting")
	}
	if err = plan.parts[0].checkSource(); err != nil {
		return result, err
	}
	destination, err = filepath.Abs(destination)
	if err != nil {
		return result, err
	}
	container := plan.parts[0].request.Settings.Container
	if !strings.EqualFold(filepath.Ext(destination), "."+string(container)) {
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
	references, err := buildPacketReferences(ctx, probeTool.Path, workspace.Directory(), plan.parts)
	if err != nil {
		return result, err
	}
	defer func() { err = errors.Join(err, references.Close()) }()
	var manifest strings.Builder
	manifest.WriteString("ffconcat version 1.0\n")
	parts := make([]joinedPart, 0, len(plan.parts))
	var offset time.Duration
	for n, part := range plan.parts {
		if status != nil {
			status(fmt.Sprintf("Copying source span %d of %d...", n+1, len(plan.parts)))
		}
		name := fmt.Sprintf("range-%03d.mp4", n)
		// MP4 temporaries retain AAC packet timing that intermediate Matroska
		// muxing can replace with codec-derived durations.
		// Keep source-relative packet times; concat shifts the complete span,
		// including audio preceding the first video frame, via its inpoint.
		args := part.arguments()
		args[len(args)-1] = "mp4"
		copied, err := workspace.Run(ctx, ffmpeg.Request{Executable: encoder.Path, Arguments: args, OutputName: name})
		if err != nil {
			return TrimResult{}, err
		}
		metadata, err := probe.Read(ctx, probeTool.Path, copied.OutputPath)
		if err != nil {
			return TrimResult{}, err
		}
		if n > 0 && !compatibleJoinStreams(parts[0].metadata.Streams, metadata.Streams, true) {
			return TrimResult{}, fmt.Errorf("source span #%d has incompatible streams, time bases or codec headers; export ranges separately", n+1)
		}
		verified, err := part.verifyMetadata(ctx, probeTool.Path, copied.OutputPath, metadata, references, n)
		if err != nil {
			return TrimResult{}, fmt.Errorf("range #%d: %w", n+1, err)
		}
		origin := time.Duration(math.MaxInt64)
		var end time.Duration
		for _, b := range verified.Streams {
			origin = min(origin, b.Start-part.start)
			end = max(end, b.End-part.start)
		}
		if origin < 0 && origin%time.Microsecond != 0 {
			adjustment := time.Microsecond + origin%time.Microsecond
			if origin < time.Duration(math.MinInt64)+adjustment {
				return TrimResult{}, domain.ErrTimeOverflow
			}
			origin -= adjustment
		} else {
			origin = origin / time.Microsecond * time.Microsecond
		}
		duration, err := ceilMicroseconds(end - origin)
		if err != nil || offset > time.Duration(math.MaxInt64)-duration {
			return TrimResult{}, domain.ErrTimeOverflow
		}
		parts = append(parts, joinedPart{metadata: metadata, result: verified, offset: offset, origin: origin})
		fmt.Fprintf(&manifest, "file %s\ninpoint %s\nduration %s\n", name, microsecondsText(origin), microsecondsText(duration))
		offset += duration
	}
	manifestPath := filepath.Join(workspace.Directory(), "ranges.ffconcat")
	if err := os.WriteFile(manifestPath, []byte(manifest.String()), 0600); err != nil {
		return TrimResult{}, err
	}
	if status != nil {
		status("Joining kept ranges without re-encoding...")
	}
	format := "mp4"
	if container == domain.MKV {
		format = "matroska"
	}
	args := []string{"-v", "warning", "-copyts", "-protocol_whitelist", "file", "-f", "concat", "-safe", "1", "-auto_convert", "0", "-i", manifestPath, "-map", "0", "-map_metadata", "0", "-map_chapters", "-1", "-c", "copy", "-avoid_negative_ts", "disabled", "-f", format}
	joined, err := workspace.Run(ctx, ffmpeg.Request{Executable: encoder.Path, Arguments: args, OutputName: "joined." + string(container)})
	if err != nil {
		return TrimResult{}, err
	}
	if joined.LogTruncated || strings.Contains(strings.ToLower(joined.Log), "non-monoton") {
		return TrimResult{}, errors.New("the join required unsafe timestamp corrections and was rejected; export ranges separately")
	}
	if status != nil {
		status("Checking joined packets and playback...")
	}
	packetArgs := []string{"-v", "error", "-copyts", "-protocol_whitelist", "file"}
	if container == domain.MP4 {
		// Inspect stored MP4 sample timing without codec-parser duration inference.
		packetArgs = append(packetArgs, "-fflags", "+noparse+nofillin")
	}
	packetArgs = append(packetArgs, "-i", joined.OutputPath, "-map", "0:v:0", "-c", "copy", "-avoid_negative_ts", "disabled", "-f", "framehash", "-hash", "sha256")
	packets, err := workspace.Run(ctx, ffmpeg.Request{Executable: encoder.Path, Arguments: packetArgs, OutputName: "joined-packets.sha256"})
	if err != nil {
		return TrimResult{}, fmt.Errorf("joined packet inspection failed: %w", err)
	}
	result, err = plan.verify(ctx, probeTool.Path, joined.OutputPath, packets.OutputPath, parts, references)
	if err != nil {
		return TrimResult{}, err
	}
	_, err = workspace.Run(ctx, ffmpeg.Request{Executable: encoder.Path, Arguments: []string{"-v", "error", "-xerror", "-err_detect", "explode", "-threads", "2", "-protocol_whitelist", "file", "-i", joined.OutputPath, "-map", "0:v", "-map", "0:a?", "-f", "null"}, OutputName: "decode-check.null"})
	if err != nil {
		return TrimResult{}, fmt.Errorf("joined output decoding failed: %w", err)
	}
	if err = plan.parts[0].checkSource(); err != nil {
		return TrimResult{}, err
	}
	if err = ctx.Err(); err != nil {
		return TrimResult{}, err
	}
	if err = os.Link(joined.OutputPath, destination); err != nil {
		return TrimResult{}, fmt.Errorf("cannot publish join without overwriting: %w", err)
	}
	result.Path = destination
	return result, nil
}

func compatibleJoinStreams(a, b []probe.Stream, requireSameTimeBase bool) bool {
	if len(a) == 0 || len(a) != len(b) {
		return false
	}
	for n, s := range a {
		t := b[n]
		if s.Type != t.Type || s.Codec != t.Codec || s.ExtradataHash != t.ExtradataHash || s.TimeBase == nil || t.TimeBase == nil || requireSameTimeBase && !reflect.DeepEqual(s.TimeBase, t.TimeBase) {
			return false
		}
		if s.Video != nil {
			if t.Video == nil || s.Video.Width != t.Video.Width || s.Video.Height != t.Video.Height || !reflect.DeepEqual(s.Video.SampleAspectRatio, t.Video.SampleAspectRatio) || !reflect.DeepEqual(s.Video.RotationCCW, t.Video.RotationCCW) {
				return false
			}
		}
		if !reflect.DeepEqual(s.Audio, t.Audio) {
			return false
		}
	}
	return true
}

func (p *JoinPlan) verify(ctx context.Context, executable, path, packetReport string, parts []joinedPart, references *packetReferences) (TrimResult, error) {
	metadata, err := probe.Read(ctx, executable, path)
	if err != nil {
		return TrimResult{}, err
	}
	if !compatibleJoinStreams(parts[0].metadata.Streams, metadata.Streams, false) {
		return TrimResult{}, errors.New("joined output changed stream layout, time base or codec headers")
	}
	type summary struct {
		part, count           int
		min, max, first, last time.Duration
		dts                   int64
		hasDTS, seen          bool
		joinEnd               time.Duration
	}
	sums := make([]summary, len(metadata.Streams))
	observed := make([]struct {
		start, end time.Duration
		seen       bool
	}, len(parts))
	visit := func(packet probe.Packet) error {
		if packet.Stream < 0 || packet.Stream >= len(sums) || packet.PTS == nil || packet.Duration == nil || *packet.Duration <= 0 || *packet.PTS > math.MaxInt64-*packet.Duration {
			return errors.New("joined packet has unusable timing")
		}
		s := &sums[packet.Stream]
		if s.part >= len(parts) {
			return errors.New("joined output contains unexpected extra packets")
		}
		if packet.DTS != nil {
			if s.hasDTS && *packet.DTS <= s.dts {
				return errors.New("joined decode timestamps do not increase")
			}
			s.dts, s.hasDTS = *packet.DTS, true
		}
		base := *metadata.Streams[packet.Stream].TimeBase
		expected := p.parts[s.part].streams[packet.Stream]
		holdEnd, err := p.verifyPacket(references, parts, s.part, packet.Stream, s.count, packet, base)
		if err != nil {
			return fmt.Errorf("range #%d stream #%d packet #%d: %w", s.part+1, expected.metadata.Index, s.count, err)
		}
		s.joinEnd = max(s.joinEnd, holdEnd)
		a, err := timestampDuration(domain.Timestamp{Ticks: *packet.PTS, TimeBase: base})
		if err != nil {
			return err
		}
		b, err := timestampDuration(domain.Timestamp{Ticks: *packet.PTS + *packet.Duration, TimeBase: base})
		if err != nil {
			return err
		}
		r := &observed[s.part]
		if !r.seen {
			r.start, r.end, r.seen = a, b, true
		}
		r.start, r.end = min(r.start, a), max(r.end, b)
		if s.count == 0 {
			s.min, s.max = a, b
		}
		if !s.seen {
			s.first, s.last, s.seen = a, b, true
		}
		s.min, s.max, s.first, s.last = min(s.min, a), max(s.max, b), min(s.first, a), max(s.last, b)
		s.count++
		if s.count == expected.count {
			part := parts[s.part]
			bounds := part.result.Streams[packet.Stream]
			shift := part.offset - part.origin - p.parts[s.part].start
			plannedStart := bounds.Start + shift
			plannedEnd := max(bounds.End+shift, s.joinEnd)
			tick, _ := timestampDuration(domain.Timestamp{Ticks: 1, TimeBase: base})
			inputTick, _ := timestampDuration(domain.Timestamp{Ticks: 1, TimeBase: *part.metadata.Streams[packet.Stream].TimeBase})
			// The concat demuxer represents file offsets in microseconds.
			tolerance := max(tick, inputTick) + time.Microsecond
			if expected.metadata.Audio != nil && p.parts[0].request.Settings.Container == domain.MP4 {
				requestedStart := max(p.parts[s.part].start, bounds.Start)
				requestedEnd := min(p.parts[s.part].end, bounds.End)
				plannedStart = requestedStart + shift
				plannedEnd = requestedEnd + shift
				if s.min > plannedStart+tolerance || s.max < plannedEnd-tolerance {
					return fmt.Errorf("range #%d stream #%d presented audio does not cover the requested interval %s to %s", s.part+1, expected.metadata.Index, plannedStart, plannedEnd)
				}
			} else if absDuration(s.min-(bounds.Start+shift)) > tolerance || absDuration(s.max-plannedEnd) > tolerance {
				problem := fmt.Errorf("joined source span #%d stream #%d bounds %s to %s differ from %s to %s", s.part+1, packet.Stream, s.min, s.max, bounds.Start+shift, plannedEnd)
				return problem
			}
			s.part++
			s.count = 0
			s.joinEnd = 0
		}
		return nil
	}
	err = scanJoinedPacketHashes(ctx, packetReport, metadata.Streams[:1], visit)
	if err == nil && len(metadata.Streams) > 1 {
		// Preserve audio edit-list/partial-packet durations, including AAC padding.
		err = probe.ScanAudioPacketHashes(ctx, executable, path, visit)
	}
	if err != nil {
		return TrimResult{}, err
	}
	result := TrimResult{}
	var minPTS, maxEnd time.Duration
	for n, s := range sums {
		if s.part != len(parts) || s.count != 0 || !s.seen {
			return TrimResult{}, errors.New("joined output lost selected packets")
		}
		if n == 0 {
			minPTS, maxEnd = s.first, s.last
		}
		minPTS, maxEnd = min(minPTS, s.first), max(maxEnd, s.last)
		stream := p.parts[0].streams[n].metadata
		result.Streams = append(result.Streams, StreamBounds{Index: stream.Index, Kind: stream.Type, Codec: stream.Codec, Start: s.first, End: s.last})
	}
	result.Duration = maxEnd - minPTS
	for n := range parts {
		result.Ranges = append(result.Ranges, JoinedRange{SourceStart: p.parts[n].start, SourceEnd: p.parts[n].end, OutputStart: observed[n].start, OutputEnd: observed[n].end, Streams: p.parts[n].Bounds()})
	}
	return result, nil
}
