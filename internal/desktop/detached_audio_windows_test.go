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
	"video-editor/internal/playback"
	"video-editor/internal/reencode"
)

func TestSourceAudioDetachment(t *testing.T) {
	tools := mediatools.Paths{FFmpeg: os.Getenv("VIDEO_EDITOR_FFMPEG_PATH"), FFprobe: os.Getenv("VIDEO_EDITOR_FFPROBE_PATH")}
	if tools.FFmpeg == "" || tools.FFprobe == "" || os.Getenv("VIDEO_EDITOR_MPV_DLL") == "" {
		t.Skip("set native media tool paths")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	dir := t.TempDir()
	source, output, project, capture := filepath.Join(dir, "source.mkv"), filepath.Join(dir, "export.mkv"), filepath.Join(dir, "detached.veproj"), filepath.Join(dir, "preview.wav")
	writeTimelineAudioFixture(t, ctx, tools.FFmpeg, source)
	if !t.Run("editor and export", func(t *testing.T) {
		h := newPreviewHarness(t, source)
		v := h.v
		v.project.startPaused = true
		h.wait(func() bool {
			return v.controlsAvailable() && v.selection.rangeValue.ready() && len(v.timeline.audioTracks) == 2 && v.state.DefaultAudioStream == 1
		})
		v.segments.list.SetAudioGainDB(-1, 2, -9)
		v.encoding.audioGeneration = v.Source().Generation
		v.encoding.excludedAudio = map[int]bool{2: true}
		before := v.state.Position
		v.detachSourceAudio(-1, 2)
		if len(v.importedAudio.clips) != 1 || !v.segments.list.AudioDetached(-1, 2) || v.importedAudio.clips[0].Stream != 2 || v.importedAudio.clips[0].GainDB != -9 {
			t.Fatalf("wrong detachment: %+v", v.importedAudio.clips)
		}
		if !v.encoding.excludedImportedAudio[v.importedAudio.clips[0].Track] {
			t.Fatal("detachment re-enabled excluded source audio")
		}
		v.undoSegments(false)
		if v.segments.list.HasDetachedAudio() || len(v.importedAudio.clips) != 0 || v.state.Position != before {
			t.Fatal("undo did not restore the source link at the same frame")
		}
		v.undoSegments(true)
		if !v.segments.list.AudioDetached(-1, 2) {
			t.Fatal("redo did not restore detachment")
		}
		v.toggleEditorPlayback()
		h.wait(func() bool {
			return len(v.importedAudio.tracks) == 1 && v.importedAudio.tracks[0].hasEdit && v.importedAudio.tracks[0].muted
		})
		v.timeline.audioMonitor = monitorAllAudio
		h.wait(func() bool {
			track := &v.importedAudio.tracks[0]
			return !track.muted && math.Abs(track.monitorGain+20*math.Log10(2)) < .000001 && track.player.Snapshot().AudioEdit == track.audioRequest
		})
		if v.importedAudio.previewError != "" {
			t.Fatal(v.importedAudio.previewError)
		}
		v.toggleEditorPlayback()
		h.wait(func() bool { return v.state.Paused })
		clip := v.importedAudio.clips[0]
		clip.Offset, clip.SourceStart, clip.SourceEnd = 250*time.Millisecond, 500*time.Millisecond, 2*time.Second
		if !v.updateImportedClip(clip) {
			t.Fatal("detached audio could not move or trim")
		}
		v.encoding.initialize()
		v.encoding.excludedAudio, v.encoding.excludedImportedAudio = nil, nil
		v.encoding.profile.AudioEncoder, v.encoding.profile.Speed = "pcm_s16le", "ultrafast"
		v.cuts.format = domain.MKV
		r, err := v.encodeRequest(true)
		if err != nil || len(r.AudioStreams) != 1 || r.AudioStreams[0] != 1 || len(r.ExternalAudio) != 1 || r.ExternalAudio[0].Stream != 2 {
			t.Fatalf("source audio was lost or duplicated: %+v, %v", r, err)
		}
		plan, err := reencode.Prepare(ctx, tools, r, v.encoding.profile, reencode.Resources{BufferedFrames: 128, Threads: 2})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := reencode.Export(ctx, plan, output, nil); err != nil {
			t.Fatal(err)
		}
		game := decodeTimelineStereo(t, ctx, tools.FFmpeg, output, "0:a:0")
		mic := decodeTimelineStereo(t, ctx, tools.FFmpeg, output, "0:a:1")
		if peak := timelineStereoPeak(t, game, 0, 0); math.Abs(float64(peak)-.3*32768) > 5 {
			t.Fatalf("game changed level: %d", peak)
		}
		want := .4 * 32768 * math.Pow(10, -9.0/20)
		if peak := timelineStereoPeak(t, mic, 0, 1); math.Abs(float64(peak)-want) > 5 {
			t.Fatalf("microphone gain changed: %d, want %.0f", peak, want)
		}
		if timelineStereoPeak(t, mic, 0, 0) != 0 || timelineStereoPeak(t, mic, 2, 1) != 0 {
			t.Fatal("detached track contains the other stream or audio outside its range")
		}
		mix := domain.AudioOutput{Mix: true, SampleRate: 44100, Layout: "mono", Average: true}
		v.encoding.audioOutput = mix
		v.encoding.excludedImportedAudio = map[uint64]bool{clip.Track: true}
		r, err = v.encodeRequest(true)
		if err != nil || r.Settings.Audio != mix || len(r.ExternalAudio) != 0 || len(r.AudioStreams) != 1 || r.AudioStreams[0] != 1 || !v.copyBlockedByAudioEdits(true) {
			t.Fatalf("audio output selection changed: %+v, %v", r, err)
		}
		v.saveProject(project)
		h.wait(func() bool { return v.project.task == nil && v.project.path == project })
		v.openProject(project, "", nil)
		h.wait(func() bool { return v.controlsAvailable() && v.project.task == nil && len(v.importedAudio.clips) == 1 })
		if v.importedAudio.clips[0] != clip || !v.segments.list.AudioDetached(-1, 2) {
			t.Fatal("project lost the detached source stream or its edits")
		}
		if v.encoding.audioOutput != mix || !v.encoding.excludedImportedAudio[clip.Track] {
			t.Fatal("project lost audio output settings or track selection")
		}
	}) {
		return
	}
	t.Run("selected stream PCM capture", func(t *testing.T) {
		t.Setenv("VIDEO_EDITOR_TEST_AUDIO_ONLY_PCM", capture)
		p := playback.New(playback.Options{MediaPath: source, LibraryPath: os.Getenv("VIDEO_EDITOR_MPV_DLL"), AudioOnly: true, AudioStream: 2})
		stop := func() {
			p.Shutdown()
			select {
			case <-p.Done():
			case <-time.After(5 * time.Second):
				t.Fatal("audio player did not shut down")
			}
		}
		t.Cleanup(stop)
		p.Start()
		wait := func(ready func(playback.State) bool) {
			t.Helper()
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				s := p.Snapshot()
				if s.Error != "" || s.AudioError != "" {
					t.Fatalf("audio player: %+v", s)
				}
				if ready(s) {
					return
				}
				time.Sleep(5 * time.Millisecond)
			}
			t.Fatalf("audio player did not settle: %+v", p.Snapshot())
		}
		wait(func(s playback.State) bool { return s.Loaded })
		request := p.SetAudioEdit(playback.AudioEdit{Monitor: -1, MonitorGainDB: -20 * math.Log10(2), Tracks: []playback.AudioTrackEdit{{Stream: 2, GainDB: -9}}})
		wait(func(s playback.State) bool { return s.AudioEdit == request })
		move := p.PlayRange(0, time.Second)
		if move == 0 {
			t.Fatal("audio range rejected")
		}
		wait(func(s playback.State) bool {
			return s.CompletedMove >= move && !s.Moving && s.Paused && s.Position == time.Second
		})
		stop()
		data := decodeTimelineStereo(t, ctx, tools.FFmpeg, capture, "0:a:0")
		want := .2 * 32768 * math.Pow(10, -9.0/20)
		if peak := timelineStereoPeak(t, data, 0, 1); math.Abs(float64(peak)-want) > 5 || timelineStereoPeak(t, data, 0, 0) != 0 {
			t.Fatalf("selected stream or preview mix level changed: %d, want %.0f", peak, want)
		}
	})
}
