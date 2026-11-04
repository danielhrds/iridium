package reencode

import (
	"errors"
	"fmt"

	"video-editor/internal/domain"
	"video-editor/internal/probe"
)

func verifyAudioFormat(stream probe.Stream, expected StreamMapping) error {
	if stream.Audio == nil || stream.Audio.SampleRate == nil || *stream.Audio.SampleRate != expected.SampleRate || stream.Audio.Channels != expected.Channels || expected.Layout != "" && stream.Audio.EffectiveLayout() != expected.Layout {
		return fmt.Errorf("software output changed audio #%d format: got %+v, expected %d Hz, %d channels, layout %q", expected.OutputIndex, stream.Audio, expected.SampleRate, expected.Channels, expected.Layout)
	}
	return nil
}

func verifyAudioFrame(frame decodedFrame, stream decodedStream, metadata probe.Stream, rate, samples int64) error {
	if stream.rate != rate {
		return errors.New("decoded output changed audio sample rate")
	}
	position, err := domain.RescaleTicks(frame.pts, stream.base, domain.Rational{Numerator: 1, Denominator: rate})
	if err != nil {
		return err
	}
	tolerance, err := domain.RescaleTicks(1, *metadata.TimeBase, domain.Rational{Numerator: 1, Denominator: rate})
	if err != nil {
		return err
	}
	if !nearTicks(position, samples, tolerance+1) {
		return fmt.Errorf("encoded audio #%d has discontinuous presentation timing", frame.stream)
	}
	return nil
}
