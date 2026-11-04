package editing

import (
	"reflect"
	"testing"
	"time"
)

func TestAudioMutesFollowFragmentsAndHistory(t *testing.T) {
	const second = time.Second
	var segments Segments
	if err := segments.Add(3*second, 6*second, 8*second); err != nil {
		t.Fatal(err)
	}
	if err := segments.Add(0, 2*second, 8*second); err != nil {
		t.Fatal(err)
	}
	revision := segments.Revision()
	if !segments.ToggleAudioMute(0, 2) || !segments.ToggleAudioMute(-1, 1) || segments.Revision() != revision {
		t.Fatal("mute changed clip geometry or did not create an edit")
	}
	var timeline Timeline
	timeline.Sync(&segments, 8*second)
	if _, ok := timeline.Split(second); !ok {
		t.Fatal("split was rejected")
	}
	if !timeline.DeleteRange(2*second, 4*second) {
		t.Fatal("cross-clip deletion was rejected")
	}
	if !segments.Move(2, 0) || !timeline.Trim(0, second, 2500*time.Millisecond) {
		t.Fatal("move or trim was rejected")
	}
	want := AudioMutes{Tracks: []int{1}, Clips: []ClipMute{{Clip: 1, Streams: []int{2}}, {Clip: 2, Streams: []int{2}}}}
	if got := segments.AudioMutes(); !reflect.DeepEqual(got, want) {
		t.Fatalf("muting was not preserved by editing: %+v", got)
	}
	for range 4 {
		if !segments.Undo() {
			t.Fatal("could not undo geometry edits")
		}
	}
	if !segments.Undo() || segments.TrackMuted(1) || !segments.ClipMuted(0, 2) {
		t.Fatal("undo of track mute affected the clip mute")
	}
	if !segments.Undo() || segments.HasAudioMutes() {
		t.Fatal("undo did not clear the last mute")
	}
	for range 6 {
		if !segments.Redo() {
			t.Fatal("could not redo audio and geometry edits")
		}
	}
	if got := segments.AudioMutes(); !reflect.DeepEqual(got, want) {
		t.Fatalf("redo did not restore the audio edits: %+v", got)
	}
}

func TestAudioGainsFollowFragmentsAndHistory(t *testing.T) {
	var segments Segments
	if err := segments.Add(0, 4*time.Second, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if !segments.SetAudioGainDB(-1, 1, -3) || !segments.SetAudioGainDB(0, 1, 3) || segments.HasAudioEditsForClip(0) {
		t.Fatal("equal and opposite gains should leave the clip unchanged")
	}
	if segments.SetAudioGainDB(0, 1, 13) || segments.SetAudioGainDB(0, 1, 3) {
		t.Fatal("invalid or repeated gain created an edit")
	}
	var timeline Timeline
	timeline.Sync(&segments, 5*time.Second)
	if _, ok := timeline.Split(time.Second); !ok || segments.AudioGainDB(0, 1) != 3 || segments.AudioGainDB(1, 1) != 3 {
		t.Fatal("split did not preserve clip gains")
	}
	if !segments.SetAudioGainDB(1, 1, 0) || !segments.HasAudioEditsForClip(1) || segments.HasAudioEditsForClip(0) {
		t.Fatal("reset affected a neighboring clip")
	}
	if !segments.Undo() || segments.AudioGainDB(1, 1) != 3 || !segments.Redo() || segments.AudioGainDB(1, 1) != 0 {
		t.Fatal("undo and redo lost the clip gain")
	}
	if !timeline.DeleteRange(0, time.Second) || segments.HasClipAudioEdits() {
		t.Fatal("deleting a clip retained its gain")
	}
}
