package reencode

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/probe"
)

func describeAudio(mapping *StreamMapping, audio *probe.Audio, encoder string, rates []int64) error {
	if audio == nil || audio.SampleRate == nil || audio.Channels <= 0 {
		return fmt.Errorf("source audio #%d has incomplete format information", mapping.SourceIndex)
	}
	if encoder == "aac" && !slices.Contains(rates, *audio.SampleRate) {
		return fmt.Errorf("AAC cannot preserve source #%d sample rate %d; resampling requires an explicit setting", mapping.SourceIndex, *audio.SampleRate)
	}
	if audio.Channels > 2 && audio.ChannelLayout == "" {
		return fmt.Errorf("source audio #%d needs an identified channel layout", mapping.SourceIndex)
	}
	mapping.OutputCodec = encoder
	mapping.SampleRate, mapping.Channels, mapping.Layout = *audio.SampleRate, audio.Channels, audio.ChannelLayout
	return nil
}

func (p *ExportPlan) prepareExternalAudio(ctx context.Context, request *domain.ExportRequest, rates []int64) error {
	if len(request.ExternalAudio) == 0 {
		return nil
	}
	request.ExternalAudio = slices.Clone(request.ExternalAudio)
	p.external = make(map[string]os.FileInfo, len(request.ExternalAudio))
	metadataByPath := make(map[string]probe.Metadata, len(request.ExternalAudio))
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
		stream := metadata.Streams[index]
		mapping := StreamMapping{SourceIndex: stream.Index, OutputIndex: len(p.streams), Kind: stream.Type,
			SourceCodec: stream.Codec, Title: filepath.Base(path), Language: stream.Language}
		if err := describeAudio(&mapping, stream.Audio, p.profile.AudioEncoder, rates); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		p.streams = append(p.streams, mapping)
	}
	return nil
}
