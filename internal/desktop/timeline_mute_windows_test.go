//go:build native_smoke

package desktop

import (
	"context"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/mediatools"
	"video-editor/internal/reencode"
)

func TestTimelineAudioMutePreviewAndExport(t *testing.T) {
	tools := mediatools.Paths{FFmpeg: os.Getenv("VIDEO_EDITOR_FFMPEG_PATH"), FFprobe: os.Getenv("VIDEO_EDITOR_FFPROBE_PATH")}
	if tools.FFmpeg == "" || tools.FFprobe == "" || os.Getenv("VIDEO_EDITOR_MPV_DLL") == "" {
		t.Skip("set native media tool paths")
	}
	dir := t.TempDir()
	source := filepath.Join(dir, "game-and-mic.mkv")
	singleSource := filepath.Join(dir, "game-only.mkv")
	capture := filepath.Join(dir, "monitor.wav")
	trackCapture := filepath.Join(dir, "track-muted.wav")
	unmutedCapture := filepath.Join(dir, "track-unmuted.wav")
	export := filepath.Join(dir, "export.mkv")
	trackExport := filepath.Join(dir, "track-muted.mkv")
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	writeTimelineAudioFixture(t, ctx, tools.FFmpeg, source)
	command := exec.CommandContext(ctx, tools.FFmpeg, "-v", "error", "-nostdin",
		"-i", source, "-map", "0:v", "-map", "0:a:0", "-c", "copy", singleSource)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("single-track fixture: %v; %s", err, output)
	}
	if !t.Run("editor", func(t *testing.T) {
		t.Setenv("VIDEO_EDITOR_TEST_AUDIO_PCM", capture)
		h := newPreviewHarness(t, source)
		v := h.v
		v.project.startPaused = true
		h.wait(func() bool {
			return v.controlsAvailable() && v.selection.rangeValue.ready() && len(v.timeline.audioTracks) == 2
		})
		if !v.timeline.audioAligned {
			t.Fatal("the fixture's synchronized tracks were not eligible for preview mixing")
		}
		for _, index := range []int{2, 0, 1} {
			start := time.Duration(index) * time.Second
			if err := v.segments.list.Add(start, start+time.Second, v.selection.rangeValue.duration); err != nil {
				t.Fatal(err)
			}
		}
		v.timeline.audioMonitor = monitorAllAudio
		v.toggleTimelineAudioMute(1, 2)
		h.wait(func() bool { return v.state.AudioEdit != 0 })
		if v.state.AudioError != "" {
			t.Fatal(v.state.AudioError)
		}
		v.segments.selected = 1
		if !v.copyBlockedByAudioEdits(true) || !v.copyBlockedByAudioEdits(false) {
			t.Fatal("stream copy accepted an audio mute")
		}
		v.segments.selected = 0
		if v.copyBlockedByAudioEdits(false) {
			t.Fatal("stream copy rejected an unaffected clip")
		}
		h.move(v.Seek(2*time.Second), v.frames)
		v.toggleEditorPlayback()
		h.wait(func() bool { return v.sequence.ended })
		v.encoding.initialize()
		v.encoding.profile.AudioEncoder = "pcm_s16le"
		v.encoding.profile.Speed = "ultrafast"
		v.cuts.format = domain.MKV
		for _, destination := range []string{export, trackExport} {
			request, err := v.encodeRequest(true)
			if err != nil {
				t.Fatal(err)
			}
			plan, err := reencode.Prepare(ctx, tools, request, v.encoding.profile, reencode.Resources{BufferedFrames: 128, Threads: 2})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := reencode.Export(ctx, plan, destination, nil); err != nil {
				t.Fatal(err)
			}
			if destination == export && !v.segments.list.ToggleAudioMute(-1, 1) {
				t.Fatal("whole-track mute was rejected")
			}
		}
	}) {
		return
	}
	if !t.Run("whole track preview", func(t *testing.T) {
		t.Setenv("VIDEO_EDITOR_TEST_AUDIO_PCM", trackCapture)
		h := newPreviewHarness(t, source)
		v := h.v
		v.project.startPaused = true
		h.wait(func() bool {
			return v.controlsAvailable() && v.selection.rangeValue.ready() && len(v.timeline.audioTracks) == 2
		})
		h.move(v.Seek(1500*time.Millisecond), v.frames)
		v.timeline.audioMonitor = monitorAllAudio
		v.toggleTimelineAudioMute(-1, 2)
		h.wait(func() bool {
			return v.state.AudioEdit != 0 && !v.player.Moving() && !v.state.Seeking && v.state.Position == 1500*time.Millisecond
		})
		if v.state.AudioError != "" {
			t.Fatal(v.state.AudioError)
		}
		id := v.player.PlayRange(0, time.Second)
		h.wait(func() bool { return v.state.CompletedMove >= id && v.state.EOF && v.state.Paused })
	}) {
		return
	}
	if !t.Run("unmute default track", func(t *testing.T) {
		t.Setenv("VIDEO_EDITOR_TEST_AUDIO_PCM", unmutedCapture)
		h := newPreviewHarness(t, singleSource)
		v := h.v
		v.project.startPaused = true
		h.wait(func() bool {
			return v.controlsAvailable() && v.selection.rangeValue.ready() && len(v.timeline.audioTracks) == 1
		})
		id := v.player.PlayRange(0, 3*time.Second)
		h.wait(func() bool {
			return v.state.CompletedMove == id && !v.state.Paused && v.state.Position >= 250*time.Millisecond
		})
		for _, change := range []struct {
			label string
			at    time.Duration
		}{{"mute", 250 * time.Millisecond}, {"unmute", 1700 * time.Millisecond}} {
			h.wait(func() bool { return v.state.Position >= change.at })
			start := time.Now()
			v.toggleTimelineAudioMute(-1, 1)
			request := v.timeline.audioRequest
			h.wait(func() bool { return v.state.AudioEdit == request })
			if v.state.AudioError != "" {
				t.Fatal(v.state.AudioError)
			}
			if v.player.Moving() || v.state.Seeking || v.state.CompletedMove != id || v.state.Paused {
				t.Fatalf("%s interrupted preview: %+v", change.label, v.state)
			}
			t.Logf("%s applied during playback in %s", change.label, time.Since(start))
		}
		h.wait(func() bool { return v.state.EOF && v.state.Paused })
		if v.state.CompletedMove != id {
			t.Fatal("audio toggle caused a delayed seek")
		}
	}) {
		return
	}
	decode := func(path, stream string) []byte {
		return decodeTimelineStereo(t, ctx, tools.FFmpeg, path, stream)
	}
	peak := func(data []byte, second, channel int) int {
		return timelineStereoPeak(t, data, second, channel)
	}
	preview := decode(capture, "0:a:0")
	trackPreview := decode(trackCapture, "0:a:0")
	unmutedPreview := decode(unmutedCapture, "0:a:0")
	game, mic := decode(export, "0:a:0"), decode(export, "0:a:1")
	mutedGame, unchangedMic := decode(trackExport, "0:a:0"), decode(trackExport, "0:a:1")
	previewGame := peak(preview, 0, 0)
	if peak(unmutedPreview, 1, 0) > 50 || peak(unmutedPreview, 2, 0) < 8000 || peak(unmutedPreview, 2, 1) > 50 {
		t.Fatal("muting or unmuting did not preserve the original default audio track")
	}
	if previewGame < 3000 || peak(trackPreview, 0, 0) != previewGame || peak(trackPreview, 0, 1) > 50 {
		t.Fatal("whole-track mute did not isolate the microphone in preview")
	}
	for segment := range 3 {
		if peak(preview, segment, 0) != previewGame || peak(game, segment, 0) < 8000 {
			t.Fatalf("game audio was attenuated unexpectedly in segment %d", segment)
		}
		previewMic, exportedMic := peak(preview, segment, 1), peak(mic, segment, 1)
		if peak(mutedGame, segment, 0) != 0 || peak(unchangedMic, segment, 1) != exportedMic {
			t.Fatalf("whole-track mute affected another track in segment %d", segment)
		}
		if segment == 1 && (previewMic > 50 || exportedMic > 50) ||
			segment != 1 && (previewMic < 4000 || exportedMic < 10000) {
			t.Fatalf("mic in segment %d: preview peak=%d, export peak=%d", segment, previewMic, exportedMic)
		}
	}
}

