package reencode

import (
	"testing"

	"video-editor/internal/domain"
)

func TestCadencePlanning(t *testing.T) {
	for _, test := range []struct {
		fps, duration, frames int64
	}{
		{24, 1, 1}, {24, 1_000_000, 24}, {24, 1_000_001, 25},
		{24, 1_010_000, 25}, {30, 1_010_000, 31}, {60, 1_010_000, 61}, {120, 1_010_000, 122},
	} {
		cadence, err := planCadence(&domain.Rational{Numerator: test.fps, Denominator: 1}, test.duration)
		if err != nil {
			t.Fatal(err)
		}
		if cadence.Frames != test.frames {
			t.Fatalf("%d FPS, %d microseconds: got %d frames, expected %d", test.fps, test.duration, cadence.Frames, test.frames)
		}
		end := cadence.Duration()
		target := ffmpegTimestamp(test.duration)
		if order, err := end.Compare(target); err != nil || order < 0 {
			t.Fatal("last frame does not cover the selected duration")
		}
		end.Ticks--
		if order, err := end.Compare(target); err != nil || order >= 0 {
			t.Fatal("cadence contains a frame starting outside the selection")
		}
	}
	if cadence, err := planCadence(nil, 1_000_000); err != nil || cadence != nil {
		t.Fatal("Source mode acquired a fixed cadence")
	}
	for _, rate := range []domain.Rational{{Numerator: 0, Denominator: 1}, {Numerator: 25, Denominator: 1}, {Numerator: 30000, Denominator: 1001}, {Numerator: 60, Denominator: 0}} {
		if _, err := planCadence(&rate, 1_000_000); err == nil {
			t.Fatalf("unsupported frame rate accepted: %+v", rate)
		}
	}
}

func TestCadenceSnapshot(t *testing.T) {
	request := planRequest("source.mkv")
	request.Settings.FrameRate = &domain.Rational{Numerator: 120, Denominator: 2}
	plan, err := BuildPlan(request, 1024)
	if err != nil {
		t.Fatal(err)
	}
	request.Settings.FrameRate.Numerator = 24
	cadence := plan.Cadence()
	if cadence.FrameRate != (domain.Rational{Numerator: 60, Denominator: 1}) || cadence.Frames != 120 {
		t.Fatalf("incorrect normalized cadence: %+v", cadence)
	}
	cadence.Frames = 1
	cadence.FrameRate.Numerator = 1
	if plan.Cadence().Frames != 120 || plan.Cadence().FrameRate.Numerator != 60 {
		t.Fatal("cadence snapshot was mutated")
	}
	choices := FrameRates()
	choices[0].Numerator = 1
	if FrameRates()[0].Numerator != 24 {
		t.Fatal("frame-rate choices are shared mutable state")
	}
}
