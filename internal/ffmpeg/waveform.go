package ffmpeg

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os/exec"
	"strconv"
	"time"

	"video-editor/internal/waveform"
)

func ReadWaveform(ctx context.Context, executable, path string, stream, rate, channels int, start, length, tileSpan time.Duration, tiles int) ([]*waveform.Tile, error) {
	if stream < 0 || rate < 1 || rate > 768000 || channels < 1 || channels > 64 ||
		start < 0 || length <= 0 || tileSpan < waveform.BaseSpan || tileSpan%time.Second != 0 || tiles < 1 || tiles > 4 {
		return nil, errors.New("invalid waveform decode bounds or audio format")
	}
	command := exec.CommandContext(ctx, executable, "-hide_banner", "-nostdin", "-v", "error",
		"-protocol_whitelist", "file", "-threads", "1", "-ss", fmt.Sprintf("%.9f", start.Seconds()), "-i", path,
		"-map", "0:"+strconv.Itoa(stream), "-t", fmt.Sprintf("%.9f", length.Seconds()),
		"-filter_threads", "1", "-af", "aresample=async=1:first_pts=0:min_hard_comp=0.001",
		"-ar", strconv.Itoa(rate), "-ac", strconv.Itoa(channels), "-c:a", "pcm_s16le", "-f", "s16le", "pipe:1")
	configureCommand(command)
	command.Env = mediaEnvironment()
	command.WaitDelay = time.Second
	reducer := newWaveformReducer(int64(rate)*int64(tileSpan/time.Second), channels, tiles)
	log := newLogTail()
	command.Stdout, command.Stderr = reducer, log
	if err := command.Run(); err != nil {
		return nil, fmt.Errorf("decode waveform: %w: %s", err, log.text())
	}
	if reducer.partial || reducer.channel != 0 {
		return nil, io.ErrUnexpectedEOF
	}
	reducer.finish()
	return reducer.tiles, nil
}

type waveformReducer struct {
	tiles          []*waveform.Tile
	framesPerTile  int64
	frame, nextBin int64
	channels       int
	channel        int
	tile, bin      int
	binSumSq       uint64
	binSamples     uint64
	lowByte        byte
	partial        bool
}

func newWaveformReducer(framesPerTile int64, channels, count int) *waveformReducer {
	tiles := make([]*waveform.Tile, count)
	for index := range tiles {
		tiles[index] = new(waveform.Tile)
	}
	reducer := &waveformReducer{
		tiles: tiles, framesPerTile: framesPerTile,
		channels: channels,
	}
	reducer.nextBin = reducer.binEnd()
	return reducer
}

func (r *waveformReducer) binEnd() int64 {
	return (int64(r.bin+1)*r.framesPerTile + waveform.Bins - 1) / waveform.Bins
}

func (r *waveformReducer) flushBin() {
	if r.tile < len(r.tiles) && r.binSamples > 0 {
		rms := math.Sqrt(float64(r.binSumSq) / float64(r.binSamples))
		if rms > 32768 {
			rms = 32768
		}
		r.tiles[r.tile].SetRMS(r.bin, uint16(math.Round(rms)))
	}
	r.binSumSq, r.binSamples = 0, 0
}

func (r *waveformReducer) finish() {
	r.flushBin()
	for index := range r.tiles {
		r.tiles[index].Build()
	}
}

func (r *waveformReducer) Write(data []byte) (int, error) {
	length := len(data)
	if r.partial && len(data) > 0 {
		r.add(int16(uint16(r.lowByte) | uint16(data[0])<<8))
		data, r.partial = data[1:], false
	}
	for len(data) >= 2 && r.tile < len(r.tiles) {
		r.add(int16(binary.LittleEndian.Uint16(data)))
		data = data[2:]
	}
	if len(data) == 1 && r.tile < len(r.tiles) {
		r.lowByte, r.partial = data[0], true
	}
	return length, nil
}

func (r *waveformReducer) add(sample int16) {
	if r.tile == len(r.tiles) {
		return
	}
	if r.frame >= r.nextBin && r.bin < waveform.Bins-1 {
		r.flushBin()
		for r.frame >= r.nextBin && r.bin < waveform.Bins-1 {
			r.bin++
			r.nextBin = r.binEnd()
		}
	}
	r.tiles[r.tile].Add(r.bin, sample)
	v := int64(sample)
	r.binSumSq += uint64(v * v)
	r.binSamples++
	r.channel++
	if r.channel != r.channels {
		return
	}
	r.channel = 0
	r.frame++
	if r.frame == r.framesPerTile {
		r.flushBin()
		r.tile++
		r.frame, r.bin = 0, 0
		r.nextBin = r.binEnd()
	}
}