func writeTimelineAudioFixture(t *testing.T, ctx context.Context, ffmpeg, path string) {
	t.Helper()
	command := exec.CommandContext(ctx, ffmpeg, "-v", "error", "-nostdin",
		"-f", "lavfi", "-i", "color=size=160x96:rate=30",
		"-f", "lavfi", "-i", "aevalsrc=0.3*sin(2*PI*440*t)|0:s=48000:c=stereo",
		"-f", "lavfi", "-i", "aevalsrc=0|0.4*sin(2*PI*880*t):s=48000:c=stereo",
		"-map", "0:v", "-map", "1:a", "-map", "2:a", "-c:v", "libx264", "-c:a", "pcm_s16le",
		"-t", "4", "-output_ts_offset", "7", path)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("fixture: %v; %s", err, output)
	}
}

func decodeTimelineStereo(t *testing.T, ctx context.Context, ffmpeg, path, stream string) []byte {
	t.Helper()
	cmd := exec.CommandContext(ctx, ffmpeg, "-v", "error", "-nostdin", "-i", path, "-map", stream,
		"-ar", "48000", "-ac", "2", "-f", "s16le", "pipe:1")
	data, err := cmd.Output()
	if err != nil {
		t.Fatalf("decode %s %s: %v", path, stream, err)
	}
	return data
}

func timelineStereoPeak(t *testing.T, data []byte, second, channel int) int {
	t.Helper()
	start, end := (second*48000+19200)*4, (second*48000+28800)*4
	if len(data) < end {
		t.Fatalf("decoded audio too short for segment %d: %d frames", second, len(data)/4)
	}
	var maximum int
	for at := start + channel*2; at < end; at += 4 {
		value := int(int16(binary.LittleEndian.Uint16(data[at:])))
		maximum = max(maximum, value, -value)
	}
	return maximum
}
