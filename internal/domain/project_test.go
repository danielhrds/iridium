package domain

import (
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
)

func exampleProject() Project {
	duration := seconds(60)

	return Project{
		Assets: []Asset{{
			ID: "source", Path: "recordings/game espaço 試験.mp4", Duration: &duration,
			Streams: []Stream{
				{Index: 0, Kind: VideoStream, Codec: "av1"},
				{Index: 2, Kind: AudioStream, Codec: "aac", Title: "Game", Language: "por"},
				{Index: 5, Kind: AudioStream, Codec: "aac", Title: "Microphone"},
			},
		}},
		Clips: []Clip{
			{ID: "later", AssetID: "source", Range: TimeRange{seconds(40), seconds(55)}},
			{ID: "earlier", AssetID: "source", Range: TimeRange{seconds(10), seconds(20)}},
		},
	}
}

func TestProjectDurationAndOrder(t *testing.T) {
	project := exampleProject()
	before := append([]Clip(nil), project.Clips...)
	duration, err := project.Duration()
	if err != nil {
		t.Fatal(err)
	}

	if order, err := duration.Compare(seconds(25)); err != nil || order != 0 {
		t.Fatalf("edited duration must be 25 seconds: %#v, %v", duration, err)
	}

	if !reflect.DeepEqual(project.Clips, before) {
		t.Fatal("validation reordered the user-selected clips")
	}

	project.Clips[1].Range = TimeRange{seconds(55), seconds(60)}
	if err := project.Validate(); err != nil {
		t.Fatalf("adjacent half-open ranges should be valid: %v", err)
	}
}

func TestInvalidProject(t *testing.T) {
	for _, test := range []struct {
		name, diagnostic string
		change           func(*Project)
	}{
		{"missing asset ID", "asset", func(p *Project) { p.Assets[0].ID = "" }},
		{"duplicate asset", "duplicate asset", func(p *Project) { p.Assets = append(p.Assets, p.Assets[0]) }},
		{"invalid path", "media path", func(p *Project) { p.Assets[0].Path = "bad\x00path" }},
		{"unknown duration", "known asset duration", func(p *Project) { p.Assets[0].Duration = nil }},
		{"zero duration", "positive", func(p *Project) { p.Assets[0].Duration = new(seconds(0)) }},
		{"unknown reference", "unknown asset", func(p *Project) { p.Clips[0].AssetID = "missing" }},
		{"duplicate clip", "clip IDs", func(p *Project) { p.Clips[1].ID = p.Clips[0].ID }},
		{"overlap", "overlap", func(p *Project) { p.Clips[1].Range = TimeRange{seconds(45), seconds(58)} }},
		{"outside source", "exceeds", func(p *Project) { p.Clips[0].Range.End = seconds(61) }},
		{"duplicate stream", "unique", func(p *Project) { p.Assets[0].Streams[2].Index = 2 }},
		{"negative stream", "non-negative", func(p *Project) { p.Assets[0].Streams[2].Index = -1 }},
		{"unknown kind", "stream kind", func(p *Project) { p.Assets[0].Streams[0].Kind = "invalid" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			project := exampleProject()
			test.change(&project)

			if err := project.Validate(); err == nil || !strings.Contains(err.Error(), test.diagnostic) {
				t.Fatalf("expected %q error, got %v", test.diagnostic, err)
			}
		})
	}
}

func TestProjectDurationOverflow(t *testing.T) {
	project := exampleProject()
	project.Assets[0].Duration = new(seconds(math.MaxInt64))
	second := project.Assets[0]
	second.ID = "second"
	project.Assets = append(project.Assets, second)
	project.Clips = []Clip{
		{ID: "long", AssetID: "source", Range: TimeRange{seconds(0), seconds(math.MaxInt64)}},
		{ID: "extra", AssetID: "second", Range: TimeRange{seconds(0), seconds(1)}},
	}

	if _, err := project.Duration(); !errors.Is(err, ErrTimeOverflow) {
		t.Fatalf("expected edited duration overflow, got %v", err)
	}
}

func TestEmptyAndUnknownDurationProject(t *testing.T) {
	if err := (Project{}).Validate(); err != nil {
		t.Fatalf("empty editor state should be valid: %v", err)
	}

	project := exampleProject()
	project.Assets[0].Duration = nil
	project.Clips = nil
	if err := project.Validate(); err != nil {
		t.Fatalf("unknown duration without edits should be retained: %v", err)
	}
}
