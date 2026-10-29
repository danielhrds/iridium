package reencode

import (
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"

	"video-editor/internal/domain"
)

const (
	maxSegments     = 64
	maxAudioTracks  = 32
	ffmpegTimeScale = 1_000_000
)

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
	cadence           *VideoCadence
	maxBytes          int64
}

func BuildPlan(request domain.ExportRequest, bufferedFrames int) (Plan, error) {
	return buildPlan(request, bufferedFrames, Resolution{})
}

func buildPlan(request domain.ExportRequest, bufferedFrames int, resolution Resolution) (Plan, error) {
	if err := resolution.Validate(); err != nil {
		return Plan{}, err
	}
	if bufferedFrames <= 0 || bufferedFrames > math.MaxInt32 {
		return Plan{}, errors.New("FFmpeg frame-buffer budget must be between 1 and 2147483647 frames")
	}
	if request.Settings.Mode != domain.Reencode {
		return Plan{}, errors.New("re-encode planning requires explicit Re-encode mode")
	}
	if err := request.Validate(); err != nil {
		return Plan{}, err
	}
	if len(request.Project.Clips) > maxSegments {
		return Plan{}, fmt.Errorf("re-encode planning supports at most %d kept segments", maxSegments)
	}
	if len(request.AudioStreams) > maxAudioTracks {
		return Plan{}, fmt.Errorf("re-encode planning supports at most %d audio streams", maxAudioTracks)
	}

	assetID := request.Project.Clips[0].AssetID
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
	target := segments[len(segments)-1].OutputRange.End
	cadence, err := planCadence(request.Settings.FrameRate, target.Ticks)
	if err != nil {
		return Plan{}, err
	}
	graph, maps, inputs := buildFilterGraph(request.VideoStream, request.AudioStreams, path, segments, cadence, resolution)
	duration, err := request.Project.Duration()
	if err != nil {
		return Plan{}, err
	}
	plan := Plan{
		inputPath: path, filterGraph: graph, outputMaps: maps, container: request.Settings.Container,
		requestedDuration: duration, targetDuration: target,
		segments: segments, inputArguments: inputs, bufferedFrames: bufferedFrames, cadence: cadence,
	}
	if request.Settings.MaxBytes != nil {
		plan.maxBytes = *request.Settings.MaxBytes
	}
	return plan, nil
}

func (plan Plan) InputPath() string                   { return plan.inputPath }
func (plan Plan) FilterGraph() string                 { return plan.filterGraph }
func (plan Plan) OutputMaps() []string                { return slices.Clone(plan.outputMaps) }
func (plan Plan) Container() domain.Container         { return plan.container }
func (plan Plan) RequestedDuration() domain.Timestamp { return plan.requestedDuration }
func (plan Plan) TargetDuration() domain.Timestamp    { return plan.targetDuration }
func (plan Plan) Segments() []Segment                 { return slices.Clone(plan.segments) }
func (plan Plan) MaxBytes() int64                     { return plan.maxBytes }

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
	arguments := []string{"-copyts", "-start_at_zero", "-filter_buffered_frames", fmt.Sprint(plan.bufferedFrames)}
	for _, argument := range plan.inputArguments {
		if argument == "-i" && threads > 0 {
			arguments = append(arguments, "-threads", fmt.Sprint(threads))
		}
		arguments = append(arguments, argument)
	}
	if threads > 0 {
		arguments = append(arguments, "-filter_complex_threads", fmt.Sprint(threads))
	}
	arguments = append(arguments, "-filter_complex", plan.filterGraph)
	for _, outputMap := range plan.outputMaps {
		arguments = append(arguments, "-map", outputMap)
	}
	return append(arguments, "-fps_mode:v", "passthrough")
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

func (plan Plan) videoOnly(stream int, resolution Resolution) Plan {
	plan.filterGraph, plan.outputMaps, plan.inputArguments = buildFilterGraph(stream, nil, plan.inputPath, plan.segments, plan.cadence, resolution)
	return plan
}

func buildFilterGraph(videoStream int, audioStreams []int, path string, segments []Segment, cadence *VideoCadence, resolution Resolution) (string, []string, []string) {
	var graph strings.Builder
	var inputs []string
	input := 0
	for index, segment := range segments {
		start := formatMicroseconds(segment.InputRange.Start.Ticks)
		end := formatMicroseconds(segment.InputRange.End.Ticks)
		inputs = append(inputs, "-ss", start, "-noaccurate_seek", "-t", end, "-an", "-protocol_whitelist", "file", "-i", path)
		fmt.Fprintf(&graph, "[%d:%d]settb=AVTB,trim=start=%s:end=%s,setpts=PTS-(%d)+(%d)[vseg%d];", input, videoStream, start, end, segment.InputRange.Start.Ticks, segment.OutputRange.Start.Ticks, index)
		input++
		if len(audioStreams) == 0 {
			continue
		}
		inputs = append(inputs, "-t", end, "-vn", "-protocol_whitelist", "file", "-i", path)
		for audio, stream := range audioStreams {
			fmt.Fprintf(&graph, "[%d:%d]atrim=start=%s:end=%s,asettb=AVTB,asetpts=PTS-(%d)+(%d)[aseg%d_%d];", input, stream, start, end, segment.InputRange.Start.Ticks, segment.OutputRange.Start.Ticks, index, audio)
		}
		input++
	}
	for index := range segments {
		fmt.Fprintf(&graph, "[vseg%d]", index)
	}
	fmt.Fprintf(&graph, "interleave=nb_inputs=%d:duration=longest", len(segments))
	videoOutput := "vout"
	if !resolution.Source() {
		videoOutput = "vresize"
	}
	if cadence == nil {
		fmt.Fprintf(&graph, "[%s]", videoOutput)
	} else {
		graph.WriteString("[vselected];")
		cadence.writeFilterGraph(&graph, videoOutput)
	}
	if !resolution.Source() {
		fmt.Fprintf(&graph, ";[vresize]scale=w=%d:h=%d:force_original_aspect_ratio=decrease:force_divisible_by=2:reset_sar=1,pad=w=%d:h=%d:x=(ow-iw)/2:y=(oh-ih)/2,setsar=1[vout]", resolution.Width, resolution.Height, resolution.Width, resolution.Height)
	}
	maps := []string{"[vout]"}
	for audio := range audioStreams {
		graph.WriteByte(';')
		for index := range segments {
			fmt.Fprintf(&graph, "[aseg%d_%d]", index, audio)
		}
		end := formatMicroseconds(segments[len(segments)-1].OutputRange.End.Ticks)
		fmt.Fprintf(&graph, "ainterleave=nb_inputs=%d:duration=longest,aresample=async=1:first_pts=0,apad=whole_dur=%s,atrim=end=%s[aout%d]", len(segments), end, end, audio)
		maps = append(maps, fmt.Sprintf("[aout%d]", audio))
	}
	return graph.String(), maps, inputs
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
