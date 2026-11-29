package reencode

import (
	"math"
	"reflect"
	"strings"
	"testing"

	"video-editor/internal/domain"
)

func nanosecondTimestamp(ticks int64) domain.Timestamp {
	return domain.Timestamp{Ticks: ticks, TimeBase: domain.Rational{Numerator: 1, Denominator: 1_000_000_000}}
}

func planRequest(path string) domain.ExportRequest {
	duration := nanosecondTimestamp(4_000_000_000)
	return domain.ExportRequest{
		Project: domain.Project{
			Assets: []domain.Asset{{ID: "source", Path: path, Duration: &duration, Streams: []domain.Stream{{Index: 0, Kind: domain.VideoStream}, {Index: 1, Kind: domain.AudioStream}, {Index: 2, Kind: domain.AudioStream}}}},
			Clips: []domain.Clip{
				{ID: "later", AssetID: "source", Range: domain.TimeRange{Start: nanosecondTimestamp(2_000_000_000), End: nanosecondTimestamp(3_000_000_000)}},
				{ID: "earlier", AssetID: "source", Range: domain.TimeRange{Start: nanosecondTimestamp(0), End: nanosecondTimestamp(1_000_000_000)}},
			},
		},
		VideoStream: 0, AudioStreams: []int{2, 1}, Settings: domain.ExportSettings{Mode: domain.Reencode, Container: domain.MKV},
	}
}

func TestPlanReportsCommandPrecision(t *testing.T) {
	request := planRequest("source.mkv")
	request.Project.Clips[0].Range = domain.TimeRange{Start: nanosecondTimestamp(600), End: nanosecondTimestamp(2400)}
	request.Project.Clips[1].Range = domain.TimeRange{Start: nanosecondTimestamp(5000), End: nanosecondTimestamp(6400)}
	plan, err := BuildPlan(request, 64)
	if err != nil {
		t.Fatal(err)
	}
	segments := plan.Segments()
	for index, expected := range [][4]int64{{1, 2, 0, 1}, {5, 6, 1, 2}} {
		segment := segments[index]
		if segment.RequestedRange != request.Project.Clips[index].Range {
			t.Fatal("requested interval was changed")
		}
		actual := [4]int64{segment.InputRange.Start.Ticks, segment.InputRange.End.Ticks, segment.OutputRange.Start.Ticks, segment.OutputRange.End.Ticks}
		if actual != expected || segment.InputRange.Start.TimeBase != (domain.Rational{Numerator: 1, Denominator: 1_000_000}) {
			t.Fatalf("segment #%d: %+v", index, segment)
		}
	}
	if order, err := plan.RequestedDuration().Compare(nanosecondTimestamp(3200)); err != nil || order != 0 {
		t.Fatal("requested duration was rounded")
	}
	if order, err := plan.TargetDuration().Compare(nanosecondTimestamp(2000)); err != nil || order != 0 {
		t.Fatal("command duration does not match the quantized timeline")
	}
}

func TestPlanCanKeepSingleVideoInputFrameRate(t *testing.T) {
	request := planRequest("source.mkv")
	request.Project.Clips = request.Project.Clips[:1]
	plan, err := buildPlan(request, 64)
	if err != nil {
		t.Fatal(err)
	}
	if err := plan.configureFilters(request, ffmpegTimeBase(), nil, false, true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plan.FilterGraph(), "[vseg0]null[vout]") {
		t.Fatalf("single video input must retain the source frame rate hint: %s", plan.FilterGraph())
	}
}

func TestPlanIsIndependentOfMutableInputs(t *testing.T) {
	request := planRequest("source espaço '&.mkv")
	request.Settings.MaxBytes = new(int64(20_000_000))
	plan, err := BuildPlan(request, 64)
	if err != nil {
		t.Fatal(err)
	}
	arguments, maps, segments := plan.FFmpegFilterArguments(), plan.OutputMaps(), plan.Segments()
	request.Project.Assets[0].Path = "different.mkv"
	*request.Project.Assets[0].Duration = nanosecondTimestamp(1)
	request.Project.Clips[0].Range.Start = nanosecondTimestamp(1)
	request.AudioStreams[0] = 99
	request.Settings.Container = domain.MP4
	*request.Settings.MaxBytes = 1
	changedArguments, changedMaps, changedSegments := plan.FFmpegFilterArguments(), plan.OutputMaps(), plan.Segments()
	changedArguments[0] = "changed"
	changedMaps[0] = "changed"
	changedSegments[0].InputRange.Start = nanosecondTimestamp(1)
	if !reflect.DeepEqual(plan.FFmpegFilterArguments(), arguments) || !reflect.DeepEqual(plan.OutputMaps(), maps) || !reflect.DeepEqual(plan.Segments(), segments) || plan.Container() != domain.MKV {
		t.Fatal("plan snapshot was mutated")
	}
	if plan.MaxBytes() != 20_000_000 {
		t.Fatal("planned size limit was mutated")
	}
}

func TestPlanRejectsUnrepresentableOrUnsupportedRequests(t *testing.T) {
	for _, test := range []struct {
		name, diagnostic string
		budget           int
		change           func(*domain.ExportRequest)
	}{
		{"zero budget", "budget", 0, func(*domain.ExportRequest) {}},
		{"oversized budget", "budget", math.MaxInt32 + 1, func(*domain.ExportRequest) {}},
		{"stream copy", "Re-encode", 64, func(r *domain.ExportRequest) { r.Settings.Mode = domain.StreamCopy }},
		{"unsupported FPS", "frame rate", 64, func(r *domain.ExportRequest) { r.Settings.FrameRate = &domain.Rational{Numerator: 25, Denominator: 1} }},
		{"invalid target size", "positive byte", 64, func(r *domain.ExportRequest) { r.Settings.MaxBytes = new(int64(0)) }},
		{"submicrosecond interval", "microsecond precision", 64, func(r *domain.ExportRequest) {
			r.Project.Clips = r.Project.Clips[:1]
			r.Project.Clips[0].Range = domain.TimeRange{Start: nanosecondTimestamp(100), End: nanosecondTimestamp(400)}
		}},
		{"invalid mapping", "audio stream", 64, func(r *domain.ExportRequest) { r.AudioStreams = []int{99} }},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := planRequest("source.mkv")
			test.change(&request)
			if _, err := BuildPlan(request, test.budget); err == nil || !strings.Contains(err.Error(), test.diagnostic) {
				t.Fatalf("expected %q error, got %v", test.diagnostic, err)
			}
		})
	}
}
