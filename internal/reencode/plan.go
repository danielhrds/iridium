package reencode

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"video-editor/internal/domain"
)

const (
	maxSegments     = 64
	maxAudioTracks  = 32
	ffmpegTimeScale = 1_000_000
)

var errAMFSourceCadence = errors.New("Source FPS is unavailable with AV1 AMF when joining video segments or adding a video tail; choose an explicit Output FPS or a different encoder")

type Segment struct {
	RequestedRange domain.TimeRange
	InputRange     domain.TimeRange
	OutputRange    domain.TimeRange
}

type Plan struct {
	inputPath         string
	filterGraph       string
	outputMaps        []string
	container         domain.Container
	requestedDuration domain.Timestamp
	targetDuration    domain.Timestamp
	segments          []Segment
	inputArguments    []string
	bufferedFrames    int
	strictDecoding    bool
	cadence           *VideoCadence
	maxBytes          int64
	externalSamples   [][]audioSamplePlacement
	audioOutput       domain.AudioOutput
	mixedSamples      int64
	mode              domain.ExportMode
	videoFilters      string
}

func BuildPlan(request domain.ExportRequest, bufferedFrames int) (Plan, error) {
	if request.Settings.Video.Active() {
		return Plan{}, errors.New("image edits require Prepare with inspected source geometry")
	}
	plan, err := buildPlan(request, bufferedFrames)
	if err != nil {
		return Plan{}, err
	}
	if err := plan.configureFilters(request, ffmpegTimeBase(), nil, false, false); err != nil {
		return Plan{}, err
	}
	return plan, nil
}

func buildPlan(request domain.ExportRequest, bufferedFrames int) (Plan, error) {
	if bufferedFrames <= 0 || bufferedFrames > math.MaxInt32 {
		return Plan{}, errors.New("FFmpeg frame-buffer budget must be between 1 and 2147483647 frames")
	}
	if request.Settings.Mode != domain.Reencode && request.Settings.Mode != domain.Hybrid {
		return Plan{}, errors.New("re-encode planning requires explicit Re-encode mode")
	}
	if err := request.Validate(); err != nil {
		return Plan{}, err
	}
	if len(request.Project.Clips) > maxSegments {
		return Plan{}, fmt.Errorf("re-encode planning supports at most %d kept segments", maxSegments)
	}
	if request.AudioCount() > maxAudioTracks {
		return Plan{}, fmt.Errorf("re-encode planning supports at most %d audio streams", maxAudioTracks)
	}

	assetID := request.VideoSourceID()
	var source domain.Asset
	for _, asset := range request.Project.Assets {
		if asset.ID == assetID {
			source = asset
			break
		}
	}
	path, err := filepath.Abs(source.Path)
	if err != nil {
		return Plan{}, fmt.Errorf("resolve re-encode source: %w", err)
	}
	segments, err := planSegments(request.Project.Clips)
	if err != nil {
		return Plan{}, err
	}
	target := ffmpegTimestamp(videoEndTicks(segments))
	duration, err := request.Project.Duration()
	if err != nil {
		return Plan{}, err
	}
	for i := range request.ExternalAudio {
		end := request.ExternalAudio[i].TimelineEnd()
		ticks, err := domain.RescaleTicks(int64(end), domain.Rational{Numerator: 1, Denominator: int64(time.Second)}, ffmpegTimeBase())
		if err != nil {
			return Plan{}, err
		}
		if ticks > target.Ticks {
			target = ffmpegTimestamp(ticks)
			duration = domain.Timestamp{Ticks: int64(end), TimeBase: domain.Rational{Numerator: 1, Denominator: int64(time.Second)}}
		}
	}
	if target.Ticks <= 0 {
		return Plan{}, errors.New("export has no media at FFmpeg microsecond precision")
	}
	if request.Settings.Mode == domain.Hybrid && (len(segments) == 0 || target.Ticks > videoEndTicks(segments)) {
		return Plan{}, errors.New("hybrid export cannot generate black video for an audio tail; use Precise / Re-encode")
	}
	cadence, err := planCadence(request.Settings.FrameRate, target.Ticks)
	if err != nil {
		return Plan{}, err
	}
	plan := Plan{
		inputPath: path, container: request.Settings.Container,
		requestedDuration: duration, targetDuration: target,
		segments: segments, bufferedFrames: bufferedFrames, cadence: cadence,
		mode: request.Settings.Mode,
	}
	if request.Settings.MaxBytes != nil {
		plan.maxBytes = *request.Settings.MaxBytes
	}
	plan.audioOutput = request.Settings.Audio
	if plan.audioOutput.Mix {
		plan.mixedSamples, err = domain.RescaleTicks(target.Ticks, target.TimeBase, domain.Rational{Numerator: 1, Denominator: plan.audioOutput.SampleRate})
		if err != nil {
			return Plan{}, err
		}
		if plan.mixedSamples <= 0 {
			return Plan{}, errors.New("mixed output contains no audio sample at the selected sample rate")
		}
	}
	return plan, nil
}

