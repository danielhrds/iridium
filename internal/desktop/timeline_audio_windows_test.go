//go:build native_smoke

package desktop

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/waveform"
)

func TestTimelineEmbeddedAudioTracks(t *testing.T) {
	ffmpeg := os.Getenv("VIDEO_EDITOR_FFMPEG_PATH")
	if ffmpeg == "" {
		t.Skip("set VIDEO_EDITOR_FFMPEG_PATH")
	}
	video := filepath.Join(t.TempDir(), "separate-audio.mkv")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, ffmpeg, "-v", "error", "-nostdin",
		"-f", "lavfi", "-i", "color=size=160x96:rate=30",
		"-f", "lavfi", "-i", "aevalsrc=0.7*between(t\\,1\\,2)+0.004*sin(2*PI*440*t)*between(t\\,3\\,4):s=48000",
		"-itsoffset", "3", "-f", "lavfi", "-i", "aevalsrc=-0.35:s=48000:d=1",
		"-f", "lavfi", "-i", "anullsrc=r=48000:cl=stereo",
		"-map", "0:v", "-map", "1:a", "-map", "2:a", "-map", "3:a",
		"-c:v", "libx264", "-c:a", "pcm_s16le", "-metadata:s:a:0", "title=Game",
		"-metadata:s:a:1", "title=Microphone", "-t", "6", video)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("FFmpeg: %v; %s", err, output)
	}
	silent := silentTransportVideo(t, video)
	h := newPreviewHarness(t, video)
	h.editor = true
	smokeWindow(0, 1100, 900)
	v := h.v
	u := &v.timeline
	h.wait(func() bool { return v.controlsAvailable() && v.selection.rangeValue.ready() && len(u.audioTracks) == 3 })
	v.player.SetPaused(true)
	h.wait(func() bool { return v.state.Paused })
	for index, label := range []string{"A1  Game", "A2  Microphone", "A3  Audio #3"} {
		if got := u.audioTracks[index]; got.label != label || got.stream != index+1 {
			t.Fatalf("row %d = %+v, want %q for stream #%d", index, got, label, index+1)
		}
	}
	for _, bounds := range [][2]time.Duration{{3 * time.Second, 4 * time.Second}, {time.Second, 2 * time.Second}} {
		if err := v.segments.list.Add(bounds[0], bounds[1], v.selection.rangeValue.duration); err != nil {
			t.Fatal(err)
		}
	}
	v.loadSegment(1)
	var frame, audioTop, x1, firstClip, secondClip float32
	h.afterDraw = func() {
		frame = imgui.FrameHeight()
		audioTop = u.rulerMax.Y + 5*frame
		x1 = u.rulerMin.X
		x2 := u.rulerMax.X
		seam := (x1 + x2) / 2
		firstClip, secondClip = (x1+seam)/2, (seam+x2)/2
		for row := range u.audioTracks {
			y := int(audioTop + (float32(row)+1)*1.5*frame - 4)
			left, right := smokePixel(int(firstClip), y), smokePixel(int(secondClip), y)
			gap := smokePixel(int(seam), y)
			if left == 0 || left != right || left == gap {
				t.Fatalf("audio row %d did not follow the two clip bounds: left=%#x, seam=%#x, right=%#x", row, left, gap, right)
			}
		}
	}
	h.step()
	h.afterDraw = nil
	before := v.segments.list.Ranges()
	mouse := newTimelineTestMouse(h)
	mouse.position = imgui.Vec2{X: firstClip, Y: audioTop + .75*frame}
	h.step()
	mouse.down = true
	h.step()
	if !u.focused || !imgui.IsMouseDown(imgui.MouseButtonLeft) {
		t.Fatal("audio row did not receive the click")
	}
	mouse.down = false
	h.step()
	if v.segments.selected != 1 || !slices.Equal(before, v.segments.list.Ranges()) || u.trimDrag.edge != selectionNone {
		t.Fatal("clicking an audio row acted on the video track")
	}
	w := &v.waveforms
	h.wait(func() bool { return len(w.cache) == 3 && len(w.columns) > 0 })
	const early, late = 1500 * time.Millisecond, 3500 * time.Millisecond
	for _, test := range []struct {
		stream int
		at     time.Duration
		want   waveform.Peak
	}{
		{1, early, waveform.Peak{High: 22938}},
		{1, late, waveform.Peak{Low: -131, High: 131}},
		{2, early, waveform.Peak{}},
		{2, late, waveform.Peak{Low: -11469}},
		{3, late, waveform.Peak{}},
	} {
		peak, ok := w.peak(test.stream, test.at, test.at+time.Millisecond)
		if !ok || peak != test.want {
			t.Fatalf("stream #%d at %s: peak=%+v, available=%t, want %+v", test.stream, test.at, peak, ok, test.want)
		}
	}
	h.afterDraw = func() {
		center := audioTop + .75*frame
		halfHeight := .75*frame - 4
		quietX, loudX := int(firstClip), int(secondClip)
		near, far := int(center-.22*halfHeight), int(center-.65*halfHeight)
		quietPeak, quietBackground := smokePixel(quietX, near), smokePixel(quietX, far)
		loudPeak := smokePixel(loudX, far)
		if quietPeak == quietBackground || loudPeak != quietPeak {
			t.Fatalf("quiet and loud peaks did not draw at distinct heights: quiet=%#x, background=%#x, loud=%#x", quietPeak, quietBackground, loudPeak)
		}
		silentY := near + int(3*frame)
		if silent := smokePixel(quietX, silentY); silent != quietBackground {
			t.Fatalf("silent track drew a peak: got %#x, background %#x", silent, quietBackground)
		}
	}
	h.step()
	h.afterDraw = nil
	requests, revision := &w.wanted[0], w.dataRevision
	fit := u.viewport
	u.viewport.setZoom(8, 0, u.index.Duration())
	h.step()
	u.viewport = fit
	h.step()
	if !v.segments.list.Move(0, 1) {
		t.Fatal("could not reorder clips")
	}
	h.step()
	if len(w.wanted) != 3 || &w.wanted[0] != requests || w.dataRevision != revision {
		t.Fatal("zoom or reordering requested new waveform data for the same source tiles")
	}
	mouse.position = imgui.Vec2{X: x1 - 10, Y: audioTop + .75*frame}
	h.step()
	mouse.down = true
	h.step()
	mouse.down = false
	h.step()
	if !v.segments.list.TrackMuted(1) || v.segments.list.TrackMuted(2) {
		t.Fatal("the row mute affected the wrong track")
	}
	mouse.position.X = secondClip
	h.step()
	pointer := h.input
	h.input = func() {
		pointer()
		imgui.CurrentIO().AddMouseButtonEvent(int32(imgui.MouseButtonRight), true)
	}
	h.step()
	if u.audioMenu.clip != 1 || u.audioMenu.stream != 1 || u.audioMenu.source != u.audioGeneration {
		t.Fatalf("audio clip menu selected the wrong item: %+v", u.audioMenu)
	}
	h.input = nil
	imgui.CurrentIO().AddMouseButtonEvent(int32(imgui.MouseButtonRight), false)
	v.Open(silent)
	h.wait(func() bool {
		return v.controlsAvailable() && u.audioGeneration == v.Source().Generation && len(u.audioTracks) == 0 && len(w.cache) == 0
	})
}
