package reencode

import (
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"time"

	"video-editor/internal/cut"
	"video-editor/internal/domain"
	"video-editor/internal/probe"
)

func (p *ExportPlan) verifyHybrid(ctx context.Context, referencePath, outputPath string, metadata probe.Metadata, video cut.TrimResult) (result Result, err error) {
	if len(metadata.Streams) != len(p.streams) || len(video.Streams) != 1 {
		return result, errors.New("hybrid output lost or added streams")
	}
	for i, stream := range metadata.Streams {
		expected := p.streams[i]
		if stream.Index != i || stream.Type != expected.Kind || stream.Codec != expected.OutputCodec || stream.TimeBase == nil {
			return result, errors.New("hybrid output changed the selected streams or codec")
		}
		if i > 0 {
			if err := verifyAudioFormat(stream, expected); err != nil {
				return result, err
			}
		} else {
			v := stream.Video
			if v == nil || v.Width != p.video.Width || v.Height != p.video.Height || v.PixelFormat != p.video.PixelFormat || !reflect.DeepEqual(v.RotationCCW, p.video.RotationCCW) {
				return result, errors.New("hybrid output changed video geometry or format")
			}
			aspect, e := (domain.Timestamp{Ticks: 1, TimeBase: sampleAspectRatio(p.video)}).Compare(domain.Timestamp{Ticks: 1, TimeBase: sampleAspectRatio(*v)})
			if e != nil || aspect != 0 {
				return result, errors.New("hybrid output changed pixel aspect ratio")
			}
			for _, property := range [][2]string{{p.video.ColorTransfer, v.ColorTransfer}, {p.video.ColorPrimaries, v.ColorPrimaries}, {p.video.ColorSpace, v.ColorSpace}, {p.video.ColorRange, v.ColorRange}} {
				if property[0] != "" && property[0] != "unknown" && property[0] != property[1] {
					return result, errors.New("hybrid output changed source color metadata")
				}
			}
		}
	}
	expected := make([]decodedBounds, len(p.streams))
	if referencePath != "" {
		r, e := openTimeline(referencePath, len(p.streams)-1)
		if e != nil {
			return result, e
		}
		defer func() { err = errors.Join(err, r.file.Close()) }()
		for {
			frame, e := r.next(ctx)
			if e == io.EOF {
				break
			}
			if e != nil {
				return result, e
			}
			if e = observeDecoded(&expected[frame.stream+1], frame, r.streams[frame.stream]); e != nil {
				return result, e
			}
		}
	}
	output, err := openTimeline(outputPath, len(p.streams))
	if err != nil {
		return result, err
	}
	defer func() { err = errors.Join(err, output.file.Close()) }()
	actual := make([]decodedBounds, len(p.streams))
	for {
		frame, e := output.next(ctx)
		if e == io.EOF {
			break
		}
		if e != nil {
			return result, e
		}
		stream := output.streams[frame.stream]
		if stream.kind != p.streams[frame.stream].Kind {
			return result, errors.New("hybrid decoded stream order changed")
		}
		if frame.stream > 0 {
			if e = verifyAudioFrame(frame, stream, metadata.Streams[frame.stream], p.streams[frame.stream].SampleRate, actual[frame.stream].samples); e != nil {
				return result, e
			}
		}
		if e = observeDecoded(&actual[frame.stream], frame, stream); e != nil {
			return result, e
		}
	}
	precision := time.Microsecond
	for _, stream := range metadata.Streams {
		ticks, e := domain.RescaleTicks(1, *stream.TimeBase, domain.Rational{Numerator: 1, Denominator: int64(time.Second)})
		if e != nil {
			return result, e
		}
		precision = max(precision, time.Duration(ticks)+time.Microsecond)
	}
	if !actual[0].seen || !nearTicks(int64(actual[0].first), int64(video.Streams[0].Start), int64(precision)) {
		return result, errors.New("hybrid video presentation start changed")
	}
	actual[0].end, err = videoPresentationEnd(actual[0], metadata.Streams[0], video.Streams[0].End, precision)
	if err != nil {
		return result, err
	}
	if !nearTicks(int64(actual[0].end), int64(video.Streams[0].End), int64(precision)) {
		return result, errors.New("hybrid video presentation end changed")
	}
	expected[0] = actual[0]
	first, last, end := actual[0].first, actual[0].lastPTS, actual[0].end
	for i := 1; i < len(actual); i++ {
		if !actual[i].seen || !expected[i].seen || actual[i].samples != expected[i].samples {
			return result, fmt.Errorf("hybrid audio #%d changed sample count", i)
		}
		if !nearTicks(int64(actual[i].first), int64(expected[i].first), int64(precision)) || !nearTicks(int64(actual[i].end), int64(expected[i].end), int64(precision)) {
			return result, fmt.Errorf("hybrid audio #%d changed presentation bounds", i)
		}
		result.AudioSamples = append(result.AudioSamples, actual[i].samples)
		first, last, end = min(first, actual[i].first), max(last, actual[i].lastPTS), max(end, actual[i].end)
	}
	if err = p.verifyContainer(ctx, metadata, first, last, expected, precision, 0); err != nil {
		return result, err
	}
	result.Duration, result.VideoStart, result.VideoEnd = end, actual[0].first, actual[0].end
	result.ContainerDuration = *metadata.Duration
	return result, nil
}

func sampleAspectRatio(video probe.Video) domain.Rational {
	if video.SampleAspectRatio != nil {
		return *video.SampleAspectRatio
	}
	return domain.Rational{Numerator: 1, Denominator: 1}
}
