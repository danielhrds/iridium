package reencode

import (
	"math"
	"reflect"
	"strings"
	"testing"

	"video-editor/internal/domain"
)

func budgetPlan(t *testing.T, request domain.ExportRequest, encoder string) *ExportPlan {
	t.Helper()
	plan, err := BuildPlan(request, 64)
	if err != nil {
		t.Fatal(err)
	}
	p := &ExportPlan{plan: plan, profile: BuiltinProfiles()[1]}
	p.profile.AudioEncoder = encoder
	p.streams = append(p.streams, StreamMapping{Kind: "video", SourceIndex: request.VideoStream})
	for _, index := range request.AudioStreams {
		stream := StreamMapping{Kind: "audio", SourceIndex: index, SampleRate: 44_100, Channels: 1}
		if index == 2 {
			stream.SampleRate, stream.Channels = 48_000, 2
		}
		p.streams = append(p.streams, stream)
	}
	return p
}

func TestSizeBudgetAccountsForSelectedOutputAudio(t *testing.T) {
	for _, container := range []domain.Container{domain.MP4, domain.MKV} {
		for _, test := range []struct {
			name, encoder string
			audio         []int
			audioKbps     int
			audioBytes    int64
			videoKbps     int
		}{
			{"silent", "aac", nil, 160, 0, 78_944},
			{"single AAC", "aac", []int{1}, 128, 32_000, 78_816},
			{"separate AAC", "aac", []int{2, 1}, 192, 96_000, 78_560},
			{"single PCM", "pcm_s16le", []int{2}, 0, 384_000, 77_408},
			{"separate PCM", "pcm_s16le", []int{2, 1}, 0, 560_400, 76_702},
		} {
			if container == domain.MP4 && test.encoder == "pcm_s16le" {
				continue
			}
			t.Run(string(container)+"/"+test.name, func(t *testing.T) {
				request := planRequest("source.mkv")
				request.AudioStreams, request.Settings.Container = test.audio, container
				p := budgetPlan(t, request, test.encoder)
				p.profile.AudioKbps = test.audioKbps
				before := p.Streams()
				budget, err := p.SizeBudget(20_000_000)
				if err != nil {
					t.Fatal(err)
				}
				if budget.MaxBytes != 20_000_000 || budget.OverheadBytes != 264_000 || budget.AudioBytes != test.audioBytes || budget.VideoKbps != test.videoKbps || budget.VideoBytes+budget.AudioBytes+budget.OverheadBytes != budget.MaxBytes {
					t.Fatalf("incorrect budget: %+v", budget)
				}
				if !reflect.DeepEqual(before, p.Streams()) || p.Profile().RateControl == AverageBitrate {
					t.Fatal("budget calculation changed the prepared export")
				}
			})
		}
	}
}

func TestSizeBudgetUsesPlannedVideoAndAudioDurations(t *testing.T) {
	for _, test := range []struct {
		name      string
		fps       *domain.Rational
		video     domain.Timestamp
		videoKbps int
	}{
		{"Source", nil, nanosecondTimestamp(1_010_000_000), 156_004},
		{"30 FPS", new(domain.Rational{Numerator: 30, Denominator: 1}), domain.Timestamp{Ticks: 31, TimeBase: domain.Rational{Numerator: 1, Denominator: 30}}, 152_482},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := planRequest("source.mkv")
			request.Project.Clips[0].Range = domain.TimeRange{Start: nanosecondTimestamp(2_015_000_000), End: nanosecondTimestamp(2_520_000_000)}
			request.Project.Clips[1].Range = domain.TimeRange{Start: nanosecondTimestamp(15_000_000), End: nanosecondTimestamp(520_000_000)}
			request.Settings.FrameRate = test.fps
			budget, err := budgetPlan(t, request, "aac").SizeBudget(20_000_000)
			if err != nil {
				t.Fatal(err)
			}
			if order, err := budget.VideoDuration.Compare(test.video); err != nil || order != 0 {
				t.Fatalf("video duration: %+v", budget.VideoDuration)
			}
			if order, err := budget.AudioDuration.Compare(nanosecondTimestamp(1_010_000_000)); err != nil || order != 0 {
				t.Fatalf("audio duration: %+v", budget.AudioDuration)
			}
			if budget.AudioBytes != 40_400 || budget.VideoKbps != test.videoKbps {
				t.Fatalf("incorrect fractional-duration budget: %+v", budget)
			}
		})
	}
	request := planRequest("source.mkv")
	request.Project.Clips = request.Project.Clips[:1]
	request.Project.Clips[0].Range = domain.TimeRange{Start: nanosecondTimestamp(600), End: nanosecondTimestamp(2400)}
	budget, err := budgetPlan(t, request, "pcm_s16le").SizeBudget(20_000_000)
	if err != nil || budget.AudioBytes != 6 {
		t.Fatalf("subsample PCM duration must reserve one whole sample per channel: %+v, %v", budget, err)
	}
	if order, err := budget.VideoDuration.Compare(nanosecondTimestamp(1_000)); err != nil || order != 0 {
		t.Fatal("budget used requested time instead of the planned microsecond boundary")
	}
}

