package reencode

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"video-editor/internal/domain"
	"video-editor/internal/ffmpeg"
	"video-editor/internal/probe"
	"video-editor/internal/videogeometry"
)

func TestVideoTransformExports(t *testing.T) {
	ctx, tools, w := integrationWorkspace(t)
	base, err := w.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{
		"-f", "lavfi", "-i", "color=red:s=160x96:r=30,drawbox=x=80:y=0:w=80:h=48:color=lime:t=fill,drawbox=x=0:y=48:w=80:h=48:color=blue:t=fill,drawbox=x=80:y=48:w=80:h=48:color=yellow:t=fill,setsar=2/1",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000",
		"-f", "lavfi", "-i", "sine=frequency=880:sample_rate=44100",
		"-map", "0:v", "-map", "1:a", "-map", "2:a", "-t", "4", "-c:v", "libx264", "-g", "30", "-bf", "2", "-threads", "2", "-c:a", "alac", "-output_ts_offset", "7",
	}, OutputName: "source.mp4"})
	if err != nil {
		t.Fatal(err)
	}
	rotated, err := w.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{"-copyts", "-display_rotation", "90", "-i", base.OutputPath, "-map", "0", "-c", "copy"}, OutputName: "rotated.mp4"})
	if err != nil {
		t.Fatal(err)
	}
	colors := [4][3]byte{{255, 0, 0}, {0, 255, 0}, {0, 0, 255}, {255, 255, 0}}
	// Export filters and preview projection both reduce settings to one of eight
	// orientations; these {turns, flips} cases reach each once, using every input value.
	cases := [2][4][2]int{{{0, 0}, {1, 1}, {2, 2}, {3, 3}}, {{0, 1}, {1, 2}, {2, 3}, {3, 0}}}
	orientations := make(map[videogeometry.Orientation]bool)
	for sourceIndex, path := range []string{base.OutputPath, rotated.OutputPath} {
		original := hashFile(t, path)
		m, err := probe.Read(ctx, tools.FFprobe, path)
		if err != nil {
			t.Fatal(err)
		}
		source, err := m.Streams[0].Video.Geometry()
		if err != nil {
			t.Fatal(err)
		}
		if sourceIndex == 1 && source.RotationCW%180 == 0 || m.StartTime == nil || *m.StartTime <= 0 {
			t.Fatal("fixture lost its rotation or nonzero source origin")
		}
		for turns := range 4 {
			for flips := range 4 {
				if !slices.Contains(cases[sourceIndex][:], [2]int{turns, flips}) {
					continue
				}
				orientations[domain.VideoTransform{QuarterTurns: turns, FlipH: flips&1 != 0, FlipV: flips&2 != 0}.Geometry().Orientation(source.RotationCW)] = true
				t.Run(fmt.Sprintf("metadata-%d/turns-%d/flips-%d", sourceIndex, turns, flips), func(t *testing.T) {
					r := planRequest(path)
					r.Settings.Container = domain.MP4
					r.Settings.Video = domain.VideoTransform{Crop: domain.VideoCrop{Left: 17, Top: 13, Right: 139, Bottom: 87}, ApplyCrop: true, QuarterTurns: turns, FlipH: flips&1 != 0, FlipV: flips&2 != 0}
					p := BuiltinProfiles()[1]
					p.Speed = "ultrafast"
					plan, err := Prepare(ctx, tools, r, p, Resources{BufferedFrames: 128, Threads: 2})
					if err != nil {
						t.Fatal(err)
					}
					result, err := Export(ctx, plan, filepath.Join(t.TempDir(), "transformed.mp4"), nil)
					if err != nil {
						t.Fatal(err)
					}
					output, err := probe.Read(ctx, tools.FFprobe, result.Path)
					if err != nil {
						t.Fatal(err)
					}
					video := output.Streams[0].Video
					width, height := 122, 74
					pixelAspect := source.PixelAspect
					if r.Settings.Video.Geometry().Orientation(source.RotationCW).QuarterTurns%2 != 0 {
						width, height = height, width
						pixelAspect = 1 / pixelAspect
					}
					if video == nil || video.Width != width || video.Height != height || video.RotationCCW != nil && *video.RotationCCW != 0 || len(result.AudioSamples) != 2 || result.AudioSamples[0] != 88200 || result.AudioSamples[1] != 96000 {
						t.Fatalf("transformation changed geometry or audio timing: %+v, %+v", video, result)
					}
					actualGeometry, err := video.Geometry()
					if err != nil || math.Abs(actualGeometry.PixelAspect-pixelAspect) > 1e-9 {
						t.Fatalf("transformation changed display proportions: %+v, %v", actualGeometry, err)
					}
					raw, err := w.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{"-i", result.Path, "-frames:v", "1", "-pix_fmt", "rgb24", "-f", "rawvideo"}, OutputName: fmt.Sprintf("frame-%d-%d-%d.rgb", sourceIndex, turns, flips)})
					if err != nil {
						t.Fatal(err)
					}
					data, err := os.ReadFile(raw.OutputPath)
					if err != nil || len(data) != width*height*3 {
						t.Fatalf("decode transformed frame: %v, %d bytes", err, len(data))
					}
					settings := r.Settings.Video.Geometry()
					settings.Mode = videogeometry.Stretch
					view := videogeometry.Rect{Right: float64(width), Bottom: float64(height)}
					projection, ok := videogeometry.Project(source, settings, view, view)
					if !ok {
						t.Fatal("shared geometry rejected the export settings")
					}
					for gy := 1; gy < 6; gy++ {
						for gx := 1; gx < 8; gx++ {
							x, y := width*gx/8, height*gy/6
							point := projection.ToSource(videogeometry.Point{X: float64(x) + .5, Y: float64(y) + .5})
							index := 0
							if point.X >= 80 {
								index++
							}
							if point.Y >= 48 {
								index += 2
							}
							for channel, want := range colors[index] {
								got := data[(y*width+x)*3+channel]
								if delta := int(got) - int(want); delta < -18 || delta > 18 {
									t.Fatalf("pixel %d,%d channel %d: %d, want %d at source %+v", x, y, channel, got, want, point)
								}
							}
						}
					}
				})
			}
		}
		if original != hashFile(t, path) {
			t.Fatal("transformation changed source media")
		}
	}
	if len(orientations) != 8 {
		t.Fatalf("transform cases reach %d of 8 orientations", len(orientations))
	}
	for _, mode := range []videogeometry.ScaleMode{videogeometry.Fit, videogeometry.Fill, videogeometry.Stretch} {
		t.Run(fmt.Sprintf("output framing %d", mode), func(t *testing.T) {
			r := planRequest(rotated.OutputPath)
			r.Settings.Video = domain.VideoTransform{ApplyCrop: true, Crop: domain.VideoCrop{Left: 17, Top: 13, Right: 139, Bottom: 87}, QuarterTurns: 2, FlipH: true}
			profile := BuiltinProfiles()[1]
			profile.Resolution, profile.ScaleMode, profile.Speed = Resolution{Width: 100, Height: 82}, mode, "ultrafast"
			plan, err := Prepare(ctx, tools, r, profile, Resources{BufferedFrames: 128, Threads: 2})
			if err != nil {
				t.Fatal(err)
			}
			result, err := Export(ctx, plan, filepath.Join(t.TempDir(), "framed.mkv"), nil)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := w.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{"-i", result.Path, "-frames:v", "1", "-pix_fmt", "rgb24", "-f", "rawvideo"}, OutputName: fmt.Sprintf("framed-%d.rgb", mode)})
			if err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(raw.OutputPath)
			if err != nil || len(data) != 100*82*3 {
				t.Fatalf("decode framed output: %v, %d bytes", err, len(data))
			}
			source, err := plan.video.Geometry()
			if err != nil {
				t.Fatal(err)
			}
			frame, err := profile.FrameLayout(source, r.Settings.Video.Geometry())
			if err != nil {
				t.Fatal(err)
			}
			view := videogeometry.Rect{Right: 100, Bottom: 82}
			projection, ok := frame.Project(source, r.Settings.Video.Geometry(), view, view)
			if !ok {
				t.Fatal("output frame has no source projection")
			}
			for y := 7; y < 82; y += 13 {
				for x := 7; x < 100; x += 11 {
					point := videogeometry.Point{X: float64(x) + .5, Y: float64(y) + .5}
					want := [3]byte{}
					if point.X >= projection.Visible.Left && point.X < projection.Visible.Right && point.Y >= projection.Visible.Top && point.Y < projection.Visible.Bottom {
						point = projection.ToSource(point)
						if math.Abs(point.X-80) < 5 || math.Abs(point.Y-48) < 5 {
							continue
						}
						index := 0
						if point.X >= 80 {
							index++
						}
						if point.Y >= 48 {
							index += 2
						}
						want = colors[index]
					}
					for channel, expected := range want {
						actual := data[(y*100+x)*3+channel]
						if delta := int(actual) - int(expected); delta < -24 || delta > 24 {
							t.Fatalf("framing %d pixel %d,%d: channel %d = %d, want %d", mode, x, y, channel, actual, expected)
						}
					}
				}
			}
		})
	}
	t.Run("crop validation and size-controlled FPS conversion", func(t *testing.T) {
		r := planRequest(base.OutputPath)
		r.Settings.Video = domain.VideoTransform{ApplyCrop: true, Crop: domain.VideoCrop{Left: 17, Top: 13, Right: 161, Bottom: 87}, QuarterTurns: 1, FlipV: true}
		profile := BuiltinProfiles()[1]
		if _, err := Prepare(ctx, tools, r, profile, Resources{BufferedFrames: 128, Threads: 2}); err == nil {
			t.Fatal("accepted crop outside source bounds")
		}
		r.Settings.Video.Crop.Right = 140
		if _, err := Prepare(ctx, tools, r, profile, Resources{BufferedFrames: 128, Threads: 2}); err == nil {
			t.Fatal("accepted odd cropped dimensions for source-sized 4:2:0 output")
		}
		profile.Resolution = Resolution{Width: 128, Height: 96}
		profile.Speed = "ultrafast"
		r.Settings.FrameRate = &domain.Rational{Numerator: 24, Denominator: 1}
		r.Settings.MaxBytes = new(int64(200_000))
		plan, err := Prepare(ctx, tools, r, profile, Resources{BufferedFrames: 128, Threads: 2})
		if err != nil {
			t.Fatal(err)
		}
		result, err := Export(ctx, plan, filepath.Join(t.TempDir(), "sized.mkv"), nil)
		if err != nil || result.Bytes > *r.Settings.MaxBytes {
			t.Fatalf("transformed size/FPS export failed: %+v, %v", result, err)
		}
	})
}