func (plan *Plan) configureFilters(request domain.ExportRequest, videoBase domain.Rational, tailRate *domain.Rational, fullRange, preserveNominalRate bool) error {
	if plan.mode == domain.Hybrid {
		plan.configureAudioFilters(request)
		return nil
	}
	cuts := make([][2]int64, len(plan.segments))
	for i, segment := range plan.segments {
		for edge, boundary := range [...]domain.Timestamp{segment.RequestedRange.Start, segment.RequestedRange.End} {
			tick, err := videoCutTick(boundary, videoBase)
			if err != nil {
				return fmt.Errorf("segment %d video boundary: %w", i+1, err)
			}
			cuts[i][edge] = tick
		}
		if cuts[i][0] >= cuts[i][1] {
			return fmt.Errorf("segment %d contains no video timestamp at the source precision", i+1)
		}
	}
	plan.filterGraph, plan.outputMaps, plan.inputArguments = plan.buildFilterGraph(request, videoBase, cuts, tailRate, fullRange, preserveNominalRate)
	return nil
}

func videoCutTick(boundary domain.Timestamp, videoBase domain.Rational) (int64, error) {
	if err := videoBase.Validate(); err != nil {
		return 0, err
	}
	var numerator, denominator, remainder big.Int
	numerator.Mul(big.NewInt(boundary.Ticks), big.NewInt(boundary.TimeBase.Numerator))
	denominator.SetInt64(boundary.TimeBase.Denominator)
	// Positive source timestamps round up at the half-nanosecond boundary
	// when represented on the editor clock.
	if boundary.Ticks > 0 && boundary.TimeBase == (domain.Rational{Numerator: 1, Denominator: 1_000_000_000}) {
		numerator.Lsh(&numerator, 1)
		numerator.Sub(&numerator, big.NewInt(1))
		denominator.Lsh(&denominator, 1)
	}
	numerator.Mul(&numerator, big.NewInt(videoBase.Denominator))
	denominator.Mul(&denominator, big.NewInt(videoBase.Numerator))
	numerator.QuoRem(&numerator, &denominator, &remainder)
	if remainder.Sign() > 0 {
		numerator.Add(&numerator, big.NewInt(1))
	}
	if !numerator.IsInt64() {
		return 0, domain.ErrTimeOverflow
	}
	return numerator.Int64(), nil
}

func (plan Plan) InputPath() string                   { return plan.inputPath }
func (plan Plan) FilterGraph() string                 { return plan.filterGraph }
func (plan Plan) OutputMaps() []string                { return slices.Clone(plan.outputMaps) }
func (plan Plan) Container() domain.Container         { return plan.container }
func (plan Plan) RequestedDuration() domain.Timestamp { return plan.requestedDuration }
func (plan Plan) TargetDuration() domain.Timestamp    { return plan.targetDuration }
func (plan Plan) Segments() []Segment                 { return slices.Clone(plan.segments) }
func (plan Plan) MaxBytes() int64                     { return plan.maxBytes }
func (plan Plan) AudioOutput() domain.AudioOutput     { return plan.audioOutput }
func (plan Plan) Mode() domain.ExportMode             { return plan.mode }

