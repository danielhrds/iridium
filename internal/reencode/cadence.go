package reencode

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"video-editor/internal/domain"
)

type VideoCadence struct {
	FrameRate domain.Rational
	Frames    int64
}

func FrameRates() []domain.Rational {
	return []domain.Rational{{Numerator: 24, Denominator: 1}, {Numerator: 30, Denominator: 1}, {Numerator: 60, Denominator: 1}, {Numerator: 120, Denominator: 1}}
}

func (c VideoCadence) frameTimeBase() domain.Rational {
	return domain.Rational{Numerator: c.FrameRate.Denominator, Denominator: c.FrameRate.Numerator}
}

func (c VideoCadence) Duration() domain.Timestamp {
	return domain.Timestamp{Ticks: c.Frames, TimeBase: c.frameTimeBase()}
}

func (c VideoCadence) writeFilterGraph(graph *strings.Builder, output string) {
	fps := c.FrameRate.Numerator
	last := c.Frames - 1
	graph.WriteString("[vselected]split[vbody][vterminal];")
	fmt.Fprintf(graph, "[vbody]fps=fps=%d:start_time=0:round=near:eof_action=pass,tpad=stop_mode=clone:stop=-1,trim=end_frame=%d[vbodyout];", fps, last)
	fmt.Fprintf(graph, "[vterminal]fps=fps=%d:start_time=0:round=down:eof_action=pass,tpad=stop_mode=clone:stop=-1,trim=start_frame=%d:end_frame=%d,setpts=PTS-%d[vterminalout];", fps, last, c.Frames, last)
	fmt.Fprintf(graph, "[vbodyout][vterminalout]concat=n=2:v=1:a=0,settb=expr=1/%d[%s]", fps, output)
}

func planCadence(rate *domain.Rational, duration int64) (*VideoCadence, error) {
	if rate == nil {
		return nil, nil
	}
	if err := rate.Validate(); err != nil {
		return nil, err
	}
	if rate.Numerator%rate.Denominator != 0 {
		return nil, errors.New("output frame rate must be Source, 24, 30, 60 or 120 FPS")
	}
	canonical := domain.Rational{Numerator: rate.Numerator / rate.Denominator, Denominator: 1}
	if !slices.Contains(FrameRates(), canonical) {
		return nil, errors.New("output frame rate must be Source, 24, 30, 60 or 120 FPS")
	}
	frames := duration / ffmpegTimeScale * canonical.Numerator
	frames += (duration%ffmpegTimeScale*canonical.Numerator + ffmpegTimeScale - 1) / ffmpegTimeScale
	return &VideoCadence{FrameRate: canonical, Frames: frames}, nil
}
