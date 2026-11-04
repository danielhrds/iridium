package playback

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

type AudioInterval struct {
	Start, End time.Duration
	Muted      bool
	GainDB     int
}

type AudioTrackEdit struct {
	Stream int
	Rate   int
	Muted  bool
	GainDB int
	Ranges []AudioInterval
}

type AudioEdit struct {
	MonitorAll    bool
	Monitor       int
	Tracks        []AudioTrackEdit
	MonitorGainDB float64
}

type monitorTrack struct {
	stream, id int
	selected   bool
}

type audioRouting struct {
	graph        string
	muteOutput   bool
	outputGainDB float64
}

func (edit AudioEdit) routing(tracks []monitorTrack, routed, floatOutput bool) (audioRouting, error) {
	route, err := edit.trackRouting(tracks, routed || edit.MonitorGainDB != 0 && !floatOutput, floatOutput)
	if err != nil || edit.MonitorGainDB == 0 {
		return route, err
	}
	if floatOutput && !edit.MonitorAll {
		route.outputGainDB += edit.MonitorGainDB
	} else if route.graph != "" {
		route.graph = strings.TrimSuffix(route.graph, "[ao]") + ",volume=" + strconv.FormatFloat(edit.MonitorGainDB, 'f', 9, 64) + "dB[ao]"
	}
	return route, nil
}

func (edit AudioEdit) trackRouting(tracks []monitorTrack, routed, floatOutput bool) (audioRouting, error) {
	var graph, outputs strings.Builder
	count := 0
	for _, track := range edit.Tracks {
		var id int
		for _, native := range tracks {
			if native.stream == track.Stream && (edit.MonitorAll || edit.Monitor == track.Stream || edit.Monitor == -1 && native.selected) {
				id = native.id
				break
			}
		}
		if id == 0 {
			if edit.MonitorAll || edit.Monitor == track.Stream {
				return audioRouting{}, fmt.Errorf("cannot match audio stream #%d to the preview player", track.Stream)
			}
			continue
		}
		baseGain, outputGain := track.GainDB, 0
		if !edit.MonitorAll && floatOutput {
			baseGain, outputGain = 0, track.GainDB
		}
		if !routed && !edit.MonitorAll && edit.Monitor == -1 && len(track.Ranges) == 0 && baseGain == 0 {
			return audioRouting{muteOutput: track.Muted, outputGainDB: float64(outputGain)}, nil
		}
		if count > 0 {
			graph.WriteByte(';')
		}
		fmt.Fprintf(&graph, "[aid%d]", id)
		if edit.MonitorAll {
			graph.WriteString("aresample=async=1:min_hard_comp=0.001,")
		}
		switch {
		case edit.MonitorAll && track.Muted:
			graph.WriteString("volume=0")
		case len(track.Ranges) != 0:
			samples := 240
			if track.Rate > 0 {
				samples = max(1, track.Rate/200)
			}
			fmt.Fprintf(&graph, "asetnsamples=n=%d:p=0,volume=volume='", samples)
			writeGainExpression(&graph, track.Ranges, baseGain)
			graph.WriteString("':eval=frame")
		case baseGain != 0:
			fmt.Fprintf(&graph, "volume=%ddB", baseGain)
		default:
			graph.WriteString("anull")
		}
		if !edit.MonitorAll {
			graph.WriteString("[ao]")
			return audioRouting{graph: graph.String(), muteOutput: track.Muted, outputGainDB: float64(outputGain)}, nil
		}
		fmt.Fprintf(&graph, "[edit%d]", count)
		fmt.Fprintf(&outputs, "[edit%d]", count)
		count++
	}
	if count > 0 {
		fmt.Fprintf(&graph, ";%samix=inputs=%d:duration=longest:normalize=0,volume=1/%d[ao]", outputs.String(), count, count)
	} else if edit.Monitor == -1 {
		for _, native := range tracks {
			if native.selected {
				return audioRouting{}, fmt.Errorf("cannot match the default audio track to the source")
			}
		}
	}
	return audioRouting{graph: graph.String()}, nil
}

func writeGainExpression(graph *strings.Builder, ranges []AudioInterval, baseGain int) {
	if len(ranges) == 1 {
		span := ranges[0]
		gain := math.Pow(10, float64(baseGain+span.GainDB)/20)
		if span.Muted {
			gain = 0
		}
		fmt.Fprintf(graph, "if(gte(t,%.9f)*lt(t,%.9f),%.12g,%.12g)", span.Start.Seconds(), span.End.Seconds(), gain, math.Pow(10, float64(baseGain)/20))
		return
	}
	middle := len(ranges) / 2
	fmt.Fprintf(graph, "if(lt(t,%.9f),", ranges[middle].Start.Seconds())
	writeGainExpression(graph, ranges[:middle], baseGain)
	graph.WriteByte(',')
	writeGainExpression(graph, ranges[middle:], baseGain)
	graph.WriteByte(')')
}