func (plan Plan) Cadence() *VideoCadence {
	if plan.cadence == nil {
		return nil
	}
	return new(*plan.cadence)
}

func (plan Plan) FFmpegFilterArguments() []string {
	return plan.filterArguments(0)
}

func (plan Plan) filterArguments(threads int) []string {
	arguments := plan.inputOptions(threads)
	if threads > 0 {
		arguments = append(arguments, "-filter_complex_threads", fmt.Sprint(threads))
	}
	if plan.filterGraph != "" {
		arguments = append(arguments, "-filter_complex", plan.filterGraph)
	}
	for _, outputMap := range plan.outputMaps {
		arguments = append(arguments, "-map", outputMap)
	}
	if plan.mode == domain.Hybrid {
		return arguments
	}
	return append(arguments, "-fps_mode:v", "passthrough")
}

func (plan Plan) inputCount() int {
	count := 0
	for _, arg := range plan.inputArguments {
		if arg == "-i" {
			count++
		}
	}
	return count
}

func (plan Plan) inputOptions(threads int) []string {
	arguments := []string{"-copyts", "-start_at_zero", "-filter_buffered_frames", fmt.Sprint(plan.bufferedFrames)}
	if plan.strictDecoding {
		arguments = append(arguments, "-xerror")
	}
	decoderThreads := max(1, threads/max(1, plan.inputCount()))
	for _, argument := range plan.inputArguments {
		if argument == "-i" {
			if threads > 0 {
				arguments = append(arguments, "-threads", fmt.Sprint(decoderThreads))
			}
			if plan.strictDecoding {
				arguments = append(arguments, "-err_detect", "explode")
			}
		}
		arguments = append(arguments, argument)
	}
	return arguments
}

func planSegments(clips []domain.Clip) ([]Segment, error) {
	segments := make([]Segment, 0, len(clips))
	var offset int64
	for index, clip := range clips {
		start, err := domain.RescaleTicks(clip.Range.Start.Ticks, clip.Range.Start.TimeBase, ffmpegTimeBase())
		if err != nil {
			return nil, fmt.Errorf("segment %d start: %w", index+1, err)
		}
		end, err := domain.RescaleTicks(clip.Range.End.Ticks, clip.Range.End.TimeBase, ffmpegTimeBase())
		if err != nil {
			return nil, fmt.Errorf("segment %d end: %w", index+1, err)
		}
		if end <= start {
			return nil, fmt.Errorf("segment %d is empty at FFmpeg microsecond precision", index+1)
		}
		duration := end - start
		if offset > math.MaxInt64-duration {
			return nil, domain.ErrTimeOverflow
		}
		segments = append(segments, Segment{
			RequestedRange: clip.Range,
			InputRange:     domain.TimeRange{Start: ffmpegTimestamp(start), End: ffmpegTimestamp(end)},
			OutputRange:    domain.TimeRange{Start: ffmpegTimestamp(offset), End: ffmpegTimestamp(offset + duration)},
		})
		offset += duration
	}
	return segments, nil
}

