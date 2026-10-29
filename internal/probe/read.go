package probe

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	probeTimeout = 30 * time.Second
	outputLimit  = 4 << 20
	logLimit     = 64 << 10
)

const entries = "format=format_name,duration,start_time,size,bit_rate:" +
	"stream=index,codec_type,codec_name,extradata_hash,time_base,start_pts,duration_ts,start_time,duration,bit_rate,width,height,pix_fmt,color_transfer,color_primaries,color_space,color_range,nal_length_size,sample_aspect_ratio,r_frame_rate,avg_frame_rate,sample_rate,channels,channel_layout,initial_padding:" +
	"stream_disposition=default,attached_pic:stream_tags=title,language,rotate:" +
	"stream_side_data=side_data_type,rotation,displaymatrix"

func Read(parent context.Context, executable, path string) (Metadata, error) {
	if !filepath.IsAbs(executable) {
		return Metadata{}, errors.New("ffprobe executable must be an absolute path resolved by media tool discovery")
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return Metadata{}, fmt.Errorf("resolve media path: %w", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return Metadata{}, fmt.Errorf("inspect media file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return Metadata{}, errors.New("media input must be a regular local file")
	}
	ctx, cancel := context.WithTimeout(parent, probeTimeout)
	defer cancel()
	output := boundedOutput{limit: outputLimit, cancel: cancel}
	log := boundedOutput{limit: logLimit}
	command := exec.CommandContext(ctx, executable, "-v", "error", "-protocol_whitelist", "file", "-of", "json", "-show_data_hash", "sha256", "-show_entries", entries, "-i", path)
	command.Stdout, command.Stderr = &output, &log
	command.WaitDelay = time.Second
	// FFREPORT can redirect diagnostics to an unrelated file.
	for _, variable := range os.Environ() {
		name, _, _ := strings.Cut(variable, "=")
		if !strings.EqualFold(name, "FFREPORT") {
			command.Env = append(command.Env, variable)
		}
	}
	configureCommand(command)
	err = command.Run()
	if output.exceeded {
		return Metadata{}, fmt.Errorf("ffprobe metadata exceeded the %d-byte output limit", outputLimit)
	}
	if ctx.Err() != nil {
		return Metadata{}, fmt.Errorf("probe %q: %w", path, ctx.Err())
	}
	if err != nil {
		diagnostic := strings.TrimSpace(log.buffer.String())
		if log.exceeded {
			diagnostic += " (truncated)"
		}
		return Metadata{}, fmt.Errorf("ffprobe failed for %q: %w; %s", path, err, diagnostic)
	}
	metadata, err := parse(output.buffer.Bytes())
	if err != nil {
		return Metadata{}, fmt.Errorf("invalid ffprobe metadata for %q: %w", path, err)
	}
	metadata.Path = path
	return metadata, nil
}

type boundedOutput struct {
	buffer   bytes.Buffer
	limit    int
	cancel   context.CancelFunc
	exceeded bool
}

func (output *boundedOutput) Write(data []byte) (int, error) {
	remaining := output.limit - output.buffer.Len()
	if len(data) > remaining {
		output.buffer.Write(data[:remaining])
		output.exceeded = true
		if output.cancel != nil {
			output.cancel()
		}
	} else {
		output.buffer.Write(data)
	}
	return len(data), nil
}
