package reencode

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"video-editor/internal/domain"
)

const (
	maxSegments    = 64
	maxAudioTracks = 32
)

type Plan struct {
	InputPath      string
	FilterGraph    string
	OutputMaps     []string
	Container      domain.Container
	Duration       domain.Timestamp
	inputArguments []string
	bufferedFrames int
}

func BuildPlan(request domain.ExportRequest, bufferedFrames int) (Plan, error) {
	if bufferedFrames <= 0 {
		return Plan{}, errors.New("re-encode planning requires a positive FFmpeg frame-buffer budget")
	}
	if request.Settings.Mode != domain.Reencode {
		return Plan{}, errors.New("re-encode planning requires explicit Re-encode mode")
	}
	if request.Settings.FrameRate != nil {
		return Plan{}, errors.New("frame-rate conversion is not supported by the current re-encode plan")
	}
	if request.Settings.MaxBytes != nil {
		return Plan{}, errors.New("target-size encoding is not supported by the current re-encode plan")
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
	if source.ID == "" {
		return Plan{}, fmt.Errorf("source asset %q is missing", assetID)
	}
	path, err := filepath.Abs(source.Path)
	if err != nil {
		return Plan{}, fmt.Errorf("resolve re-encode source: %w", err)
	}

	graph, maps, inputs, err := buildFilterGraph(request, path)
	if err != nil {
		return Plan{}, err
	}
	duration, err := request.Project.Duration()
	if err != nil {
		return Plan{}, err
	}
	return Plan{
		InputPath:      path,
		FilterGraph:    graph,
		OutputMaps:     maps,
		Container:      request.Settings.Container,
		Duration:       duration,
		inputArguments: inputs,
		bufferedFrames: bufferedFrames,
	}, nil
}

func (plan Plan) FFmpegFilterArguments() []string {
	arguments := []string{"-filter_buffered_frames", fmt.Sprint(plan.bufferedFrames)}
	arguments = append(arguments, plan.inputArguments...)
	arguments = append(arguments, "-filter_complex", plan.FilterGraph)
	for _, outputMap := range plan.OutputMaps {
		arguments = append(arguments, "-map", outputMap)
	}
	return append(arguments, "-fps_mode:v", "passthrough")
}

func buildFilterGraph(request domain.ExportRequest, path string) (string, []string, []string, error) {
	var graph strings.Builder
	segments := request.Project.Clips
	videoLabels := make([]string, 0, len(segments))
	audioLabels := make([][]string, len(segments))
	var inputs []string
	offset := domain.Timestamp{TimeBase: domain.Rational{Numerator: 1, Denominator: 1}}

	for segmentIndex, clip := range segments {
		start, err := filterSeconds(clip.Range.Start)
		if err != nil {
			return "", nil, nil, fmt.Errorf("segment %d start: %w", segmentIndex+1, err)
		}
		offsetSeconds, err := filterSeconds(offset)
		if err != nil {
			return "", nil, nil, err
		}
		duration, err := clip.Range.Duration()
		if err != nil {
			return "", nil, nil, err
		}
		durationSeconds, err := filterSeconds(duration)
		if err != nil {
			return "", nil, nil, err
		}
		inputs = append(inputs, "-ss", start, "-t", durationSeconds, "-i", path)
		offset, err = offset.Add(duration)
		if err != nil {
			return "", nil, nil, err
		}

		videoLabel := fmt.Sprintf("vseg%d", segmentIndex)
		videoLabels = append(videoLabels, videoLabel)
		fmt.Fprintf(&graph, "[%d:%d]trim=start=0:end=%s,setpts=PTS+(%s)/TB[%s];", segmentIndex, request.VideoStream, durationSeconds, offsetSeconds, videoLabel)

		audioLabels[segmentIndex] = make([]string, 0, len(request.AudioStreams))
		for audioIndex, streamIndex := range request.AudioStreams {
			label := fmt.Sprintf("aseg%d_%d", segmentIndex, audioIndex)
			audioLabels[segmentIndex] = append(audioLabels[segmentIndex], label)
			fmt.Fprintf(&graph, "[%d:%d]atrim=start=0:end=%s,asetpts=PTS+(%s)/TB,asettb=AVTB[%s];", segmentIndex, streamIndex, durationSeconds, offsetSeconds, label)
		}
	}

	for segmentIndex := range segments {
		graph.WriteByte('[')
		graph.WriteString(videoLabels[segmentIndex])
		graph.WriteByte(']')
	}
	videoOutput := "vout"
	audioOutputs := make([]string, len(request.AudioStreams))
	fmt.Fprintf(&graph, "interleave=nb_inputs=%d:duration=longest[%s]", len(segments), videoOutput)
	for index := range audioOutputs {
		audioOutputs[index] = fmt.Sprintf("aout%d", index)
		graph.WriteByte(';')
		for segmentIndex := range segments {
			fmt.Fprintf(&graph, "[%s]", audioLabels[segmentIndex][index])
		}
		fmt.Fprintf(&graph, "ainterleave=nb_inputs=%d:duration=longest[%s]", len(segments), audioOutputs[index])
	}

	maps := make([]string, 1, 1+len(audioOutputs))
	maps[0] = "[" + videoOutput + "]"
	for _, label := range audioOutputs {
		maps = append(maps, "["+label+"]")
	}
	return graph.String(), maps, inputs, nil
}

func filterSeconds(timestamp domain.Timestamp) (string, error) {
	ticks, err := domain.RescaleTicks(timestamp.Ticks, timestamp.TimeBase, domain.Rational{Numerator: 1, Denominator: 1000000})
	if err != nil {
		return "", err
	}
	seconds, fraction := ticks/1000000, ticks%1000000
	if ticks < 0 {
		return fmt.Sprintf("-%d.%06d", -seconds, -fraction), nil
	}
	return fmt.Sprintf("%d.%06d", seconds, fraction), nil
}