func (plan *Plan) buildFilterGraph(request domain.ExportRequest, videoBase domain.Rational, cuts [][2]int64, tailRate *domain.Rational, fullRange, preserveNominalRate bool) (string, []string, []string) {
	path, segments, cadence := plan.inputPath, plan.segments, plan.cadence
	videoStream, audioStreams := request.VideoStream, request.AudioStreams
	var graph strings.Builder
	var inputs []string
	input := 0
	for index, segment := range segments {
		start := formatMicroseconds(segment.InputRange.Start.Ticks)
		end := formatMicroseconds(segment.InputRange.End.Ticks)
		inputs = append(inputs, "-ss", start, "-noaccurate_seek", "-t", end, "-an")
		inputs = append(inputs, plan.videoInputOptions()...)
		inputs = append(inputs, "-protocol_whitelist", "file", "-i", path)
		fmt.Fprintf(&graph, "[%d:%d]settb=%d/%d,trim=start_pts=%d:end_pts=%d,settb=AVTB,setpts=PTS-(%d)+(%d)[vseg%d];",
			input, videoStream, videoBase.Numerator, videoBase.Denominator, cuts[index][0], cuts[index][1], segment.InputRange.Start.Ticks, segment.OutputRange.Start.Ticks, index)
		input++
		if len(audioStreams) == 0 {
			continue
		}
		inputs = append(inputs, plan.writeSegmentAudio(&graph, request, index, input)...)
		graph.WriteByte(';')
		input++
	}
	videoEnd := videoEndTicks(segments)
	target := plan.targetDuration.Ticks
	if target > videoEnd {
		rate := domain.Rational{Numerator: 30, Denominator: 1}
		if tailRate != nil && tailRate.Validate() == nil && float64(tailRate.Numerator)/float64(tailRate.Denominator) <= 120 {
			rate = *tailRate
		}
		if len(segments) == 0 {
			inputs = append(inputs, "-an")
			inputs = append(inputs, plan.videoInputOptions()...)
			inputs = append(inputs, "-protocol_whitelist", "file", "-i", path)
			fmt.Fprintf(&graph, "[%d:%d]null[vseed];", input, videoStream)
			input++
		} else {
			graph.WriteString("[vseg0]split[vfirst][vseed];")
		}
		blackLuma := 16
		if fullRange {
			blackLuma = 0
		}
		fmt.Fprintf(&graph, "[vseed]trim=end_frame=1,lutyuv=y=%d:u=128:v=128,loop=loop=-1:size=1:start=0,settb=AVTB,setpts=%d+N*%d/(%d*TB),trim=end_pts=%d[vblack];",
			blackLuma, videoEnd, rate.Denominator, rate.Numerator, target)
		if len(segments) > 0 {
			graph.WriteString("[vfirst]")
		}
	} else {
		graph.WriteString("[vseg0]")
	}
	for index := 1; index < len(segments); index++ {
		fmt.Fprintf(&graph, "[vseg%d]", index)
	}
	if target > videoEnd {
		graph.WriteString("[vblack]")
	}
	videoInputs := plan.videoInputCount()
	if preserveNominalRate && videoInputs == 1 {
		// A single input is already ordered. Interleave would clear its
		// nominal frame rate, which hardware encoders use for rate control.
		graph.WriteString("null")
	} else {
		fmt.Fprintf(&graph, "interleave=nb_inputs=%d:duration=longest", videoInputs)
	}
	videoOutput := "vout"
	post := plan.videoFilters
	if post != "" {
		videoOutput = "vresize"
	}
	if cadence == nil {
		fmt.Fprintf(&graph, "[%s]", videoOutput)
	} else {
		graph.WriteString("[vselected];")
		cadence.writeFilterGraph(&graph, videoOutput)
	}
	if post != "" {
		fmt.Fprintf(&graph, ";[vresize]%s[vout]", post)
	}
	moreInputs, audioMaps := plan.writeAudioOutputs(&graph, request, input)
	inputs = append(inputs, moreInputs...)
	maps := append([]string{"[vout]"}, audioMaps...)
	return graph.String(), maps, inputs
}

func (plan Plan) videoInputCount() int {
	count := len(plan.segments)
	if plan.targetDuration.Ticks > videoEndTicks(plan.segments) {
		count++
	}
	return count
}

func videoEndTicks(segments []Segment) int64 {
	if len(segments) == 0 {
		return 0
	}
	return segments[len(segments)-1].OutputRange.End.Ticks
}

func ffmpegTimeBase() domain.Rational {
	return domain.Rational{Numerator: 1, Denominator: ffmpegTimeScale}
}
func ffmpegTimestamp(ticks int64) domain.Timestamp {
	return domain.Timestamp{Ticks: ticks, TimeBase: ffmpegTimeBase()}
}
func formatMicroseconds(ticks int64) string {
	return fmt.Sprintf("%d.%06d", ticks/ffmpegTimeScale, ticks%ffmpegTimeScale)
}
