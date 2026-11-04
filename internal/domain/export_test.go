package domain

import (
	"reflect"
	"strings"
	"testing"
)

func exampleExport() ExportRequest {
	return ExportRequest{
		Project: exampleProject(), VideoStream: 0, AudioStreams: []int{5, 2},
		Settings: ExportSettings{Mode: StreamCopy, Container: MP4},
	}
}

func TestExportAudioSelection(t *testing.T) {
	for _, indices := range [][]int{{5, 2}, {2}, {5}, {}} {
		request := exampleExport()
		request.AudioStreams = indices
		before := append([]int{}, indices...)

		if err := request.Validate(); err != nil {
			t.Fatal(err)
		}

		if !reflect.DeepEqual(request.AudioStreams, before) {
			t.Fatal("validation changed the explicit audio selection/order")
		}
	}

	request := exampleExport()
	request.Project.Assets[0].Streams = request.Project.Assets[0].Streams[:1]
	request.AudioStreams = nil
	if err := request.Validate(); err != nil {
		t.Fatalf("video without audio should be valid: %v", err)
	}
}

func TestExportSettings(t *testing.T) {
	for _, fps := range []int64{24, 30, 60, 120} {
		for _, bytes := range []int64{20_000_000, 50_000_000, 200_000_000, 500_000_000, 12_345_678} {
			settings := ExportSettings{Mode: Reencode, Container: MKV, FrameRate: &Rational{fps * 2, 2}, MaxBytes: &bytes}
			if err := settings.Validate(); err != nil {
				t.Fatalf("FPS %d, size %d: %v", fps, bytes, err)
			}
		}
	}

	if err := (ExportSettings{Mode: Reencode, Container: MP4}).Validate(); err != nil {
		t.Fatalf("re-encode with Source FPS should be valid: %v", err)
	}

	if err := (ExportSettings{Mode: Reencode, Container: MP4, FrameRate: &Rational{30000, 1001}}).Validate(); err != nil {
		t.Fatalf("valid fractional FPS must not be rounded or rejected: %v", err)
	}
}

func TestInvalidExport(t *testing.T) {
	for _, test := range []struct {
		name, diagnostic string
		change           func(*ExportRequest)
	}{
		{"empty edit", "kept clip", func(r *ExportRequest) { r.Project.Clips = nil }},
		{"unknown mode", "mode", func(r *ExportRequest) { r.Settings.Mode = "unknown" }},
		{"unknown format", "container", func(r *ExportRequest) { r.Settings.Container = "avi" }},
		{"copy plus FPS", "stream copy", func(r *ExportRequest) { r.Settings.FrameRate = &Rational{60, 1} }},
		{"copy plus size", "stream copy", func(r *ExportRequest) { r.Settings.MaxBytes = new(int64(50_000_000)) }},
		{"copy plus mix", "mixing requires", func(r *ExportRequest) { r.Settings.Audio = AudioOutput{Mix: true, SampleRate: 48000, Layout: "stereo"} }},
		{"invalid mix format", "mono or stereo", func(r *ExportRequest) {
			r.Settings.Mode = Reencode
			r.Settings.Audio = AudioOutput{Mix: true, SampleRate: 48000, Layout: "unknown"}
		}},
		{"invalid mix rate", "44100 or 48000", func(r *ExportRequest) {
			r.Settings.Mode = Reencode
			r.Settings.Audio = AudioOutput{Mix: true, SampleRate: 1, Layout: "mono"}
		}},
		{"empty mix", "at least one audio", func(r *ExportRequest) {
			r.Settings.Mode = Reencode
			r.AudioStreams = nil
			r.Settings.Audio = AudioOutput{Mix: true, SampleRate: 48000, Layout: "stereo"}
		}},
		{"inactive mix format", "mixed output", func(r *ExportRequest) { r.Settings.Audio = AudioOutput{SampleRate: 48000} }},
		{"invalid FPS", "frame rate", func(r *ExportRequest) { r.Settings.FrameRate = &Rational{60, 0} }},
		{"negative FPS", "frame rate", func(r *ExportRequest) { r.Settings.FrameRate = &Rational{-30, 1} }},
		{"invalid size", "positive byte", func(r *ExportRequest) { r.Settings.MaxBytes = new(int64(0)) }},
		{"wrong video", "video stream", func(r *ExportRequest) { r.VideoStream = 2 }},
		{"cover art", "video stream", func(r *ExportRequest) { r.Project.Assets[0].Streams[0].AttachedPicture = true }},
		{"unknown audio", "audio stream", func(r *ExportRequest) { r.AudioStreams = []int{99} }},
		{"wrong audio type", "audio stream", func(r *ExportRequest) { r.AudioStreams = []int{0} }},
		{"duplicate audio", "duplicated", func(r *ExportRequest) { r.AudioStreams = []int{2, 2} }},
		{"multiple sources", "one source", func(r *ExportRequest) {
			other := r.Project.Assets[0]
			other.ID = "other"
			r.Project.Assets = append(r.Project.Assets, other)
			r.Project.Clips[1].AssetID = other.ID
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := exampleExport()
			test.change(&request)

			if err := request.Validate(); err == nil || !strings.Contains(err.Error(), test.diagnostic) {
				t.Fatalf("expected %q error, got %v", test.diagnostic, err)
			}
		})
	}
}

func TestParseMegabytes(t *testing.T) {
	for _, test := range []struct {
		input string
		bytes int64
	}{
		{"20", 20_000_000}, {"50", 50_000_000}, {"200", 200_000_000}, {"500", 500_000_000},
		{" 12.3456789 ", 12_345_678}, {"1.000001", 1_000_001}, {".0000019", 1},
		{"020", 20_000_000}, {"00008.000001", 8_000_001},
		{"9223372036854.775807", 9_223_372_036_854_775_807},
	} {
		bytes, err := ParseMegabytes(test.input)
		if err != nil || bytes != test.bytes {
			t.Fatalf("%q: got %d bytes, %v; expected %d", test.input, bytes, err, test.bytes)
		}
	}
	for _, input := range []string{"", ".", "0", "-1", "NaN", "Inf", "1/2", "0x10", "1e10", "1..2", "0.0000009", "9223372036854.775808"} {
		if _, err := ParseMegabytes(input); err == nil {
			t.Errorf("invalid MB value %q was accepted", input)
		}
	}
}
