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
	reducer.finish()
	for _, test := range []struct {
		tile, from, to int
		wantLow        int16
		wantHigh       int16
		wantMinRMS     uint16
	}{
		{0, 0, 1, -26000, 30000, 19000}, // sqrt((0+0+30000^2+26000^2)/4) = 19849
		{0, 1, 2, 0, 12000, 8000},       // sqrt((12000^2+0)/2) = 8485
		{0, 0, waveform.Bins, -26000, 30000, 500},
		{1, 0, 1, -9000, 0, 4000}, // sqrt((0+0+0+9000^2)/4) = 4500
	} {
		got := reducer.tiles[test.tile].Range(test.from, test.to)
		if got.Low != test.wantLow || got.High != test.wantHigh || got.RMS < test.wantMinRMS {
			t.Fatalf("tile %d bins [%d,%d): got %+v, want Low=%d High=%d RMS>=%d", test.tile, test.from, test.to, got, test.wantLow, test.wantHigh, test.wantMinRMS)
		}
	}
}
