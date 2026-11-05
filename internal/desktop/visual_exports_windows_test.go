//go:build native_smoke

package desktop

import (
	"context"
	"fmt"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/ffmpeg"
	"video-editor/internal/frame"
	"video-editor/internal/mediatools"
	"video-editor/internal/probe"
	"video-editor/internal/reencode"
	"video-editor/internal/videofilter"
	"video-editor/internal/videogeometry"
)

func TestVisualExportAgreement(t *testing.T) {
	tools := mediatools.Paths{FFmpeg: os.Getenv("VIDEO_EDITOR_FFMPEG_PATH"), FFprobe: os.Getenv("VIDEO_EDITOR_FFPROBE_PATH")}
	if tools.FFmpeg == "" || tools.FFprobe == "" {
		t.Skip("set FFmpeg and ffprobe paths")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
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
	for _, fixture := range []struct {
		name          string
		width, height int
		aspect        string
		pixelAspect   float64
		metadataTurns int
	}{
		{"odd-square-pixels", 159, 97, "1/1", 1, 0},
		{"rotated-nonsquare-pixels", 160, 98, "4/3", 4.0 / 3, 3},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			run := func(name string, args ...string) string {
				t.Helper()
				r, err := w.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: args, OutputName: name})
				if err != nil {
					t.Fatal(err)
				}
				return r.OutputPath
			}

			pattern := fmt.Sprintf("color=c=0x243c58:s=%dx%d:r=30,format=yuv444p,drawbox=x=11:y=8:w=35:h=23:c=red:t=fill,drawbox=x=65:y=9:w=49:h=31:c=lime:t=fill,drawbox=x=13:y=51:w=52:h=23:c=yellow:t=fill,drawbox=x=100:y=51:w=33:h=33:c=magenta:t=fill,drawbox=x=129:y=7:w=17:h=23:c=cyan:t=fill,setsar=%s,format=yuv420p", fixture.width, fixture.height, fixture.aspect)
			codec, extension := "ffv1", "mkv"
			if fixture.metadataTurns != 0 {
				codec, extension = "libx264", "mp4"
			}
			path := run(fixture.name+"."+extension, "-f", "lavfi", "-i", pattern, "-t", "3", "-c:v", codec, "-threads", "2")
			if fixture.metadataTurns != 0 {
				path = run("metadata.mp4", "-display_rotation", "90", "-i", path, "-c", "copy")
			}
			metadata, err := probe.Read(ctx, tools.FFprobe, path)
			if err != nil {
				t.Fatal(err)
			}
			video := metadata.Streams[0].Video
			if video == nil || video.Width != fixture.width || video.Height != fixture.height {
				t.Fatalf("fixture changed source dimensions: %+v", video)
			}
			h := newPreviewHarness(t, path)
			v := h.v
			h.wait(func() bool { return v.controlsAvailable() && v.crop.sourceKnown && !v.state.Paused })
			v.player.SetPaused(true)
			h.wait(func() bool { return v.state.Paused })
			v.encoding.initialize()
			profile := reencode.BuiltinProfiles()[1]
			profile.Resolution, profile.Speed, profile.CRF = reencode.Resolution{Width: 128, Height: 96}, "ultrafast", 0
			v.crop.area, v.crop.applied = cropRect{5, 7, 119, 73}, true
			for turns := range 4 {
				for flips := range 4 {
					label := fmt.Sprintf("%s/turns-%d/flips-%d", fixture.name, turns, flips)
					mode := videogeometry.ScaleMode((turns + flips) % 3)
					pixelRadius := visualSampleRadius(fixture.pixelAspect, (fixture.metadataTurns+turns)%4, mode)
					profile.ScaleMode = mode
					v.encoding.profile = profile
					v.crop.turns, v.crop.flipH, v.crop.flipV = turns, flips&1 != 0, flips&2 != 0
					settings := v.videoTransform()
					filters := []string{"crop=114:66:5:7:exact=1"}
					if settings.FlipH {
						filters = append(filters, "hflip")
					}
					if settings.FlipV {
						filters = append(filters, "vflip")
					}
					for range (fixture.metadataTurns + turns) % 4 {
						filters = append(filters, "transpose=clock")
					}
					switch mode {
					case videogeometry.Fit:
						filters = append(filters, "scale=128:96:force_original_aspect_ratio=decrease:force_divisible_by=2:reset_sar=1,format=yuv420p,pad=128:96:(ow-iw)/2:(oh-ih)/2,setsar=1")
					case videogeometry.Fill:
						filters = append(filters, "scale=128:96:force_original_aspect_ratio=increase:force_divisible_by=2:reset_sar=1,format=yuv420p,crop=128:96:(iw-ow)/2:(ih-oh)/2,setsar=1")
					case videogeometry.Stretch:
						filters = append(filters, "scale=128:96,setsar=1")
					}
					stem := fmt.Sprintf("%s-%d-%d", fixture.name, turns, flips)
					reference := readVisualPNG(t, run(stem+"-reference.png", "-noautorotate", "-display_rotation", "0", "-i", path, "-vf", strings.Join(filters, ","), "-frames:v", "1", "-threads", "1", "-f", "image2", "-update", "1"))
					pngResult, err := frame.Export(ctx, tools, frame.Request{Source: metadata, Stream: metadata.Streams[0].Index, Transform: settings, Output: videofilter.Output{Size: image.Pt(128, 96), Mode: mode}}, filepath.Join(t.TempDir(), "frame.png"))
					if err != nil {
						t.Fatalf("%s PNG: %v", label, err)
					}
					pngImage := readVisualPNG(t, pngResult.Path)
					clock := domain.Rational{Numerator: 1, Denominator: int64(time.Second)}
					request := domain.ExportRequest{VideoStream: metadata.Streams[0].Index, Settings: domain.ExportSettings{Mode: domain.Reencode, Container: domain.MKV, Video: settings}}
					request.Project.Assets = []domain.Asset{{ID: "source", Path: path, Duration: &domain.Timestamp{Ticks: int64(*metadata.Duration), TimeBase: clock}, Streams: []domain.Stream{{Index: metadata.Streams[0].Index, Kind: domain.VideoStream, Codec: metadata.Streams[0].Codec}}}}
					request.Project.Clips = []domain.Clip{{ID: "clip", AssetID: "source", Range: domain.TimeRange{Start: domain.Timestamp{TimeBase: clock}, End: domain.Timestamp{Ticks: int64(100 * time.Millisecond), TimeBase: clock}}}}
					plan, err := reencode.Prepare(ctx, tools, request, profile, reencode.Resources{BufferedFrames: 8, Threads: 2})
					if err != nil {
						t.Fatalf("%s video preparation: %v", label, err)
					}
					exported, err := reencode.Export(ctx, plan, filepath.Join(t.TempDir(), "video.mkv"), nil)
					if err != nil {
						t.Fatalf("%s video: %v", label, err)
					}
					videoImage := readVisualPNG(t, run(stem+"-video.png", "-i", exported.Path, "-frames:v", "1", "-threads", "1", "-f", "image2", "-update", "1"))
					if visualContentBounds(reference) != visualContentBounds(pngImage) || visualContentBounds(reference) != visualContentBounds(videoImage) {
						t.Fatalf("%s framing borders: independent=%v PNG=%v video=%v", label, visualContentBounds(reference), visualContentBounds(pngImage), visualContentBounds(videoImage))
					}
					h.afterDraw = func() {
						width, height := float64(h.size.X), float64(h.size.X)*96/128
						if height > float64(h.size.Y) {
							height, width = float64(h.size.Y), float64(h.size.Y)*128/96
						}
						left, top := float64(h.origin.X)+(float64(h.size.X)-width)/2, float64(h.origin.Y)+(float64(h.size.Y)-height)/2
						count, imageSamples := 0, 0
						for y := 7; y < 90; y += 11 {
							for x := 7; x < 122; x += 11 {
								if !visualStablePixel(reference, x, y, pixelRadius) {
									continue
								}
								count++
								want := visualRGB(reference, x, y)
								if max(want[0], want[1], want[2]) > 20 {
									imageSamples++
								}
								pixel := smokePixel(int(left+(float64(x)+.5)*width/128), int(top+(float64(y)+.5)*height/96))
								for _, sample := range []struct {
									name  string
									color [3]uint32
								}{{"PNG", visualRGB(pngImage, x, y)}, {"video", visualRGB(videoImage, x, y)}, {"preview", [3]uint32{pixel & 255, pixel >> 8 & 255, pixel >> 16 & 255}}} {
									got := sample.color
									for channel := range got {
										if math.Abs(float64(got[channel])-float64(want[channel])) > 12 {
											t.Fatalf("%s %s at %d,%d: RGB %v, independent FFmpeg %v", label, sample.name, x, y, got, want)
										}
									}
								}
							}
						}
						if count < 20 || imageSamples < 4 {
							t.Fatalf("%s has too few stable comparison pixels: total=%d image=%d", label, count, imageSamples)
						}
					}
					h.step()
					h.afterDraw = nil
				}
			}
		})
	}
}

