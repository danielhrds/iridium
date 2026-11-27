//go:build native_smoke && preview_baseline

package desktop

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/playback"
	"video-editor/internal/testmedia/require"
)

type timelineSeekSample struct {
	Mode                                                        string
	TargetSeconds                                               float64
	QueueMS, StartMS, StartToRestartMS, RestartMS, CompletionMS float64
	PresentMS                                                   *float64 `json:",omitempty"`
	PreviewPending                                              bool
}

func TestTimelineSeekProfile(t *testing.T) {
	output, media := os.Getenv("VIDEO_EDITOR_SEEK_PROFILE"), os.Getenv("VIDEO_EDITOR_SMOKE_VIDEO")
	if output == "" || media == "" {
		t.Skip("set VIDEO_EDITOR_SEEK_PROFILE and VIDEO_EDITOR_SMOKE_VIDEO")
	}
	marked := os.Getenv("VIDEO_EDITOR_SEEK_MARKERS") == "1"
	require.AllowMissing(t)
	h := newPreviewHarness(t, media)
	smokeWindow(2, 0, 0)
	smokeFocus(true)
	h.editor = true
	v := h.v
	h.wait(func() bool {
		return v.controlsAvailable() && v.state.Seekable && v.timeline.rulerMax.X > v.timeline.rulerMin.X
	})
	if v.state.Duration < 39*time.Second {
		t.Fatal("seek profile requires at least 39 seconds of media")
	}
	v.player.SetPaused(true)
	h.wait(func() bool { return v.state.Paused })

	ms := func(delta uint64) float64 { return float64(delta) / 1e6 }
	measure := func(sample timelineSeekSample, requestNS, id, before uint64, target time.Duration) timelineSeekSample {
		if id == 0 {
			t.Fatal("seek rejected")
		}
		sample.TargetSeconds = target.Seconds()
		if marked {
			var nextPresent uint64
			h.afterDraw = func() {
				if sample.PresentMS != nil || !v.submitted || v.frames <= before {
					return
				}
				marker, err := baselineFrameMarker()
				if err != nil {
					t.Fatal(err)
				}
				if marker == int(target/time.Second) {
					nextPresent = readBaselineHost().Presents + 1
				}
			}
			defer func() { h.afterDraw = nil }()
			h.wait(func() bool {
				present := readBaselineHost()
				if nextPresent != 0 && present.Presents == nextPresent && present.LastPresentNS >= requestNS {
					elapsed := ms(present.LastPresentNS - requestNS)
					sample.PresentMS = &elapsed
				}
				return sample.PresentMS != nil && v.state.CompletedMove == id && !v.player.Moving() && !v.state.Seeking
			})
		} else {
			h.move(id, before)
		}
		complete := playback.BaselineNowNS()
		counters := playback.ReadBaselineCounters()
		if counters.SeekID != id || counters.SeekSentNS < requestNS ||
			counters.SeekStartedNS < counters.SeekSentNS || counters.SeekRestartNS < counters.SeekStartedNS {
			t.Fatalf("unmatched seek timings for request %d: %+v", id, counters)
		}
		if absTime(v.state.Position-target) > 50*time.Millisecond {
			t.Fatalf("exact seek resolved to %s, expected %s", v.state.Position, target)
		}
		sample.QueueMS = ms(counters.SeekSentNS - requestNS)
		sample.StartMS = ms(counters.SeekStartedNS - counters.SeekSentNS)
		sample.StartToRestartMS = ms(counters.SeekRestartNS - counters.SeekStartedNS)
		sample.RestartMS = ms(counters.SeekRestartNS - counters.SeekSentNS)
		sample.CompletionMS = ms(complete - requestNS)
		return sample
	}

	io := imgui.CurrentIO()
	mouse := func(target time.Duration, button *bool) {
		u := &v.timeline
		fraction := float32(float64(target) / float64(v.timelineDuration()))
		io.AddMousePosEvent(u.rulerMin.X+(u.rulerMax.X-u.rulerMin.X)*fraction, (u.rulerMin.Y+u.rulerMax.Y)/2)
		if button != nil {
			io.AddMouseButtonEvent(0, *button)
		}
	}
	click, release := true, false
	positions := []int{5, 26, 11, 33, 18, 7, 28, 14, 35, 21, 9, 30, 16, 37, 23, 12, 31, 19, 6, 34, 24, 10, 29, 17}
	samples := make([]timelineSeekSample, 0, len(positions)*2)
	for i, second := range positions {
		target := time.Duration(second)*time.Second + 500*time.Millisecond
		before := v.frames
		request := playback.BaselineNowNS()
		id := v.Seek(target)
		samples = append(samples, measure(timelineSeekSample{Mode: "isolated"}, request, id, before, target))

		second = positions[(i+3)%len(positions)]
		target = time.Duration(second)*time.Second + 500*time.Millisecond
		start := time.Second
		if second < 20 {
			start = 37 * time.Second
		}
		h.input = func() { mouse(start, &click) }
		h.wait(func() bool { return v.timeline.dragging })
		for i := 1; i <= 3; i++ {
			preview := start + (target-start)*time.Duration(i)/5
			h.input = func() { mouse(preview, nil) }
			h.step()
		}
		oldID := v.seekFinish
		var released uint64
		var pending bool
		h.input = func() {
			if released == 0 {
				released = playback.BaselineNowNS()
				pending = v.player.Moving()
			}
			mouse(target, &release)
		}
		h.wait(func() bool { return !v.timeline.dragging })
		h.input = nil
		if v.seekFinish <= oldID {
			t.Fatal("release did not request a new exact seek")
		}
		samples = append(samples, measure(timelineSeekSample{Mode: "scrub-release", PreviewPending: pending},
			released, v.seekFinish, v.frames, v.seekTarget))
	}
	data, err := json.MarshalIndent(samples, "", "  ")
	if err == nil {
		err = os.WriteFile(output, data, 0600)
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"isolated", "scrub-release"} {
		var queue, start, restart, present []float64
		pending := 0
		for _, sample := range samples {
			if sample.Mode != mode {
				continue
			}
			if sample.PreviewPending {
				pending++
			}
			queue = append(queue, sample.QueueMS)
			start = append(start, sample.StartMS)
			restart = append(restart, sample.StartToRestartMS)
			if sample.PresentMS != nil {
				present = append(present, *sample.PresentMS)
			}
		}
		p95 := func(values []float64) float64 {
			slices.Sort(values)
			return values[(95*len(values)+99)/100-1]
		}
		t.Logf("%s n=%d preview pending=%d p95 ms: request→send %.2f, send→seek event %.2f, seek event→restart %.2f",
			mode, len(queue), pending, p95(queue), p95(start), p95(restart))
		if len(present) != 0 {
			t.Logf("%s marked Present n=%d request→Present p95 %.2f ms", mode, len(present), p95(present))
		}
	}
	t.Logf("recorded %d timeline seek samples, decoder=%s", len(samples), v.state.Decoder)
}
