//go:build native_smoke

package desktop

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/reencode"
	"video-editor/internal/videogeometry"
)

func TestPreviewMetadataComposition(t *testing.T) {
	ffmpeg, dll := os.Getenv("VIDEO_EDITOR_FFMPEG_PATH"), os.Getenv("VIDEO_EDITOR_MPV_DLL")
	if ffmpeg == "" || dll == "" {
		t.Skip("set FFmpeg and libmpv paths")
	}
	directory := t.TempDir()
	invoke := func(args ...string) []byte {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, ffmpeg, append([]string{"-v", "error", "-nostdin"}, args...)...)
		var diagnostic bytes.Buffer
		cmd.Stderr = &diagnostic
		data, err := cmd.Output()
		if err != nil {
			t.Fatalf("fixture/reference FFmpeg: %v: %s", err, diagnostic.String())
		}
		return data
	}
	base := filepath.Join(directory, "colors espaço 試験.mp4")
	filter := "color=c=red:s=160x96:r=24,drawbox=x=80:y=0:w=80:h=48:color=lime:t=fill,drawbox=x=0:y=48:w=80:h=48:color=blue:t=fill,drawbox=x=80:y=48:w=80:h=48:color=yellow:t=fill"
	invoke("-f", "lavfi", "-i", filter, "-t", "2", "-c:v", "libx264", "-pix_fmt", "yuv420p", base)
	rotated := filepath.Join(directory, "rotation.mp4")
	invoke("-display_rotation:v:0", "90", "-i", base, "-c", "copy", rotated)
	anamorphic := filepath.Join(directory, "anamorphic.mp4")
	invoke("-i", base, "-vf", "setsar=2/1", "-c:v", "libx264", "-pix_fmt", "yuv420p", anamorphic)
	for _, test := range []struct {
		name, path string
		aspect     float64
	}{{"source", base, 160.0 / 96}, {"rotation", rotated, 96.0 / 160}, {"pixel-aspect", anamorphic, 320.0 / 96}} {
		t.Run(test.name, func(t *testing.T) {
			reference, err := png.Decode(bytes.NewReader(invoke("-i", test.path, "-frames:v", "1", "-f", "image2pipe", "-c:v", "png", "pipe:1")))
			if err != nil {
				t.Fatal(err)
			}
			if test.name == "rotation" && (reference.Bounds().Dx() != 96 || reference.Bounds().Dy() != 160) {
				t.Fatalf("fixture/reference did not apply rotation metadata: %v", reference.Bounds())
			}
			closeHost, err := openSmokeHost()
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := closeHost(); err != nil {
					t.Error(err)
				}
			}()
			v := newPreview(&VideoOptions{MediaPath: test.path, LibraryPath: dll})
			defer func() {
				if err := v.close(); err != nil {
					t.Error(err)
				}
			}()
			deadline := time.Now().Add(6 * time.Second)
			for time.Now().Before(deadline) {
				smokeEvents(30)
				if smokeFrame() != 1 {
					continue
				}
				v.update(false)
				if v.failure != nil {
					t.Fatal(v.failure)
				}
				imgui.NewFrame()
				imgui.SetNextWindowPos(imgui.Vec2{})
				imgui.SetNextWindowSize(imgui.Vec2{X: 700, Y: 500})
				imgui.BeginV("Preview", nil, imgui.WindowFlagsNoDecoration)
				origin, size := imgui.CursorScreenPos(), imgui.ContentRegionAvail()
				v.Draw()
				imgui.End()
				smokeDraw()
				if v.frames >= 3 {
					if test.name == "rotation" && v.state.Rotation%180 == 0 {
						t.Errorf("rotation metadata was lost: %+v", v.state)
					}
					wantSourceAspect := test.aspect
					if test.name == "rotation" {
						wantSourceAspect = 160.0 / 96
					}
					if math.Abs(v.state.Aspect-wantSourceAspect) > 1e-9 {
						t.Errorf("incorrect source aspect: %g, want %g", v.state.Aspect, wantSourceAspect)
					}
					w, h := float64(size.X), float64(size.X)/test.aspect
					if h > float64(size.Y) {
						h = float64(size.Y)
						w = h * test.aspect
					}
					left, top := float64(origin.X)+(float64(size.X)-w)/2, float64(origin.Y)+(float64(size.Y)-h)/2
					for _, point := range []struct{ u, v float64 }{{.25, .25}, {.75, .25}, {.25, .75}, {.75, .75}} {
						expected := sampleRGB(reference, point.u, point.v)
						pixel := smokePixel(int(left+w*point.u), int(top+h*point.v))
						actual := [3]uint32{pixel & 255, (pixel >> 8) & 255, (pixel >> 16) & 255}
						for channel := range actual {
							if math.Abs(float64(actual[channel])-float64(expected[channel])) > 12 {
								t.Errorf("quadrant %v: RGB %v, FFmpeg %v; state=%+v", point, actual, expected, v.state)
							}
						}
					}
					if err := smokePresentDrawn(); err != nil {
						t.Fatal(err)
					}
					v.presented()
					t.Logf("matched FFmpeg: rotation=%d source aspect=%g", v.state.Rotation, v.state.Aspect)
					return
				}
				if err := smokePresentDrawn(); err != nil {
					t.Fatal(err)
				}
				v.presented()
			}
			t.Fatal("no decoded frame for metadata comparison")
		})
	}
}
func sampleRGB(frame image.Image, u, v float64) [3]uint32 {
	bounds := frame.Bounds()
	r, g, b, _ := frame.At(bounds.Min.X+int(float64(bounds.Dx())*u), bounds.Min.Y+int(float64(bounds.Dy())*v)).RGBA()
	return [3]uint32{r >> 8, g >> 8, b >> 8}
}

