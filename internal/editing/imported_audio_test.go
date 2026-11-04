package editing

import (
	"math"
	"slices"
	"testing"
	"time"

	"video-editor/internal/domain"
)

func TestImportedAudioEditsShareVideoHistory(t *testing.T) {
	var s Segments
	audio := domain.ImportedAudio{AudioReference: domain.AudioReference{Path: "audio.wav", Offset: -time.Second}, Duration: 4 * time.Second}
	id, err := s.AddImportedAudio(audio)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Add(0, time.Second, 4*time.Second); err != nil {
		t.Fatal(err)
	}
	videoRevision := s.Revision()
	right, err := s.SplitImportedAudio(id, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	clip, _ := s.ImportedClip(right)
	if clip.SourceStart != 2*time.Second || clip.Track != id || clip.End() != 3*time.Second {
		t.Fatalf("split changed source coordinates: %+v", clip)
	}
	clip.Offset = 1500 * time.Millisecond
	clip.SourceStart = 2500 * time.Millisecond
	clip.SourceEnd = 3500 * time.Millisecond
	clip.GainDB = -6
	clip.Muted = true
	if changed, err := s.UpdateImportedAudio(clip); err != nil || !changed {
		t.Fatalf("edit rejected: %v", err)
	}
	before := s.ImportedAudio()
	invalid := clip
	invalid.Offset = 500 * time.Millisecond
	if changed, err := s.UpdateImportedAudio(invalid); err == nil || changed {
		t.Fatal("overlap was accepted")
	}
	invalid = clip
	invalid.Offset = math.MaxInt64
	if changed, err := s.UpdateImportedAudio(invalid); err == nil || changed {
		t.Fatal("overflow was accepted")
	}
	if !slices.Equal(s.ImportedAudio(), before) || s.Revision() != videoRevision {
		t.Fatal("rejected edits or audio changed the video")
	}
	if !s.RemoveImportedAudio(right) || !s.Undo() {
		t.Fatal("delete or undo rejected")
	}
	if got, _ := s.ImportedClip(right); got != clip {
		t.Fatal("undo lost audio edits")
	}
	if !s.Undo() || !s.Undo() || len(s.ImportedAudio()) != 1 || s.Len() != 1 || s.Revision() != videoRevision {
		t.Fatal("audio undo changed video history")
	}
	if !s.Undo() || !s.WholeSource() || len(s.ImportedAudio()) != 1 {
		t.Fatal("video undo did not follow audio history")
	}
	if !s.Undo() || len(s.ImportedAudio()) != 0 {
		t.Fatal("audio import was not undone")
	}
	for range 4 {
		if !s.Redo() {
			t.Fatal("redo rejected")
		}
	}
	if got, _ := s.ImportedClip(right); got != clip {
		t.Fatal("redo lost edits")
	}
	if !s.Undo() {
		t.Fatal("undo rejected")
	}
	if _, err := s.SplitImportedAudio(id, 0); err != nil {
		t.Fatal(err)
	}
	if s.CanRedo() {
		t.Fatal("new split retained discarded redo")
	}
	legacy := []domain.ImportedAudio{audio}
	var restored Segments
	if err := restored.RestoreImportedAudio(legacy); err != nil {
		t.Fatal(err)
	}
	if restored.ImportedAudio()[0].ID == 0 || legacy[0].ID != 0 || restored.CanUndo() {
		t.Fatal("legacy restoration mutated the input or history")
	}
}
