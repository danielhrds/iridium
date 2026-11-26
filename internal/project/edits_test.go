package project

import (
	"testing"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/editing"
)

func TestSameEdits(t *testing.T) {
	second := domain.Rational{Numerator: 1, Denominator: 1}
	base := Document{
		Source: "D:/vídeo.mp4",
		Ranges: []domain.TimeRange{{Start: domain.Timestamp{Ticks: 1, TimeBase: second}, End: domain.Timestamp{Ticks: 4, TimeBase: second}}},
		Audio:  editing.AudioMutes{Tracks: []int{1}},
		Gains:  editing.AudioGains{Tracks: []domain.AudioGain{{Stream: 1, Decibels: -6}}},
		ImportedAudio: []domain.AudioReference{{
			Path: "D:/music.flac", Offset: time.Second, ID: 1, Track: 1,
		}},
		Video: domain.VideoTransform{Crop: domain.VideoCrop{Right: 320, Bottom: 180}},
	}
	same := base
	same.Selection = base.Ranges[0]
	same.Selected = 3
	same.Export = Export{Container: domain.MKV, FPS: 60}
	same.Detachments = editing.AudioDetachments{Tracks: []int{}}
	if !SameEdits(base, same) {
		t.Fatal("selection, export settings and empty-versus-nil edit lists must not count as edits")
	}

	changes := map[string]func(*Document){
		"source":     func(d *Document) { d.Source = "D:/other.mp4" },
		"ranges":     func(d *Document) { d.Ranges = nil },
		"range end":  func(d *Document) { d.Ranges = []domain.TimeRange{{End: domain.Timestamp{Ticks: 5, TimeBase: second}}} },
		"mute":       func(d *Document) { d.Audio = editing.AudioMutes{} },
		"gain":       func(d *Document) { d.Gains.Tracks = []domain.AudioGain{{Stream: 1, Decibels: -3}} },
		"detachment": func(d *Document) { d.Detachments.Tracks = []int{2} },
		"imported": func(d *Document) {
			d.ImportedAudio = append(d.ImportedAudio, domain.AudioReference{Path: "D:/voice.wav"})
		},
		"clip offset": func(d *Document) {
			d.ImportedAudio = []domain.AudioReference{{Path: "D:/music.flac", Offset: 2 * time.Second, ID: 1, Track: 1}}
		},
		"crop": func(d *Document) { d.Video.ApplyCrop = true },
	}
	for name, change := range changes {
		changed := base
		changed.Ranges = append([]domain.TimeRange(nil), base.Ranges...)
		change(&changed)
		if SameEdits(base, changed) {
			t.Errorf("%s change was not detected", name)
		}
	}
}
