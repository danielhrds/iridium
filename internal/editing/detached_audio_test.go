package editing

import (
	"reflect"
	"testing"
	"time"

	"video-editor/internal/domain"
)

func TestDetachSourceAudioIsAtomicAndPreservesEdits(t *testing.T) {
	var s Segments
	for _, span := range [][2]time.Duration{{2 * time.Second, 3 * time.Second}, {0, time.Second}} {
		if err := s.Add(span[0], span[1], 4*time.Second); err != nil {
			t.Fatal(err)
		}
	}
	s.SetAudioGainDB(-1, 1, -3)
	s.SetAudioGainDB(0, 1, -6)
	s.SetAudioGainDB(-1, 2, 12)
	s.SetAudioGainDB(0, 2, 12)
	s.ToggleAudioMute(0, 1)
	beforeRanges, beforeMutes, beforeGains, revision := s.Ranges(), s.AudioMutes(), s.AudioGains(), s.Revision()
	sources := []domain.ImportedAudio{
		{AudioReference: domain.AudioReference{Path: "source.mkv", SourceStream: 1}, Stream: 1, Duration: 4 * time.Second},
		{AudioReference: domain.AudioReference{Path: "source.mkv", SourceStream: 2}, Stream: 2, Duration: 4 * time.Second},
	}
	ids, err := s.DetachAudio(0, sources, 4*time.Second)
	if err != nil || len(ids) != 2 {
		t.Fatalf("detach: %v, %v", ids, err)
	}
	clips := s.ImportedAudio()
	if clips[0].Offset != 0 || clips[0].SourceStart != 2*time.Second || clips[0].Out() != 3*time.Second || clips[0].GainDB != -9 || !clips[0].Muted || clips[1].GainDB != 24 || clips[0].Track == clips[1].Track {
		t.Fatalf("detachment lost source settings: %+v", clips)
	}
	if !s.AudioDetached(0, 1) || !s.AudioDetached(0, 2) || s.AudioDetached(1, 1) || s.Revision() != revision {
		t.Fatal("detachment changed the video or other clips")
	}
	if _, err := s.DetachAudio(0, sources, 4*time.Second); err == nil {
		t.Fatal("detached audio was duplicated")
	}
	if !s.Undo() || s.HasDetachedAudio() || len(s.ImportedAudio()) != 0 || s.Revision() != revision || !reflect.DeepEqual(s.Ranges(), beforeRanges) || !reflect.DeepEqual(s.AudioMutes(), beforeMutes) || !reflect.DeepEqual(s.AudioGains(), beforeGains) {
		t.Fatal("undo did not atomically restore the source link")
	}
	if !s.Redo() || !reflect.DeepEqual(s.ImportedAudio(), clips) {
		t.Fatal("redo lost detached audio")
	}
	var timeline Timeline
	timeline.Sync(&s, 4*time.Second)
	if _, changed := timeline.Split(500 * time.Millisecond); !changed || !s.AudioDetached(0, 1) || !s.AudioDetached(1, 1) || s.AudioDetached(2, 1) {
		t.Fatal("video split lost detached state")
	}
	if !timeline.DeleteRange(0, time.Second) || !reflect.DeepEqual(s.ImportedAudio(), clips) {
		t.Fatal("video deletion changed detached audio")
	}
	var restored Segments
	restored.items = make([]segment, s.Len())
	if err := restored.RestoreAudioDetachments(s.AudioDetachments(), []int{1, 2}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(restored.AudioDetachments(), s.AudioDetachments()) {
		t.Fatal("detached state did not restore")
	}
	var full Segments
	for range domain.MaxImportedAudio {
		if _, err := full.AddImportedAudio(domain.ImportedAudio{AudioReference: domain.AudioReference{Path: "external.wav"}, Duration: time.Second}); err != nil {
			t.Fatal(err)
		}
	}
	prior := full.ImportedAudio()
	if _, err := full.DetachAudio(-1, sources, 4*time.Second); err == nil || full.HasDetachedAudio() || !reflect.DeepEqual(prior, full.ImportedAudio()) {
		t.Fatal("failed detachment changed existing state")
	}
}
