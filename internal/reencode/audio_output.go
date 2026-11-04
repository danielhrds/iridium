package reencode

import (
	"fmt"
	"strings"

	"video-editor/internal/domain"
)

func routeAudio(graph *strings.Builder, maps []string, output domain.AudioOutput, samples int64) []string {
	if !output.Mix {
		return maps
	}
	for i, input := range maps[1:] {
		fmt.Fprintf(graph, ";%saformat=sample_fmts=fltp:sample_rates=%d:channel_layouts=%s[mixin%d]", input, output.SampleRate, output.Layout, i)
	}
	graph.WriteByte(';')
	for i := range maps[1:] {
		fmt.Fprintf(graph, "[mixin%d]", i)
	}
	count := len(maps) - 1
	fmt.Fprintf(graph, "amix=inputs=%d:duration=longest:dropout_transition=0:normalize=0", count)
	if output.Average && count > 1 {
		fmt.Fprintf(graph, ",volume=1/%d", count)
	}
	fmt.Fprintf(graph, ",apad=whole_len=%d,atrim=end_sample=%d,asetpts=N/SR/TB[amixed]", samples, samples)
	return []string{maps[0], "[amixed]"}
}

func (p *ExportPlan) prepareAudioOutput(output domain.AudioOutput, rates []int64) error {
	if !output.Mix {
		return nil
	}
	mapping := StreamMapping{SourceIndex: -1, OutputIndex: 1, Kind: "audio", OutputCodec: p.profile.AudioEncoder,
		SampleRate: output.SampleRate, Channels: output.Channels(), Layout: output.Layout, Title: "Mixed audio"}
	if err := validateAudioRate(mapping.SampleRate, p.profile.AudioEncoder, rates); err != nil {
		return err
	}
	p.streams = append(p.streams[:1], mapping)
	return nil
}
