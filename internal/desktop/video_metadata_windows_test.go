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
