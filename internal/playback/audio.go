package playback

import (
	"fmt"
	"strings"
	"time"
)

type AudioInterval struct{ Start, End time.Duration }

type AudioTrackEdit struct {
	Stream int
	Rate   int
	Muted  bool
	Ranges []AudioInterval
}

type AudioEdit struct {
	MonitorAll bool
	Monitor    int
	Tracks     []AudioTrackEdit
}

type monitorTrack struct {
	stream, id int
	selected   bool
}

type audioRouting struct {
	graph      string
	muteOutput bool
}

func (edit AudioEdit) routing(tracks []monitorTrack, routed bool) (audioRouting, error) {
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
		if !routed && !edit.MonitorAll && edit.Monitor == -1 && len(track.Ranges) == 0 {
			return audioRouting{muteOutput: track.Muted}, nil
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
			fmt.Fprintf(&graph, "asetnsamples=n=%d:p=0,volume=volume=0:enable='", samples)
			writeMuteExpression(&graph, track.Ranges)
			graph.WriteByte('\'')
		default:
			graph.WriteString("anull")
		}
		if !edit.MonitorAll {
			graph.WriteString("[ao]")
			return audioRouting{graph: graph.String(), muteOutput: track.Muted}, nil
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

func writeMuteExpression(graph *strings.Builder, ranges []AudioInterval) {
	if len(ranges) == 1 {
		fmt.Fprintf(graph, "gte(t,%.9f)*lt(t,%.9f)", ranges[0].Start.Seconds(), ranges[0].End.Seconds())
		return
	}
	middle := len(ranges) / 2
	fmt.Fprintf(graph, "if(lt(t,%.9f),", ranges[middle].Start.Seconds())
	writeMuteExpression(graph, ranges[:middle])
	graph.WriteByte(',')
	writeMuteExpression(graph, ranges[middle:])
	graph.WriteByte(')')
}