func TestSizeBudgetFeasibilityAndIntegerLimits(t *testing.T) {
	request := planRequest("source.mkv")
	request.AudioStreams = nil
	p := budgetPlan(t, request, "aac")
	for _, test := range []struct {
		limit      int64
		diagnostic string
	}{
		{0, "positive byte count"}, {-1, "positive byte count"}, {64_000, "container reserve"}, {64_898, "less than 1 kbit/s"},
	} {
		if _, err := p.SizeBudget(test.limit); err == nil || !strings.Contains(err.Error(), test.diagnostic) {
			t.Fatalf("%d bytes: expected %q error, got %v", test.limit, test.diagnostic, err)
		}
	}
	budget, err := p.SizeBudget(64_899)
	if err != nil || budget.VideoBytes != 250 || budget.VideoKbps != 1 {
		t.Fatalf("minimum supported bitrate: %+v, %v", budget, err)
	}
	budget, err = p.SizeBudget(math.MaxInt64)
	if err != nil || budget.VideoKbps != maxVideoKbps || budget.VideoBytes+budget.OverheadBytes != math.MaxInt64 {
		t.Fatalf("large budget overflowed or exceeded the encoder bitrate range: %+v, %v", budget, err)
	}
	p = budgetPlan(t, planRequest("source.mkv"), "aac")
	if _, err := p.SizeBudget(100_000); err == nil || !strings.Contains(err.Error(), "change audio settings") {
		t.Fatalf("audio consumed the video budget without an actionable error: %v", err)
	}
	p.profile.AudioEncoder = "pcm_s16le"
	p.streams[1].SampleRate, p.streams[1].Channels = math.MaxInt64, math.MaxInt
	if _, err := p.SizeBudget(math.MaxInt64); err == nil || !strings.Contains(err.Error(), "no video budget") {
		t.Fatalf("PCM budget overflowed instead of rejecting an infeasible target: %v", err)
	}
}

func TestRetryVideoBitrateBudget(t *testing.T) {
	for _, test := range []struct {
		name                                string
		maximum, available, actual, payload int64
		previous, expected                  int
	}{
		{"video overshoot", 1_000_000, 800_000, 1_100_000, 900_000, 800, 702},
		{"audio and overhead grew", 1_000_000, 800_000, 1_200_000, 600_000, 800, 520},
		{"retain initial reserve", 1_000_000, 200_000, 1_100_000, 500_000, 400, 160},
		{"large products", 5_000_000_000_000_000_000, 4_000_000_000_000_000_000, 9_000_000_000_000_000_000, 8_000_000_000_000_000_000, 1_000_000, 493_750},
	} {
		t.Run(test.name, func(t *testing.T) {
			budget := BitrateBudget{MaxBytes: test.maximum, VideoBytes: test.available}
			kbps, err := budget.retryVideoKbps(test.previous, test.actual, test.payload)
			if err != nil || kbps != test.expected || kbps >= test.previous {
				t.Fatalf("got %d kbit/s, %v; expected %d below %d", kbps, err, test.expected, test.previous)
			}
		})
	}
	budget := BitrateBudget{MaxBytes: 1_000_000, VideoBytes: 800_000}
	for _, test := range []struct {
		name            string
		previous        int
		actual, payload int64
	}{
		{"already within limit", 800, 1_000_000, 900_000},
		{"missing payload", 800, 1_100_000, 0},
		{"impossible payload", 800, 1_100_000, 1_200_000},
		{"fixed bytes exhaust limit", 800, 1_100_000, 100_000},
		{"no lower supported bitrate", 1, 1_100_000, 900_000},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := budget.retryVideoKbps(test.previous, test.actual, test.payload); err == nil {
				t.Fatal("unusable retry budget was accepted")
			}
		})
	}
}