func TestVideoTransformPreview(t *testing.T) {
	ffmpeg := os.Getenv("VIDEO_EDITOR_FFMPEG_PATH")
	if ffmpeg == "" {
		t.Skip("set VIDEO_EDITOR_FFMPEG_PATH")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	invoke := func(args ...string) []byte {
		cmd := exec.CommandContext(ctx, ffmpeg, append([]string{"-v", "error", "-nostdin"}, args...)...)
		var diagnostic bytes.Buffer
		cmd.Stderr = &diagnostic
		data, err := cmd.Output()
		if err != nil {
			t.Fatalf("fixture/reference: %v: %s", err, diagnostic.String())
		}
		return data
	}
	base, rotated := filepath.Join(t.TempDir(), "base.mp4"), filepath.Join(t.TempDir(), "rotated.mp4")
	filter := "color=red:s=160x96:r=30,drawbox=x=80:y=0:w=80:h=48:color=lime:t=fill,drawbox=x=0:y=48:w=80:h=48:color=blue:t=fill,drawbox=x=80:y=48:w=80:h=48:color=yellow:t=fill,setsar=2/1"
	invoke("-f", "lavfi", "-i", filter, "-t", "12", "-c:v", "libx264", "-threads", "2", base)
	invoke("-display_rotation", "90", "-i", base, "-c", "copy", rotated)
	reference, err := png.Decode(bytes.NewReader(invoke("-noautorotate", "-display_rotation", "0", "-i", rotated, "-vf", "crop=122:74:17:13:exact=1,hflip,transpose=clock", "-frames:v", "1", "-f", "image2pipe", "-c:v", "png", "pipe:1")))
	if err != nil {
		t.Fatal(err)
	}
	h := newPreviewHarness(t, rotated)
	v := h.v
	h.wait(func() bool { return v.controlsAvailable() && v.crop.sourceKnown && !v.state.Paused })
	v.player.SetPaused(true)
	h.wait(func() bool { return v.state.Paused })
	v.crop.area, v.crop.applied, v.crop.turns, v.crop.flipH = cropRect{17, 13, 139, 87}, true, 2, true
	aspect := 74.0 / 244
	compare := func() {
		width, height := float64(h.size.X), float64(h.size.X)/aspect
		if height > float64(h.size.Y) {
			height, width = float64(h.size.Y), float64(h.size.Y)*aspect
		}
		left, top := float64(h.origin.X)+(float64(h.size.X)-width)/2, float64(h.origin.Y)+(float64(h.size.Y)-height)/2
		for _, y := range []float64{.2, .6, .8} {
			for _, x := range []float64{.2, .4, .8} {
				want := sampleRGB(reference, x, y)
				pixel := smokePixel(int(left+width*x), int(top+height*y))
				got := [3]uint32{pixel & 255, pixel >> 8 & 255, pixel >> 16 & 255}
				for channel := range got {
					if math.Abs(float64(got[channel])-float64(want[channel])) > 12 {
						t.Fatalf("applied crop/rotation/flip at %.2f,%.2f: RGB %v, FFmpeg %v", x, y, got, want)
					}
				}
			}
		}
		if smokePixel(int(h.origin.X+2), int(h.origin.Y+2))&0xffffff != 0 {
			t.Fatal("cropped source pixels escaped the preview clip")
		}
	}
	h.afterDraw = compare
	h.step()
	v.encoding.initialize()
	v.encoding.profile.Resolution = reencode.Resolution{Width: 100, Height: 82}
	for _, test := range []struct {
		mode   videogeometry.ScaleMode
		filter string
	}{
		{videogeometry.Fit, "scale=24:82,setsar=1,pad=100:82:38:0"},
		{videogeometry.Fill, "scale=100:330,setsar=1,crop=100:82:0:124:exact=1"},
		{videogeometry.Stretch, "scale=100:82,setsar=1"},
	} {
		reference, err = png.Decode(bytes.NewReader(invoke("-noautorotate", "-display_rotation", "0", "-i", rotated, "-vf", "crop=122:74:17:13:exact=1,hflip,transpose=clock,"+test.filter, "-frames:v", "1", "-f", "image2pipe", "-c:v", "png", "pipe:1")))
		if err != nil {
			t.Fatal(err)
		}
		aspect = 100.0 / 82
		v.encoding.profile.ScaleMode = test.mode
		h.step()
	}
	h.afterDraw = nil
	v.prepareCopy(false)
	if v.trim.worker != nil || v.trim.error == "" {
		t.Fatal("stream copy silently ignored output geometry")
	}
	v.crop.enabled = true
	h.step()
	view := videogeometry.Rect{Left: float64(h.origin.X), Top: float64(h.origin.Y), Right: float64(h.origin.X + h.size.X), Bottom: float64(h.origin.Y + h.size.Y)}
	settings := v.videoTransform().Geometry()
	settings.Crop = videogeometry.Rect{}
	projection, ok := videogeometry.Project(v.previewSource(), settings, view, view)
	if !ok {
		t.Fatal("crop edit projection failed")
	}
	mouse := newTimelineTestMouse(h)
	position := func(p videogeometry.Point) imgui.Vec2 {
		screen := projection.ToScreen(p)
		return imgui.Vec2{X: float32(screen.X), Y: float32(screen.Y)}
	}
	mouse.position = position(videogeometry.Point{X: 17, Y: 13})
	h.step()
	mouse.down = true
	h.step()
	mouse.position = position(videogeometry.Point{X: 29, Y: 21})
	h.step()
	mouse.down = false
	h.step()
	if v.crop.area != (cropRect{29, 21, 139, 87}) {
		t.Fatalf("transformed crop handle lost source axes: %+v", v.crop.area)
	}
	v.encoding.profile.Resolution = reencode.Resolution{}
	v.crop.enabled = false
	for range 3 {
		h.step()
	}
	frames, texture := v.frames, v.texture
	for turns := range 4 {
		v.crop.turns, v.crop.flipV = turns, turns%2 == 0
		h.step()
	}
	if v.frames != frames || v.texture != texture || !v.state.Paused {
		t.Fatal("paused image edits recreated or decoded video resources")
	}
	var rotateID, flipID imgui.ID
	h.after = func() {
		imgui.SetNextWindowPos(imgui.Vec2{X: 705})
		imgui.SetNextWindowSize(imgui.Vec2{X: 235, Y: 490})
		imgui.BeginV("Video controls", nil, imgui.WindowFlagsNoDecoration)
		rotateID, flipID = imgui.IDStr("Rotate right"), imgui.IDStr("Flip horizontal")
		v.drawVideoTransforms()
		imgui.End()
	}
	h.step()
	before := v.crop.turns
	imgui.InternalActivateItemByID(rotateID)
	for range 2 {
		h.step()
	}
	if v.crop.turns != (before+1)%4 {
		t.Fatal("rotation control did not update the image")
	}
	flip := v.crop.flipH
	imgui.InternalActivateItemByID(flipID)
	for range 2 {
		h.step()
	}
	if v.crop.flipH == flip {
		t.Fatal("flip control did not update the image")
	}
}
