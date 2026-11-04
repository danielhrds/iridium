package playback

import "testing"

func TestTrackGainUsesFilterForIntegerOutput(t *testing.T) {
	edit := AudioEdit{Monitor: -1, Tracks: []AudioTrackEdit{{Stream: 1, GainDB: -60}}}
	tracks := []monitorTrack{{stream: 1, id: 1, selected: true}}
	integerOutput, err := edit.routing(tracks, false, false)
	if err != nil || integerOutput.graph != "[aid1]volume=-60dB[ao]" || integerOutput.outputGainDB != 0 {
		t.Fatalf("integer output routing = %+v, %v", integerOutput, err)
	}
	floatOutput, err := edit.routing(tracks, false, true)
	if err != nil || floatOutput.graph != "" || floatOutput.outputGainDB != -60 {
		t.Fatalf("float output routing = %+v, %v", floatOutput, err)
	}
}
