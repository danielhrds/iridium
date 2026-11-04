package ffmpeg

import (
	"encoding/binary"
	"testing"

	"video-editor/internal/waveform"
)

func TestWaveformReducerPreservesChannelPeaksAcrossChunks(t *testing.T) {
	const frames = waveform.Bins + 1
	reducer := newWaveformReducer(frames, 2, 2)
	data := make([]byte, 2*frames*4)
	for _, impulse := range []struct {
		frame, channel int
		value          int16
	}{{1, 0, 30000}, {1, 1, -26000}, {2, 0, 12000}, {frames, 1, -9000}} {
		offset := (impulse.frame*2 + impulse.channel) * 2
		binary.LittleEndian.PutUint16(data[offset:], uint16(impulse.value))
	}
	for len(data) > 0 {
		n := min(13, len(data))
		if written, err := reducer.Write(data[:n]); err != nil || written != n {
			t.Fatalf("write %d bytes: %d, %v", n, written, err)
		}
		data = data[n:]
	}
	for _, tile := range reducer.tiles {
		tile.Build()
	}
	for _, test := range []struct {
		tile, from, to int
		want           waveform.Peak
	}{
		{0, 0, 1, waveform.Peak{Low: -26000, High: 30000}},
		{0, 1, 2, waveform.Peak{High: 12000}},
		{0, 0, waveform.Bins, waveform.Peak{Low: -26000, High: 30000}},
		{1, 0, 1, waveform.Peak{Low: -9000}},
	} {
		if got := reducer.tiles[test.tile].Range(test.from, test.to); got != test.want {
			t.Fatalf("tile %d bins [%d,%d): got %+v, want %+v", test.tile, test.from, test.to, got, test.want)
		}
	}
}
