//go:build native_smoke

package desktop

import (
	"context"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"video-editor/internal/ffmpeg"
	"video-editor/internal/reencode"
	"video-editor/internal/testmedia"
	"video-editor/internal/videogeometry"
)

func TestPreviewSourceColorMatrix(t *testing.T) {
	executable := os.Getenv("VIDEO_EDITOR_FFMPEG_PATH")
	if executable == "" || os.Getenv("VIDEO_EDITOR_MPV_DLL") == "" {
		t.Skip("set FFmpeg and libmpv paths")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	w, err := ffmpeg.NewWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := w.Close(); err != nil {
			t.Error(err)
		}
	})
	for _, fixture := range testmedia.CreateYUVColorFixtures(t, ctx, w, executable) {
		t.Run(fixture.Name, func(t *testing.T) {
			h := newPreviewHarness(t, fixture.Path)
			v := h.v
			h.wait(func() bool { return v.ready && v.texture != nil })
			pixels, err := smokePixels(true, []image.Point{fixture.Size.Div(2)})
			if err != nil {
				t.Fatal(err)
			}
			pixel := pixels[0]
			rgb := [3]int{int(pixel & 255), int(pixel >> 8 & 255), int(pixel >> 16 & 255)}
			t.Logf("preview RGB=%v, want %v", rgb, fixture.RGB)
			for channel, value := range rgb {
				delta := value - fixture.RGB[channel]
				if delta < -3 || delta > 3 {
					t.Errorf("preview differs from the source matrix at channel %d", channel)
				}
			}
		})
	}
}

func TestSaveFramePNG(t *testing.T) {
	executable := os.Getenv("VIDEO_EDITOR_FFMPEG_PATH")
	if executable == "" {
		t.Skip("set FFmpeg path")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	w, err := ffmpeg.NewWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := w.Close(); err != nil {
			t.Error(err)
		}
	})
	source, err := w.Run(ctx, ffmpeg.Request{Executable: executable, Arguments: []string{"-f", "lavfi", "-i", "nullsrc=s=160x96:r=30,geq=lum='16+N*2':cb=128:cr=128", "-t", "3", "-c:v", "libx264", "-crf", "0", "-bf", "2", "-g", "30", "-threads", "2"}, OutputName: "identity.mp4"})
	if err != nil {
		t.Fatal(err)
	}
	h := newPreviewHarness(t, source.OutputPath)
	v := h.v
	h.wait(func() bool { return v.frameCaptureAvailable() && !v.Source().Loading && !v.state.Paused })
	v.requestFrameSave(false)
	h.wait(func() bool { return v.picker != nil })
	if !v.state.Paused || v.frame.request == nil || !v.picker.frame {
		t.Fatal("PNG capture did not pause and snapshot the source frame")
	}
	v.cancelPicker()
	h.wait(func() bool { v.pickFile(); return v.picker == nil })
	if v.frame.request != nil {
		t.Fatal("cancelled PNG dialog retained its request")
	}
	h.capture = true
	for _, move := range []func() uint64{func() uint64 { return v.Seek(430 * time.Millisecond) }, func() uint64 { return v.Step(1) }, func() uint64 { return v.Step(-1) }} {
		h.move(move(), v.frames)
		h.step()
		pixel := h.pixel & 255
		v.frame.generation = v.Source().Generation
		r, err := v.captureFrameRequest()
		if err != nil {
			t.Fatal(err)
		}
		v.frame.request = &r
		path := filepath.Join(t.TempDir(), "frame.png")
		v.finishFramePicker(1, path, "")
		h.wait(func() bool { return v.frame.task == nil })
		if !strings.HasPrefix(v.frame.status, "PNG saved:") {
			t.Fatal(v.frame.status)
		}
		file, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(file)
		file.Close()
		if err != nil {
			t.Fatal(err)
		}
		red, _, _, _ := img.At(80, 48).RGBA()
		if img.Bounds() != image.Rect(0, 0, 160, 96) || math.Abs(float64(red>>8)-float64(pixel)) > 3 {
			t.Fatalf("saved PNG differs from the displayed frame: PNG=%d preview=%d position=%s", red>>8, pixel, v.state.Position)
		}
	}
	v.encoding.initialize()
	v.encoding.profile.Resolution = reencode.Resolution{Width: 100, Height: 82}
	v.encoding.profile.ScaleMode = videogeometry.Fill
	v.crop.area = cropRect{17, 13, 140, 87}
	v.crop.applied, v.crop.turns, v.crop.flipH = true, 1, true
	v.frame.withEdits = true
	r, err := v.captureFrameRequest()
	if err != nil {
		t.Fatal(err)
	}
	v.frame.request = &r
	v.crop.area = fullCrop(160, 96)
	v.encoding.profile.Resolution = reencode.Resolution{Width: 1280, Height: 720}
	path := filepath.Join(t.TempDir(), "edited.png")
	v.finishFramePicker(1, path, "")
	h.wait(func() bool { return v.frame.task == nil })
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(v.frame.status, err)
	}
	config, err := png.DecodeConfig(file)
	file.Close()
	if err != nil || config.Width != 100 || config.Height != 82 {
		t.Fatal("PNG did not retain its immutable image settings")
	}
	if err := v.segments.list.Add(1100*time.Millisecond, 1400*time.Millisecond, 3*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := v.segments.list.Add(200*time.Millisecond, 600*time.Millisecond, 3*time.Second); err != nil {
		t.Fatal(err)
	}
	v.frame.withEdits = false
	v.encoding.profile.Resolution = reencode.Resolution{}
	v.crop.applied, v.crop.turns, v.crop.flipH = false, 0, false
	v.syncTimeline()
	v.seekTimelineAt(430*time.Millisecond, false)
	h.wait(func() bool { return !v.player.Moving() && !v.state.Seeking && v.seekFinish == 0 })
	r, err = v.captureFrameRequest()
	if err != nil || r.Position < 300*time.Millisecond || r.Position > 370*time.Millisecond {
		t.Fatalf("PNG used timeline time instead of reordered source time: position=%s err=%v", r.Position, err)
	}
	v.frame.request = &r
	v.finishFramePicker(1, filepath.Join(t.TempDir(), "obsolete.png"), "")
	v.Open(source.OutputPath)
	if v.exit.open == nil || v.exit.open.path != source.OutputPath {
		t.Fatal("source replacement did not ask to discard the current edits")
	}
	v.openPending()
	if v.frame.task == nil || !v.frame.task.discarded {
		t.Fatal("source replacement did not cancel PNG extraction")
	}
	h.wait(func() bool { return v.frame.task == nil })
	if v.frame.status != "" {
		t.Fatal("obsolete PNG result replaced current media state")
	}
}
