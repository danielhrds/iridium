//go:build native_smoke

package desktop

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/domain"
)

func TestImportedAudioPreviewAndProject(t *testing.T) {
	ffmpeg := os.Getenv("VIDEO_EDITOR_FFMPEG_PATH")
	if ffmpeg == "" || os.Getenv("VIDEO_EDITOR_FFPROBE_PATH") == "" {
		t.Skip("set native media tool paths")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	dir := t.TempDir()
	video, audio := filepath.Join(dir, "video.mp4"), filepath.Join(dir, "faixa de áudio.wav")
	project := filepath.Join(dir, "audio.veproj")
	for _, fixture := range [][]string{
		{"-f", "lavfi", "-i", "color=white:size=160x96:rate=30", "-t", "1.2", "-c:v", "libx264", video},
		{"-f", "lavfi", "-i", `aevalsrc=if(lt(t\,0.25)\,0\,0.4)*sin(2*PI*440*t):s=48000`, "-t", "2.5", "-c:a", "pcm_s16le", audio},
	} {
		if output, err := exec.CommandContext(ctx, ffmpeg, append([]string{"-v", "error", "-nostdin"}, fixture...)...).CombinedOutput(); err != nil {
			t.Fatalf("fixture: %v; %s", err, output)
		}
	}
	h := newPreviewHarness(t, video)
	h.capture = true
	v := h.v
	v.project.startPaused = true
	h.wait(func() bool { return v.controlsAvailable() && v.selection.rangeValue.ready() && v.state.Paused })
	v.inspectImportedAudio(audio)
	h.wait(func() bool { return v.importedAudio.draft != nil })
	draft := *v.importedAudio.draft
	draft.Offset = -250 * time.Millisecond
	h.editor, h.capture = true, false
	h.step()
	h.step()
	if popup := imgui.InternalFindWindowByName("Place imported audio"); popup.CData == nil || popup.Size().X < imgui.FrameHeight()*20 {
		t.Fatal("audio placement dialog collapsed below its time field width")
	}
	io := imgui.CurrentIO()
	io.AddInputCharactersUTF8("-00:00:00.250")
	h.step()
	io.AddKeyEvent(imgui.KeyEnter, true)
	h.step()
	io.AddKeyEvent(imgui.KeyEnter, false)
	if len(v.importedAudio.clips) != 1 || v.importedAudio.clips[0].Offset != draft.Offset || v.importedAudio.clips[0].Path != draft.Path {
		t.Fatalf("placement dialog did not import the signed position: offset=%q error=%q", v.importedAudio.offset, v.importedAudio.errorText)
	}
	draft = v.importedAudio.clips[0]
	h.editor, h.capture = false, true
	h.wait(func() bool {
		clip := &v.importedAudio.tracks[0]
		return clip.player != nil && clip.player.Snapshot().Loaded
	})
	if v.timelineDuration() != 2250*time.Millisecond || !v.copyBlockedByAudioEdits(true) || h.pixel&0xffffff < 0xf0f0f0 {
		t.Fatalf("unexpected timeline or initial frame: duration=%s pixel=%#x", v.timelineDuration(), h.pixel)
	}
	v.toggleEditorPlayback()
	h.wait(func() bool {
		position, _ := v.editorTimelinePosition()
		return v.inAudioTail() && position >= 1550*time.Millisecond && h.pixel&0xffffff == 0
	})
	clip := &v.importedAudio.tracks[0]
	s := clip.player.Snapshot()
	if s.Paused || !s.HasPosition || s.Position < 1650*time.Millisecond || s.Position > 1950*time.Millisecond {
		t.Fatalf("imported audio did not continue on the tail: %+v", s)
	}
	v.toggleEditorPlayback()
	paused, _ := v.editorTimelinePosition()
	h.wait(func() bool { return clip.player.Snapshot().Paused })
	if position, _ := v.editorTimelinePosition(); position != paused || h.pixel&0xffffff != 0 {
		t.Fatal("pause changed the black preview or timeline position")
	}
	v.seekTimelineAt(2*time.Second, false)
	v.toggleEditorPlayback()
	h.wait(func() bool {
		return !v.importedAudio.tail.playing() && v.importedAudio.tail.position == 2250*time.Millisecond
	})
	v.seekTimelineAt(500*time.Millisecond, false)
	h.wait(func() bool { return !v.inAudioTail() && !v.player.Moving() && h.pixel&0xffffff >= 0xf0f0f0 })
	v.saveProject(project)
	h.wait(func() bool { return v.project.path == project && v.project.task == nil })
	v.openProject(project, "", nil)
	h.wait(func() bool { return v.controlsAvailable() && v.project.task == nil && len(v.importedAudio.clips) == 1 })
	if restored := v.importedAudio.clips[0]; restored != draft || v.timelineDuration() != 2250*time.Millisecond {
		t.Fatalf("wrong restored audio: %+v", restored)
	}
	testImportedAudioEditing(t, h, filepath.Join(dir, "edited.veproj"))
}

func testImportedAudioEditing(t *testing.T, h *transportHarness, project string) {
	t.Helper()
	v := h.v
	v.seekTimelineAt(time.Second, false)
	h.wait(func() bool { return !v.player.Moving() && !v.state.Seeking && v.state.Position == time.Second })
	h.editor, h.capture = true, false
	h.step()
	h.step()
	mouse := newTimelineTestMouse(h)
	x := func(at time.Duration) float32 {
		return v.timeline.rulerMin.X + float32(float64(at)/float64(v.timeline.viewport.span(v.timelineDuration())))*(v.timeline.rulerMax.X-v.timeline.rulerMin.X)
	}
	y := v.timeline.rulerMax.Y + imgui.FrameHeight()*5.75
	drag := func(from, to time.Duration) {
		t.Helper()
		mouse.position = imgui.Vec2{X: x(from), Y: y}
		h.step()
		mouse.down = true
		h.step()
		mouse.position.X = x(to)
		h.step()
		mouse.down = false
		h.step()
	}
	tap := func(key imgui.Key) {
		io := imgui.CurrentIO()
		io.AddKeyEvent(key, true)
		h.step()
		io.AddKeyEvent(key, false)
		h.step()
	}
	drag(1500*time.Millisecond, 1500*time.Millisecond)
	decoder := v.importedAudio.tracks[0].player
	tap(imgui.KeyS)
	if len(v.importedAudio.clips) != 2 || len(v.importedAudio.tracks) != 1 || len(v.importedAudio.tracks[0].spans) != 1 || v.importedAudio.tracks[0].player != decoder {
		t.Fatal("split did not retain one audio track and decoder")
	}
	right := v.importedAudio.selected
	drag(1500*time.Millisecond, 1700*time.Millisecond)
	clip, _ := v.segments.list.ImportedClip(right)
	if absTime(clip.Offset-1200*time.Millisecond) > 20*time.Millisecond {
		t.Fatalf("move failed: %+v", clip)
	}
	oldEnd := clip.End()
	drag(oldEnd-2*time.Millisecond, oldEnd-202*time.Millisecond)
	clip, _ = v.segments.list.ImportedClip(right)
	if absTime(clip.End()-(oldEnd-200*time.Millisecond)) > 20*time.Millisecond {
		t.Fatalf("out trim failed: %+v", clip)
	}
	v.undoSegments(false)
	v.undoSegments(false)
	clip, _ = v.segments.list.ImportedClip(right)
	if clip.Offset != time.Second || clip.Out() != 2500*time.Millisecond || v.state.Position != time.Second {
		t.Fatal("audio undo changed the playhead or failed to restore trim/move")
	}
	clip.Muted, clip.GainDB = true, -6
	if !v.updateImportedClip(clip) {
		t.Fatal("mute/gain edit rejected")
	}
	v.toggleEditorPlayback()
	h.wait(func() bool {
		track := &v.importedAudio.tracks[0]
		return track.muted && track.gain == -6 && track.player.Snapshot().AudioEdit == track.audioRequest
	})
	if v.importedAudio.previewError != "" {
		t.Fatal(v.importedAudio.previewError)
	}
	v.player.SetPaused(true)
	h.wait(func() bool { return v.state.Paused })
	v.encoding.initialize()
	r, err := v.encodeRequest(true)
	if err != nil || len(r.ExternalAudio) != 2 || len(domain.GroupAudioSlices(r.ExternalAudio)) != 1 {
		t.Fatalf("fragment export mapping: %+v, %v", r.ExternalAudio, err)
	}
	v.saveProject(project)
	h.wait(func() bool { return v.project.task == nil && v.project.path == project })
	v.openProject(project, "", nil)
	h.wait(func() bool { return v.controlsAvailable() && v.project.task == nil && len(v.importedAudio.clips) == 2 })
	if restored, found := v.segments.list.ImportedClip(right); !found || restored != clip {
		t.Fatalf("project lost audio edits: %+v", restored)
	}
	h.step()
	h.step()
	drag(1500*time.Millisecond, 1500*time.Millisecond)
	tap(imgui.KeyBackspace)
	if len(v.importedAudio.clips) != 1 {
		t.Fatal("Backspace did not remove the selected audio")
	}
	v.undoSegments(false)
	if restored, found := v.segments.list.ImportedClip(right); !found || restored != clip {
		t.Fatal("undo did not restore the deleted audio")
	}
}
