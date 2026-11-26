package frame

import (
	"context"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"video-editor/internal/ffmpeg"
	"video-editor/internal/mediatools"
	"video-editor/internal/probe"
	"video-editor/internal/testmedia"
	"video-editor/internal/videofilter"
	"video-editor/internal/videogeometry"
)

func TestRGBExportsUseSourceColorMatrix(t *testing.T) {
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
	for _, fixture := range testmedia.CreateYUVColorFixtures(t, ctx, w, tools.FFmpeg) {
		t.Run(fixture.Name, func(t *testing.T) {
			source, err := probe.Read(ctx, tools.FFprobe, fixture.Path)
			if err != nil {
				t.Fatal(err)
			}
			if len(source.Streams) != 1 || source.Streams[0].Video == nil {
				t.Fatal("fixture does not contain one video stream")
			}
			stream := source.Streams[0]
			if stream.Video.ColorSpace != fixture.Matrix {
				t.Fatalf("matrix tag %q, want %q", stream.Video.ColorSpace, fixture.Matrix)
			}
			checkPixel := func(name string, img image.Image) {
				t.Helper()
				center := img.Bounds().Min.Add(img.Bounds().Size().Div(2))
				r, g, b, _ := img.At(center.X, center.Y).RGBA()
				rgb := [3]int{int(r >> 8), int(g >> 8), int(b >> 8)}
				t.Logf("%s RGB=%v, want %v", name, rgb, fixture.RGB)
				for channel, value := range rgb {
					delta := value - fixture.RGB[channel]
					if delta < -3 || delta > 3 {
						t.Errorf("%s differs from the source matrix at channel %d", name, channel)
					}
				}
			}

			checkPNG := func(name string, output videofilter.Output) {
				t.Helper()
				request := Request{Source: source, Stream: stream.Index, Output: output}
				result, err := Export(ctx, tools, request, filepath.Join(t.TempDir(), "frame.png"))
				if err != nil {
					t.Fatal(err)
				}
				file, err := os.Open(result.Path)
				if err != nil {
					t.Fatal(err)
				}
				img, err := png.Decode(file)
				file.Close()
				if err != nil {
					t.Fatal(err)
				}
				checkPixel(name, img)
			}
			checkPNG("PNG", videofilter.Output{})
			if fixture.Name == "hd-untagged" {
				checkPNG("resized PNG", videofilter.Output{Size: image.Pt(160, 90), Mode: videogeometry.Fit})
			}
			pixels, err := ffmpeg.ReadThumbnail(ctx, tools.FFmpeg, fixture.Path, stream.Index, videofilter.RGBInputFilter(*stream.Video), 0)
			if err != nil {
				t.Fatal(err)
			}
			checkPixel("thumbnail", &image.RGBA{
				Pix: pixels, Stride: ffmpeg.ThumbnailWidth * 4, Rect: image.Rect(0, 0, ffmpeg.ThumbnailWidth, ffmpeg.ThumbnailHeight),
			})
		})
	}
}
