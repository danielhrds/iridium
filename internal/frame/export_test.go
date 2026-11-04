package frame

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/ffmpeg"
	"video-editor/internal/mediatools"
	"video-editor/internal/probe"
	"video-editor/internal/videofilter"
	"video-editor/internal/videogeometry"
)

func TestPNGFrameIdentityAndEdits(t *testing.T) {
	tools := mediatools.Paths{FFmpeg: os.Getenv("VIDEO_EDITOR_FFMPEG_PATH"), FFprobe: os.Getenv("VIDEO_EDITOR_FFPROBE_PATH")}
	if tools.FFmpeg == "" || tools.FFprobe == "" {
		t.Skip("set FFmpeg and ffprobe paths")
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
	decode := func(path string) image.Image {
		t.Helper()
		file, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		img, err := png.Decode(file)
		if err != nil {
			t.Fatal(err)
		}
		return img
	}
	for _, variable := range []bool{false, true} {
		filter := "nullsrc=s=160x96:r=30,geq=lum='16+N*2+20*gte(X,80)+20*gte(Y,48)':cb=128:cr=128"
		if variable {
			filter += ",select='not(eq(mod(n,5),2))'"
		}
		source, err := w.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{"-f", "lavfi", "-i", filter, "-t", "2", "-fps_mode", "vfr", "-c:v", "libx264", "-crf", "0", "-bf", "2", "-g", "30", "-threads", "2", "-output_ts_offset", "7"}, OutputName: fmt.Sprintf("source-%t.mp4", variable)})
		if err != nil {
			t.Fatal(err)
		}
		metadata, err := probe.Read(ctx, tools.FFprobe, source.OutputPath)
		if err != nil {
			t.Fatal(err)
		}
		original, err := os.ReadFile(source.OutputPath)
		if err != nil {
			t.Fatal(err)
		}
		for _, test := range []struct{ frame, want int }{{0, 0}, {1, 1}, {17, 17}, {31, 31}, {60, 59}} {
			want := test.want
			if variable && want%5 == 2 {
				want--
			}
			at, err := domain.RescaleTicks(int64(test.frame), domain.Rational{Numerator: 1, Denominator: 30}, domain.Rational{Numerator: 1, Denominator: int64(time.Second)})
			if err != nil {
				t.Fatal(err)
			}
			request := Request{Source: metadata, Stream: metadata.Streams[0].Index, Position: time.Duration(at)}
			result, err := Export(ctx, tools, request, filepath.Join(t.TempDir(), "quadro espaço.png"))
			if err != nil {
				t.Fatalf("VFR=%t frame=%d: %v", variable, test.frame, err)
			}
			index := want
			if variable {
				for n := 0; n < want; n++ {
					if n%5 == 2 {
						index--
					}
				}
			}
			reference, err := w.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{"-i", source.OutputPath, "-vf", fmt.Sprintf("select=eq(n\\,%d)", index), "-frames:v", "1", "-pix_fmt", "rgb48be", "-threads", "1", "-f", "image2", "-update", "1"}, OutputName: fmt.Sprintf("reference-%t-%d.png", variable, test.frame)})
			if err != nil {
				t.Fatal(err)
			}
			got, expected := decode(result.Path), decode(reference.OutputPath)
			if got.Bounds() != image.Rect(0, 0, 160, 96) {
				t.Fatal("PNG was not full resolution")
			}
			for _, p := range []image.Point{{20, 20}, {100, 20}, {20, 70}, {100, 70}} {
				gr, gg, gb, _ := got.At(p.X, p.Y).RGBA()
				er, eg, eb, _ := expected.At(p.X, p.Y).RGBA()
				if gr != er || gg != eg || gb != eb {
					t.Fatalf("VFR=%t frame=%d selected a different source image at %v", variable, test.frame, p)
				}
			}
		}
		request := Request{Source: metadata, Stream: metadata.Streams[0].Index, Position: time.Second, Transform: domain.VideoTransform{ApplyCrop: true, Crop: domain.VideoCrop{Left: 17, Top: 13, Right: 140, Bottom: 87}, QuarterTurns: 1, FlipH: true}}
		result, err := Export(ctx, tools, request, filepath.Join(t.TempDir(), "odd crop.png"))
		if err != nil || result.Size != image.Pt(74, 123) {
			t.Fatalf("PNG unnecessarily enforced encoder alignment: %+v %v", result, err)
		}
		for _, mode := range []videogeometry.ScaleMode{videogeometry.Fit, videogeometry.Fill, videogeometry.Stretch} {
			request.Output = videofilter.Output{Size: image.Pt(100, 82), Mode: mode}
			path := filepath.Join(t.TempDir(), "edited.png")
			result, err := Export(ctx, tools, request, path)
			if err != nil || result.Size != image.Pt(100, 82) {
				t.Fatalf("framing %d: %+v %v", mode, result, err)
			}
			decode(result.Path)
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Export(ctx, tools, request, path); !errors.Is(err, os.ErrExist) {
				t.Fatal("existing PNG was not protected")
			}
			after, err := os.ReadFile(path)
			if err != nil || string(before) != string(after) {
				t.Fatal("collision altered the existing PNG")
			}
		}
		after, err := os.ReadFile(source.OutputPath)
		if err != nil || string(original) != string(after) {
			t.Fatal("PNG export modified source media")
		}
		cancelled, stop := context.WithCancel(ctx)
		stop()
		path := filepath.Join(t.TempDir(), "cancelled.png")
		if _, err := Export(cancelled, tools, request, path); !errors.Is(err, context.Canceled) {
			t.Fatalf("cancellation not preserved: %v", err)
		}
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("cancelled PNG was published")
		}
	}
}
