package ffmpeg

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

const progressLineLimit = 4096

// Optional fields are nil when omitted or reported as N/A. Snapshots are read-only.
type Progress struct {
	Frame      *int64
	OutputTime *time.Duration
	Bytes      *int64
	Speed      *float64
	Done       bool
}

type progressWriter struct {
	pending []byte
	current Progress
	last    Progress
	err     error
	publish func(Progress)
	cancel  context.CancelFunc
}

func (writer *progressWriter) Write(data []byte) (int, error) {
	length := len(data)
	for len(data) != 0 && writer.err == nil {
		end := bytes.IndexByte(data, '\n')
		if end < 0 {
			end = len(data)
		}
		if len(writer.pending)+end > progressLineLimit {
			writer.fail(fmt.Errorf("progress line exceeds %d bytes", progressLineLimit))
			break
		}
		writer.pending = append(writer.pending, data[:end]...)
		if end == len(data) {
			break
		}
		if err := writer.line(strings.TrimSuffix(string(writer.pending), "\r")); err != nil {
			writer.fail(err)
		}
		writer.pending = writer.pending[:0]
		data = data[end+1:]
	}
	return length, nil
}

func (writer *progressWriter) fail(err error) {
	writer.err = fmt.Errorf("%w: %w", ErrProgress, err)
	writer.cancel()
}

func (writer *progressWriter) line(line string) error {
	if line == "" {
		return nil
	}
	if writer.last.Done {
		return fmt.Errorf("data after progress=end")
	}
	key, value, ok := strings.Cut(line, "=")
	if !ok || key == "" {
		return fmt.Errorf("expected key=value progress line")
	}
	for _, character := range key {
		if character != '_' && (character < 'a' || character > 'z') && (character < 'A' || character > 'Z') && (character < '0' || character > '9') {
			return fmt.Errorf("invalid progress key %q", key)
		}
	}
	value = strings.TrimSpace(value)
	switch key {
	case "frame", "total_size", "out_time_us":
		var parsed *int64
		if value != "N/A" {
			number, err := strconv.ParseInt(value, 10, 64)
			if err != nil {
				return fmt.Errorf("invalid %s value: %w", key, err)
			}
			if key != "out_time_us" && number < 0 {
				return fmt.Errorf("negative %s", key)
			}
			parsed = &number
		}
		switch key {
		case "frame":
			writer.current.Frame = parsed
		case "total_size":
			writer.current.Bytes = parsed
		case "out_time_us":
			writer.current.OutputTime = nil
			if parsed != nil {
				if *parsed > math.MaxInt64/int64(time.Microsecond) || *parsed < math.MinInt64/int64(time.Microsecond) {
					return fmt.Errorf("out_time_us overflows duration")
				}
				duration := time.Duration(*parsed) * time.Microsecond
				writer.current.OutputTime = &duration
			}
		}
	case "speed":
		writer.current.Speed = nil
		if value != "N/A" {
			number, err := strconv.ParseFloat(strings.TrimSuffix(value, "x"), 64)
			if err != nil || math.IsInf(number, 0) || math.IsNaN(number) || number < 0 {
				return fmt.Errorf("invalid speed value %q", value)
			}
			writer.current.Speed = &number
		}
	case "progress":
		if value != "continue" && value != "end" {
			return fmt.Errorf("unknown progress state %q", value)
		}
		writer.current.Done = value == "end"
		writer.last = writer.current
		writer.publish(writer.last)
		writer.current = Progress{}
	}
	return nil
}
