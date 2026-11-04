package reencode

import (
	"fmt"
	"slices"
	"strings"

	"video-editor/internal/domain"
)

func (plan *Plan) writeSegmentAudio(graph *strings.Builder, request domain.ExportRequest, index, input int) []string {
	segment := plan.segments[index]
	start, end := formatMicroseconds(segment.InputRange.Start.Ticks), formatMicroseconds(segment.InputRange.End.Ticks)
	for audio, stream := range request.AudioStreams {
		if audio > 0 {
			graph.WriteByte(';')
		}
		fmt.Fprintf(graph, "[%d:%d]atrim=start=%s:end=%s", input, stream, start, end)
		clip := request.Project.Clips[index]
		if slices.Contains(clip.MutedAudio, stream) {
			graph.WriteString(",volume=0")
		} else if gain := slices.IndexFunc(clip.AudioGains, func(g domain.AudioGain) bool { return g.Stream == stream }); gain >= 0 {
			fmt.Fprintf(graph, ",volume=%ddB", clip.AudioGains[gain].Decibels)
		}
		fmt.Fprintf(graph, ",asettb=AVTB,asetpts=PTS-(%d)+(%d)[aseg%d_%d]", segment.InputRange.Start.Ticks, segment.OutputRange.Start.Ticks, index, audio)
	}
	return []string{"-t", end, "-vn", "-protocol_whitelist", "file", "-i", plan.inputPath}
}

func (plan *Plan) writeAudioOutputs(graph *strings.Builder, request domain.ExportRequest, input int) ([]string, []string) {
	end := formatMicroseconds(plan.targetDuration.Ticks)
	var maps []string
	for audio := range request.AudioStreams {
		graph.WriteByte(';')
		for index := range plan.segments {
			fmt.Fprintf(graph, "[aseg%d_%d]", index, audio)
		}
		fmt.Fprintf(graph, "ainterleave=nb_inputs=%d:duration=longest,aresample=async=1:first_pts=0,apad=whole_dur=%s,atrim=end=%s[aout%d]", len(plan.segments), end, end, audio)
		maps = append(maps, fmt.Sprintf("[aout%d]", audio))
	}
	inputs, external := plan.writeExternalAudio(graph, request.ExternalAudio, input, end)
	maps = append(maps, external...)
	return inputs, routeAudio(graph, maps, request.Settings.Audio, plan.mixedSamples)
}

func (plan *Plan) configureAudioFilters(request domain.ExportRequest) {
	var graph strings.Builder
	var inputs []string
	input := 0
	if len(request.AudioStreams) != 0 {
		for index := range plan.segments {
			if index > 0 {
				graph.WriteByte(';')
			}
			inputs = append(inputs, plan.writeSegmentAudio(&graph, request, index, input)...)
			input++
		}
	}
	more, maps := plan.writeAudioOutputs(&graph, request, input)
	plan.inputArguments = append(inputs, more...)
	plan.outputMaps = maps
	plan.filterGraph = strings.Trim(graph.String(), ";")
}
