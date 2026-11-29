//go:build native_smoke

package desktop

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/ffmpeg"
	"video-editor/internal/testmedia/require"
	"video-editor/internal/videogeometry"
)

func TestInteractiveCropOverlay(t *testing.T) {
	executable := require.FFmpeg(t)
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
	base, err := w.Run(ctx, ffmpeg.Request{Executable: executable, Arguments: []string{"-f", "lavfi", "-i", "color=white:s=320x180:r=30,setsar=4/3", "-t", "12", "-c:v", "libx264", "-threads", "2"}, OutputName: "source.mp4"})
	if err != nil {
		t.Fatal(err)
	}
	rotated, err := w.Run(ctx, ffmpeg.Request{Executable: executable, Arguments: []string{"-display_rotation:v:0", "90", "-i", base.OutputPath, "-c", "copy"}, OutputName: "rotated.mp4"})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{base.OutputPath, rotated.OutputPath} {
		t.Run(path, func(t *testing.T) {
			h := newPreviewHarness(t, path)
			v := h.v
			h.wait(func() bool { return v.controlsAvailable() && v.crop.sourceKnown && !v.state.Paused })
			v.player.SetPaused(true)
			h.wait(func() bool { return v.state.Paused })
			v.crop.enabled = true
			settledAt := time.Now()
			settledFrames := v.frames
			h.wait(func() bool {
				if v.frames != settledFrames {
					settledFrames = v.frames
					settledAt = time.Now()
				}
				return v.state.Paused && time.Since(settledAt) >= 100*time.Millisecond
			})
			if v.width != 320 || v.height != 180 || v.state.Aspect <= float64(v.width)/float64(v.height) || path == rotated.OutputPath && v.state.Rotation%180 == 0 {
				t.Fatalf("source geometry changed: %+v", v.state)
			}
			projection := func() videogeometry.Projection {
				viewport := videogeometry.Rect{Left: float64(h.origin.X), Top: float64(h.origin.Y), Right: float64(h.origin.X + h.size.X), Bottom: float64(h.origin.Y + h.size.Y)}
				source := v.previewSource()
				projection, ok := videogeometry.Project(source, videogeometry.Transform{}, viewport, viewport)
				if !ok {
					t.Fatal("native preview has no projection")
				}
				return projection
			}
			point := func(source videogeometry.Point) imgui.Vec2 {
				p := projection().ToScreen(source)
				return imgui.Vec2{X: float32(p.X), Y: float32(p.Y)}
			}
			start := cropRect{40, 25, 240, 130}
			mouse := newTimelineTestMouse(h)
			press := func(p imgui.Vec2) {
				mouse.position = p
				h.step()
				mouse.down = true
				h.step()
				if v.crop.drag.edge == 0 {
					t.Fatal("native mouse did not acquire crop gesture")
				}
			}
			release := func() { mouse.down = false; h.step() }
			frames := v.frames
			for i, want := range []cropRect{{52, 32, 240, 130}, {40, 32, 240, 130}, {40, 32, 252, 130}, {40, 25, 252, 130}, {40, 25, 252, 137}, {40, 25, 240, 137}, {52, 25, 240, 137}, {52, 25, 240, 130}} {
				v.crop.area = start
				handle := start.handles()[i]
				press(point(handle))
				mouse.position = point(videogeometry.Point{X: handle.X + 12, Y: handle.Y + 7})
				h.step()
				release()
				if v.crop.area != want {
					t.Fatalf("handle %d, rotation %d: %+v, want %+v", i, v.state.Rotation, v.crop.area, want)
				}
			}
			v.crop.area = start
			press(point(videogeometry.Point{X: 140, Y: 80}))
			mouse.position = point(videogeometry.Point{X: 500, Y: -500})
			h.step()
			release()
			if v.crop.area != (cropRect{120, 0, 320, 105}) {
				t.Fatal("movement did not clamp to source bounds")
			}
			v.crop.area = start
			v.crop.applied = true
			press(point(videogeometry.Point{X: 140, Y: 80}))
			mouse.position = point(videogeometry.Point{X: 160, Y: 100})
			h.step()
			revision := v.encoding.settingsRevision
			selectionKey(h, imgui.KeyEscape)
			release()
			if v.crop.area != start {
				t.Fatal("Escape did not restore the starting selection")
			}
			if v.encoding.settingsRevision == revision {
				t.Fatal("Escape retained the prepared export's cropped geometry")
			}
			v.crop.applied = false
			press(point(videogeometry.Point{X: 140, Y: 80}))
			smokeFocus(false)
			h.step()
			mouse.position = point(videogeometry.Point{X: 160, Y: 100})
			h.step()
			if v.crop.drag.edge != 0 || v.crop.area != start {
				t.Fatal("focus loss kept the crop gesture active")
			}
			release()
			smokeFocus(true)
			mouse.position = imgui.Vec2{X: h.origin.X + 1, Y: h.origin.Y + 1}
			h.step()
			mouse.down = true
			h.step()
			if v.crop.drag.edge != 0 {
				t.Fatal("letterbox acquired crop input")
			}
			release()
			h.afterDraw = func() {
				for _, sample := range []struct {
					source videogeometry.Point
					inside bool
				}{{videogeometry.Point{X: 140, Y: 80}, true}, {videogeometry.Point{X: 20, Y: 15}, false}} {
					p := point(sample.source)
					value := smokePixel(int(p.X), int(p.Y)) & 0xff
					if sample.inside && value < 240 || !sample.inside && (value < 80 || value > 120) {
						t.Fatalf("crop mask composition inside=%t: %d", sample.inside, value)
					}
				}
			}
			h.step()
			h.afterDraw = nil
			if v.frames != frames {
				t.Fatalf("paused crop editing rendered %d extra video frames", v.frames-frames)
			}
			v.player.SetPaused(false)
			h.wait(func() bool { return !v.state.Paused && v.frames > frames+2 })
			press(point(videogeometry.Point{X: 140, Y: 80}))
			mouse.position = point(videogeometry.Point{X: 150, Y: 90})
			h.step()
			release()
			xPixel := projection().ScreenVector(videogeometry.Point{X: 1})
			yPixel := projection().ScreenVector(videogeometry.Point{Y: 1})
			xTolerance := int(math.Ceil(1 / math.Max(math.Abs(xPixel.X), math.Abs(xPixel.Y))))
			yTolerance := int(math.Ceil(1 / math.Max(math.Abs(yPixel.X), math.Abs(yPixel.Y))))
			area := v.crop.area
			if v.state.Paused || area.Right-area.Left != 200 || area.Bottom-area.Top != 105 || math.Abs(float64(area.Left-50)) > float64(xTolerance) || math.Abs(float64(area.Top-35)) > float64(yTolerance) {
				t.Fatalf("crop gesture interrupted playback: paused=%t, area=%+v, source=%+v", v.state.Paused, v.crop.area, v.previewSource())
			}
			v.Open(path)
			if v.exit.open == nil || v.exit.open.path != path {
				t.Fatal("source replacement did not ask to discard the crop edit")
			}
			v.openPending()
			if v.crop.enabled || v.crop.area != (cropRect{}) || v.crop.drag.edge != 0 {
				t.Fatal("source replacement retained crop state")
			}
		})
	}
}
