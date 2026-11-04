package probe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"video-editor/internal/domain"
)

func FrameAt(parent context.Context, executable string, metadata Metadata, stream Stream, at time.Duration) (domain.Timestamp, error) {
	if !filepath.IsAbs(executable) || !filepath.IsAbs(metadata.Path) || stream.Video == nil || stream.TimeBase == nil || metadata.Duration == nil || *metadata.Duration <= 0 || at < 0 {
		return domain.Timestamp{}, errors.New("frame inspection requires valid source metadata, video stream and position")
	}
	clock := *stream.TimeBase
	nanoseconds := domain.Rational{Numerator: 1, Denominator: int64(time.Second)}
	origin := time.Duration(0)
	if metadata.StartTime != nil {
		origin = *metadata.StartTime
	}
	absolute, err := (domain.Timestamp{Ticks: int64(at), TimeBase: nanoseconds}).Add(domain.Timestamp{Ticks: int64(origin), TimeBase: nanoseconds})
	if err != nil {
		return domain.Timestamp{}, err
	}
	target, err := domain.RescaleTicks(absolute.Ticks, absolute.TimeBase, clock)
	if err != nil {
		return domain.Timestamp{}, err
	}
	seek := target
	end, err := (domain.Timestamp{Ticks: int64(*metadata.Duration), TimeBase: nanoseconds}).Add(domain.Timestamp{Ticks: int64(origin), TimeBase: nanoseconds})
	if err != nil {
		return domain.Timestamp{}, err
	}
	endTick, err := domain.RescaleTicks(end.Ticks, end.TimeBase, clock)
	if err != nil {
		return domain.Timestamp{}, err
	}
	if seek >= endTick {
		seek = endTick - 1
	}
	ctx, cancel := context.WithTimeout(parent, probeTimeout)
	defer cancel()
	interval := fmt.Sprintf("%.9f%%%.9f", float64(seek)*float64(clock.Numerator)/float64(clock.Denominator), float64(endTick)*float64(clock.Numerator)/float64(clock.Denominator))
	command := exec.CommandContext(ctx, executable, "-v", "error", "-protocol_whitelist", "file", "-threads", "1", "-select_streams", fmt.Sprint(stream.Index), "-read_intervals", interval, "-show_entries", "frame=best_effort_timestamp", "-of", "json", "-i", metadata.Path)
	command.WaitDelay = time.Second
	for _, variable := range os.Environ() {
		name, _, _ := strings.Cut(variable, "=")
		if !strings.EqualFold(name, "FFREPORT") {
			command.Env = append(command.Env, variable)
		}
	}
	configureCommand(command)
	log := boundedOutput{limit: logLimit}
	command.Stderr = &log
	pipe, err := command.StdoutPipe()
	if err != nil {
		return domain.Timestamp{}, err
	}
	if err := command.Start(); err != nil {
		return domain.Timestamp{}, err
	}
	reader := &io.LimitedReader{R: pipe, N: outputLimit}
	pts, found, stopped, readErr := readFrameAt(json.NewDecoder(reader), target)
	if stopped || readErr != nil {
		cancel()
	}
	waitErr := command.Wait()
	if parent.Err() != nil {
		return domain.Timestamp{}, parent.Err()
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return domain.Timestamp{}, ctx.Err()
	}
	if readErr != nil {
		return domain.Timestamp{}, fmt.Errorf("read frame timestamps: %w", readErr)
	}
	if !stopped && waitErr != nil {
		return domain.Timestamp{}, fmt.Errorf("inspect frame timestamps: %w; %s", waitErr, log.buffer.String())
	}
	if !found {
		return domain.Timestamp{}, fmt.Errorf("no decoded video frame at source %s (target PTS %d, seek PTS %d, time base %d/%d)", at, target, seek, clock.Numerator, clock.Denominator)
	}
	return domain.Timestamp{Ticks: pts, TimeBase: clock}, nil
}

func readFrameAt(decoder *json.Decoder, target int64) (pts int64, found, stopped bool, err error) {
	for _, want := range []json.Token{json.Delim('{'), "frames", json.Delim('[')} {
		token, err := decoder.Token()
		if err != nil {
			return 0, false, false, err
		}
		if token != want {
			return 0, false, false, errors.New("invalid frame timestamp document")
		}
	}
	for decoder.More() {
		var frame struct {
			PTS *int64 `json:"best_effort_timestamp"`
		}
		if err := decoder.Decode(&frame); err != nil {
			return 0, false, false, err
		}
		if frame.PTS == nil {
			return 0, false, false, errors.New("decoded frame has no presentation timestamp")
		}
		if *frame.PTS > target {
			if !found {
				return 0, false, true, fmt.Errorf("frame inspection started at PTS %d after requested PTS %d", *frame.PTS, target)
			}
			return pts, found, true, nil
		}
		if found && *frame.PTS < pts {
			return 0, false, false, errors.New("decoded frame timestamps are not monotonic")
		}
		pts, found = *frame.PTS, true
		if pts == target {
			return pts, true, true, nil
		}
	}
	if token, err := decoder.Token(); err != nil || token != json.Delim(']') {
		return 0, false, false, errors.New("incomplete frame timestamp document")
	}
	return pts, found, false, nil
}
