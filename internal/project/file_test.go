package project

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/reencode"
	"video-editor/internal/videogeometry"
)

func TestProjectFileRoundTripAndReplacement(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "edição"+Extension)
	video := filepath.Join(dir, "gravação com espaços.mp4")
	if err := os.WriteFile(video, []byte("original media"), 0600); err != nil {
		t.Fatal(err)
	}
	d := Document{Source: video, Selected: -1, Export: Export{
		Container: domain.MKV, Mode: domain.Reencode, Profile: reencode.BuiltinProfiles()[1],
		Preset: 1, FPS: 60, SizePresetMB: 50,
	}}
	d.Video = domain.VideoTransform{Crop: domain.VideoCrop{Left: 17, Top: 13, Right: 139, Bottom: 87}, ApplyCrop: true, QuarterTurns: 1, FlipH: true, FlipV: true}
	d.Export.Profile.ScaleMode = videogeometry.Fill
	audio := filepath.Join(dir, "áudio original.wav")
	if err := os.WriteFile(audio, []byte("original audio"), 0600); err != nil {
		t.Fatal(err)
	}
	d.ImportedAudio = []domain.AudioReference{{Path: audio, Offset: -time.Second, SourceStream: 2}}
	ctx := context.Background()
	for _, ranges := range [][]domain.TimeRange{nil, {}} {
		d.Ranges = ranges
		if err := Save(ctx, path, d); err != nil {
			t.Fatal(err)
		}
		got, err := Read(path)
		want := d
		want.Version = version
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("round trip got %+v, %v, want %+v", got, err, want)
		}
		data, err := os.ReadFile(path)
		var stored Document
		if err != nil || json.Unmarshal(data, &stored) != nil || stored.Source != filepath.Base(video) ||
			len(stored.ImportedAudio) != 1 || stored.ImportedAudio[0].Path != filepath.Base(audio) || d.ImportedAudio[0].Path != audio {
			t.Fatalf("project did not store a relative reference: %+v, %v", stored, err)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	d.Export.FPS = 30
	if err := Save(cancelled, path, d); err == nil {
		t.Fatal("cancelled save succeeded")
	}
	if got, err := Read(path); err != nil || got.Export.FPS != 60 {
		t.Fatalf("cancelled save changed existing project: %+v, %v", got, err)
	}
	future := []byte(`{"version":99,"source":"video.mp4"}`)
	if err := os.WriteFile(path, future, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(path); err == nil {
		t.Fatal("opened an unsupported version")
	}
	if err := Save(ctx, path, d); err == nil {
		t.Fatal("overwrote an unsupported version")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != string(future) {
		t.Fatalf("unsupported project changed: %s, %v", got, err)
	}
}

func TestProjectAudioOutputSettings(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mix"+Extension)
	d := Document{Source: filepath.Join(dir, "video.mkv"), Selected: -1, Export: Export{
		Container: domain.MKV, Mode: domain.Hybrid, Profile: reencode.BuiltinProfiles()[1], Preset: 1, SizePresetMB: 50,
		AudioOutput: domain.AudioOutput{Mix: true, SampleRate: 44100, Layout: "mono", Average: true}, ExcludedImportedAudio: []uint64{3},
	}, ImportedAudio: []domain.AudioReference{{Path: filepath.Join(dir, "audio.wav"), ID: 3, Track: 3, SourceStream: 0}}}
	for _, media := range []string{d.Source, d.ImportedAudio[0].Path} {
		if err := os.WriteFile(media, []byte("original media"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := Save(context.Background(), path, d); err != nil {
		t.Fatal(err)
	}
	got, err := Read(path)
	if err != nil || !reflect.DeepEqual(got.Export, d.Export) {
		t.Fatalf("routing settings changed: %+v, %v", got.Export, err)
	}
	d.Export.ExcludedImportedAudio = []uint64{99}
	if err := Save(context.Background(), path, d); err == nil {
		t.Fatal("accepted an unknown excluded track")
	}
}