func readVisualPNG(t *testing.T, path string) image.Image {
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
	if img.Bounds() != image.Rect(0, 0, 128, 96) {
		t.Fatalf("unexpected output dimensions: %v", img.Bounds())
	}
	return img
}

func visualRGB(img image.Image, x, y int) [3]uint32 {
	r, g, b, _ := img.At(x, y).RGBA()
	return [3]uint32{r >> 8, g >> 8, b >> 8}
}

func visualStablePixel(img image.Image, x, y, radius int) bool {
	center := visualRGB(img, x, y)
	for row := y - radius; row <= y+radius; row++ {
		for column := x - radius; column <= x+radius; column++ {
			neighbor := visualRGB(img, column, row)
			for c := range center {
				if math.Abs(float64(center[c])-float64(neighbor[c])) > 8 {
					return false
				}
			}
		}
	}
	return true
}

func visualSampleRadius(pixelAspect float64, turns int, mode videogeometry.ScaleMode) int {
	width, height := 114.0, 66.0
	displayWidth, displayHeight := width*pixelAspect, height
	if turns%2 != 0 {
		width, height = height, width
		displayWidth, displayHeight = displayHeight, displayWidth
	}
	maximumScale := math.Max(128/width, 96/height)
	if mode != videogeometry.Stretch {
		scale := math.Min(128/displayWidth, 96/displayHeight)
		if mode == videogeometry.Fill {
			scale = math.Max(128/displayWidth, 96/displayHeight)
		}
		maximumScale = scale * math.Max(pixelAspect, 1)
	}
	return int(math.Ceil(2*maximumScale)) + 1
}

func visualContentBounds(img image.Image) image.Rectangle {
	bounds := image.Rectangle{}
	for y := img.Bounds().Min.Y; y < img.Bounds().Max.Y; y++ {
		for x := img.Bounds().Min.X; x < img.Bounds().Max.X; x++ {
			c := visualRGB(img, x, y)
			if max(c[0], c[1], c[2]) > 20 {
				bounds = bounds.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	return bounds
}
