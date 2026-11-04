//go:build native_smoke

package desktop

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/mediatools"
	"video-editor/internal/reencode"
)

func TestTimelineAudioGainPreviewAndExport(t *testing.T) {
	tools := mediatools.Paths{FFmpeg: os.Getenv("VIDEO_EDITOR_FFMPEG_PATH"), FFprobe: os.Getenv("VIDEO_EDITOR_FFPROBE_PATH")}
	if tools.FFmpeg == "" || tools.FFprobe == "" || os.Getenv("VIDEO_EDITOR_MPV_DLL") == "" {
		t.Skip("set native media tool paths")
	}
	dir := t.TempDir()
	source := filepath.Join(dir, "tracks.mkv")
	capture := filepath.Join(dir, "preview.wav")
	export := filepath.Join(dir, "export.mkv")
	soloCapture := filepath.Join(dir, "solo.wav")
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	writeTimelineAudioFixture(t, ctx, tools.FFmpeg, source)
	if !t.Run("combined gains", func(t *testing.T) {
		t.Setenv("VIDEO_EDITOR_TEST_AUDIO_PCM", capture)
		h := newPreviewHarness(t, source)
		v := h.v
		v.project.startPaused = true
		h.wait(func() bool {
			return v.controlsAvailable() && v.selection.rangeValue.ready() && len(v.timeline.audioTracks) == 2
		})
		for _, second := range []time.Duration{2, 0, 1} {
			if err := v.segments.list.Add(second*time.Second, (second+1)*time.Second, v.selection.rangeValue.duration); err != nil {
				t.Fatal(err)
			}
		}
		v.timeline.audioMonitor = monitorAllAudio
		if !v.setTimelineAudioGain(-1, 2, -3) || !v.setTimelineAudioGain(1, 2, -6) || !v.setTimelineAudioGain(2, 2, 3) {
			t.Fatal("valid audio gains were rejected")
		}
		h.wait(func() bool { return v.state.AudioEdit == v.timeline.audioRequest && !v.player.Moving() })
		if v.state.AudioError != "" {
			t.Fatal(v.state.AudioError)
		}
		v.segments.selected = 1
		if !v.copyBlockedByAudioEdits(false) {
			t.Fatal("stream copy accepted a gain change")
		}
		v.segments.selected = 2
		if v.copyBlockedByAudioEdits(false) {
			t.Fatal("opposing gains blocked stream copy of an unchanged clip")
		}
		h.move(v.Seek(2*time.Second), v.frames)
		v.toggleEditorPlayback()
		h.wait(func() bool { return v.sequence.ended })
		v.encoding.initialize()
		v.encoding.profile.AudioEncoder = "pcm_s16le"
		v.encoding.profile.Speed = "ultrafast"
		v.cuts.format = domain.MKV
		request, err := v.encodeRequest(true)
		if err != nil {
			t.Fatal(err)
		}
		plan, err := reencode.Prepare(ctx, tools, request, v.encoding.profile, reencode.Resources{BufferedFrames: 128, Threads: 2})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := reencode.Export(ctx, plan, export, nil); err != nil {
			t.Fatal(err)
		}
	}) {
		return
	}
	if !t.Run("single track gain during playback", func(t *testing.T) {
		t.Setenv("VIDEO_EDITOR_TEST_AUDIO_PCM", soloCapture)
		h := newPreviewHarness(t, source)
		v := h.v
		v.project.startPaused = true
		h.wait(func() bool {
			return v.controlsAvailable() && v.selection.rangeValue.ready() && len(v.timeline.audioTracks) == 2
		})
		id := v.player.PlayRange(0, 3*time.Second)
		h.wait(func() bool {
			return v.state.CompletedMove == id && !v.state.Paused && v.state.Position >= 250*time.Millisecond
		})
		for _, gain := range []int{-6, -60} {
			if gain == -60 {
				h.wait(func() bool { return v.state.Position >= 1700*time.Millisecond })
			}
			if !v.setTimelineAudioGain(-1, 1, gain) {
				t.Fatalf("track gain %d dB was rejected", gain)
			}
			h.wait(func() bool { return v.state.AudioEdit == v.timeline.audioRequest })
			if v.state.AudioError != "" || v.player.Moving() || v.state.Seeking || v.state.CompletedMove != id || v.state.Paused {
				t.Fatalf("track gain %d dB interrupted preview: %+v", gain, v.state)
			}
		}
		h.wait(func() bool { return v.state.EOF && v.state.Paused })
	}) {
		return
	}
	preview := decodeTimelineStereo(t, ctx, tools.FFmpeg, capture, "0:a:0")
	game := decodeTimelineStereo(t, ctx, tools.FFmpeg, export, "0:a:0")
	mic := decodeTimelineStereo(t, ctx, tools.FFmpeg, export, "0:a:1")
	solo := decodeTimelineStereo(t, ctx, tools.FFmpeg, soloCapture, "0:a:0")
	assertGain := func(label string, data []byte, segment, channel int, amplitude float64, gain int) {
		t.Helper()
		want := amplitude * 32768 * math.Pow(10, float64(gain)/20)
		got := timelineStereoPeak(t, data, segment, channel)
		if math.Abs(float64(got)-want) > 5 {
			t.Fatalf("%s clip %d: peak=%d, want %.0f at %+d dB", label, segment+1, got, want, gain)
		}
	}
	for segment, gain := range []int{-3, -9, 0} {
		assertGain("preview game", preview, segment, 0, .15, 0)
		assertGain("preview mic", preview, segment, 1, .2, gain)
		assertGain("export game", game, segment, 0, .3, 0)
		assertGain("export mic", mic, segment, 1, .4, gain)
	}
	assertGain("single-track preview", solo, 1, 0, .3, -6)
	assertGain("single-track preview", solo, 2, 0, .3, -60)
}
