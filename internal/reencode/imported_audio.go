package reencode

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/probe"
)

type audioSamplePlacement struct{ start, end, rate int64 }

func describeAudio(mapping *StreamMapping, audio *probe.Audio, encoder string, rates []int64, output domain.AudioOutput) error {
	if audio == nil || audio.SampleRate == nil || audio.Channels <= 0 {
		return fmt.Errorf("source audio #%d has incomplete format information", mapping.SourceIndex)
	}
	if !output.Mix {
		if err := validateAudioRate(*audio.SampleRate, encoder, rates); err != nil {
			return fmt.Errorf("source audio #%d: %w; select a mixed output to resample explicitly", mapping.SourceIndex, err)
		}
	}
	if audio.Channels > 2 && audio.ChannelLayout == "" {
		return fmt.Errorf("source audio #%d needs an identified channel layout", mapping.SourceIndex)
	}
	mapping.OutputCodec = encoder
	mapping.SampleRate, mapping.Channels, mapping.Layout = *audio.SampleRate, audio.Channels, audio.EffectiveLayout()
	return nil
}

func validateAudioRate(rate int64, encoder string, rates []int64) error {
	if encoder == "aac" && !slices.Contains(rates, rate) {
		return fmt.Errorf("AAC does not support sample rate %d Hz", rate)
	}
	return nil
}

func (p *ExportPlan) prepareExternalAudio(ctx context.Context, request *domain.ExportRequest, rates []int64, source probe.Metadata) error {
	if len(request.ExternalAudio) == 0 {
		return nil
	}
	request.ExternalAudio = slices.Clone(request.ExternalAudio)
	p.external = make(map[string]os.FileInfo, len(request.ExternalAudio))
	metadataByPath := make(map[string]probe.Metadata, len(request.ExternalAudio))
	metadataByPath[p.plan.InputPath()] = source
	for i, input := range request.ExternalAudio {
		path, err := filepath.Abs(input.Path)
		if err != nil {
			return err
		}
		request.ExternalAudio[i].Path = path
		metadata, cached := metadataByPath[path]
		if !cached {
			identity, err := os.Stat(path)
			if err != nil {
				return err
			}
			metadata, err = probe.Read(ctx, p.tools.FFprobe, path)
			if err != nil {
				return err
			}
			p.external[path], metadataByPath[path] = identity, metadata
		}
		if metadata.Duration == nil || input.End-*metadata.Duration > time.Microsecond {
			return fmt.Errorf("imported audio range exceeds the current file duration: %s", path)
		}
		index := slices.IndexFunc(metadata.Streams, func(stream probe.Stream) bool { return stream.Index == input.Stream && stream.Audio != nil })
		if index < 0 {
			return fmt.Errorf("imported audio stream #%d is missing: %s", input.Stream, path)
		}
	}
	for _, group := range domain.GroupAudioSlices(request.ExternalAudio) {
		input := group[0]
		metadata := metadataByPath[input.Path]
		index := slices.IndexFunc(metadata.Streams, func(s probe.Stream) bool { return s.Index == input.Stream })
		stream := metadata.Streams[index]
		mapping := StreamMapping{SourceIndex: stream.Index, OutputIndex: len(p.streams), Kind: stream.Type, SourceCodec: stream.Codec, Title: filepath.Base(input.Path), Language: stream.Language}
		if err := describeAudio(&mapping, stream.Audio, p.profile.AudioEncoder, rates, request.Settings.Audio); err != nil {
			return fmt.Errorf("%s: %w", input.Path, err)
		}
		p.streams = append(p.streams, mapping)
		placementRate := mapping.SampleRate
		if request.Settings.Audio.Mix {
			placementRate = request.Settings.Audio.SampleRate
		}
		var samples []audioSamplePlacement
		for _, clip := range group {
			start, err := domain.RescaleTicks(int64(clip.Position), domain.Rational{Numerator: 1, Denominator: int64(time.Second)}, domain.Rational{Numerator: 1, Denominator: placementRate})
			if err != nil {
				return err
			}
			end, err := domain.RescaleTicks(int64(clip.TimelineEnd()), domain.Rational{Numerator: 1, Denominator: int64(time.Second)}, domain.Rational{Numerator: 1, Denominator: placementRate})
			if err != nil {
				return err
			}
			if end <= start {
				return fmt.Errorf("imported audio fragment contains no sample at %d Hz", placementRate)
			}
			samples = append(samples, audioSamplePlacement{start: start, end: end, rate: placementRate})
		}
		p.plan.externalSamples = append(p.plan.externalSamples, samples)
	}
	return nil
}

func (plan *Plan) writeExternalAudio(graph *strings.Builder, clips []domain.AudioSlice, input int, target string) ([]string, []string) {
	var inputs, maps []string
	for track, group := range domain.GroupAudioSlices(clips) {
		var previousEnd time.Duration
		var previousSample int64
		for index, audio := range group {
			start := audio.Start.Microseconds()
			inputs = append(inputs, "-ss", formatMicroseconds(start), "-t", formatMicroseconds((audio.End - audio.Start).Microseconds()), "-vn", "-protocol_whitelist", "file", "-i", audio.Path)
			fmt.Fprintf(graph, ";[%d:%d]atrim=start=%s:end=%s,asettb=AVTB,asetpts=PTS-(%d),aresample=", input, audio.Stream, formatMicroseconds(start), formatMicroseconds(audio.End.Microseconds()), start)
			if track < len(plan.externalSamples) {
				fmt.Fprintf(graph, "%d:", plan.externalSamples[track][index].rate)
			}
			graph.WriteString("async=1:first_pts=0")
			if audio.Muted {
				graph.WriteString(",volume=0")
			} else if audio.GainDB != 0 {
				fmt.Fprintf(graph, ",volume=%ddB", audio.GainDB)
			}
			if track < len(plan.externalSamples) {
				sample := plan.externalSamples[track][index]
				length := sample.end - sample.start
				fmt.Fprintf(graph, ",apad=whole_len=%d,atrim=end_sample=%d", length, length)
				if gap := sample.start - previousSample; gap > 0 {
					fmt.Fprintf(graph, ",adelay=%dS:all=1", gap)
				}
				previousSample = sample.end
			} else {
				length := (audio.End - audio.Start).Seconds()
				fmt.Fprintf(graph, ",apad=whole_dur=%.9f,atrim=end=%.9f", length, length)
				if gap := audio.Position - previousEnd; gap > 0 {
					fmt.Fprintf(graph, ",adelay=%.9fs:all=1", gap.Seconds())
				}
			}
			fmt.Fprintf(graph, "[import%d_%d]", track, index)
			input++
			previousEnd = audio.TimelineEnd()
		}
		graph.WriteByte(';')
		for index := range group {
			fmt.Fprintf(graph, "[import%d_%d]", track, index)
		}
		fmt.Fprintf(graph, "concat=n=%d:v=0:a=1,asetpts=N/SR/TB,apad=whole_dur=%s,atrim=end=%s[external%d]", len(group), target, target, track)
		maps = append(maps, fmt.Sprintf("[external%d]", track))
	}
	return inputs, maps
}
