package reencode

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/ffmpeg"
	"video-editor/internal/probe"
)

func videoPacketTimes(t *testing.T, ctx context.Context, executable string, metadata probe.Metadata) []time.Duration {
	t.Helper()
	var times []time.Duration
	err := probe.ScanPackets(ctx, executable, metadata.Path, func(packet probe.Packet) error {
		if packet.Stream != 0 {
			return nil
		}
		if packet.PTS == nil {
			return errors.New("video packet is missing its timestamp")
		}
		at, err := domain.RescaleTicks(*packet.PTS, *metadata.Streams[0].TimeBase, domain.Rational{Numerator: 1, Denominator: int64(time.Second)})
		if err != nil {
			return err
		}
		times = append(times, time.Duration(at))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(times)
	return times
}

func TestSoftwareExportFrameRates(t *testing.T) {
	ctx, tools, workspace := integrationWorkspace(t)
	source := encodedFixture(t, ctx, workspace, tools.FFmpeg)
	vfr, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{"-i", source, "-map", "0", "-vf", "select='not(eq(mod(n,5),2)+eq(mod(n,5),3))'", "-fps_mode:v", "passthrough", "-c:v", "ffv1", "-c:a", "copy", "-f", "matroska"}, OutputName: "variable.mkv"})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, path string
		fps        int64
		frames     int
	}{
		{"24", source, 24, 25}, {"30", source, 30, 31}, {"60", source, 60, 61}, {"120", source, 120, 122},
		{"variable-to-60", vfr.OutputPath, 60, 61}, {"variable-preserve", vfr.OutputPath, 0, 0},
	} {
		for _, container := range []domain.Container{domain.MP4, domain.MKV} {
			t.Run(test.name+"/"+string(container), func(t *testing.T) {
				request := planRequest(test.path)
				request.Settings.Container = container
				if test.fps != 0 {
					request.Settings.FrameRate = &domain.Rational{Numerator: test.fps, Denominator: 1}
				}
				request.Project.Clips[0].Range = domain.TimeRange{Start: nanosecondTimestamp(2015_000_000), End: nanosecondTimestamp(2520_000_000)}
				request.Project.Clips[1].Range = domain.TimeRange{Start: nanosecondTimestamp(15_000_000), End: nanosecondTimestamp(520_000_000)}
				plan, err := Prepare(ctx, tools, request, BuiltinProfiles()[1], Resources{BufferedFrames: 1024, Threads: 2})
				if err != nil {
					t.Fatal(err)
				}
				result, err := Export(ctx, plan, filepath.Join(t.TempDir(), "output."+string(container)), nil)
				if err != nil {
					t.Fatal(err)
				}
				if !slices.Equal(result.AudioSamples, []int64{44541, 48480}) {
					t.Fatalf("frame-rate conversion changed audio duration: %v", result.AudioSamples)
				}
				metadata, err := probe.Read(ctx, tools.FFprobe, result.Path)
				if err != nil {
					t.Fatal(err)
				}
				observed := videoPacketTimes(t, ctx, tools.FFprobe, metadata)
				var expected []time.Duration
				if test.fps == 0 {
					sourceMetadata, err := probe.Read(ctx, tools.FFprobe, test.path)
					if err != nil {
						t.Fatal(err)
					}
					sourcePTS := videoPacketTimes(t, ctx, tools.FFprobe, sourceMetadata)
					var offset time.Duration
					for _, clip := range request.Project.Clips {
						start, end := time.Duration(clip.Range.Start.Ticks), time.Duration(clip.Range.End.Ticks)
						for _, pts := range sourcePTS {
							if pts >= start && pts < end {
								expected = append(expected, pts-start+offset)
							}
						}
						offset += end - start
					}
					if len(expected) < 3 {
						t.Fatal("VFR fixture has too few frames")
					}
					uniform := true
					for n := 2; n < len(expected); n++ {
						if expected[n]-expected[n-1] != expected[1]-expected[0] {
							uniform = false
						}
					}
					if uniform {
						t.Fatal("VFR fixture has constant timestamps")
					}
				} else {
					for n := 0; n < test.frames; n++ {
						expected = append(expected, time.Duration(n)*time.Second/time.Duration(test.fps))
					}
				}
				if len(observed) != len(expected) {
					t.Fatalf("video contains %d frames, expected %d", len(observed), len(expected))
				}
				base := *metadata.Streams[0].TimeBase
				tick, err := domain.RescaleTicks(1, base, domain.Rational{Numerator: 1, Denominator: int64(time.Second)})
				if err != nil {
					t.Fatal(err)
				}
				for n, at := range observed {
					if !nearTicks(int64(at), int64(expected[n]), tick+1) {
						t.Fatalf("video frame %d is at %s, expected %s", n, at, expected[n])
					}
				}
			})
		}
	}
}

func TestFrameRateShortSelection(t *testing.T) {
	ctx, tools, workspace := integrationWorkspace(t)
	source := encodedFixture(t, ctx, workspace, tools.FFmpeg)
	request := planRequest(source)
	request.AudioStreams = nil
	request.Project.Clips = request.Project.Clips[:1]
	request.Project.Clips[0].Range = domain.TimeRange{Start: nanosecondTimestamp(0), End: nanosecondTimestamp(1000)}
	request.Settings.FrameRate = &domain.Rational{Numerator: 24, Denominator: 1}
	plan, err := Prepare(ctx, tools, request, BuiltinProfiles()[1], Resources{BufferedFrames: 1024, Threads: 2})
	if err != nil {
		t.Fatal(err)
	}
	result, err := Export(ctx, plan, filepath.Join(t.TempDir(), "short.mkv"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.VideoStart != 0 || result.VideoEnd < 41*time.Millisecond || result.VideoEnd > 42*time.Millisecond {
		t.Fatalf("short selection did not produce one frame: %+v", result)
	}
}

func TestFrameRatePreservesSelectedLastImage(t *testing.T) {
	ctx, tools, workspace := integrationWorkspace(t)
	source, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{
		"-f", "lavfi", "-i", "color=black:s=64x64:r=60,drawbox=color=white:t=fill:enable='eq(n,59)',drawbox=color=red:t=fill:enable='gte(n,60)'",
		"-f", "lavfi", "-i", "sine=r=48000", "-f", "lavfi", "-i", "sine=r=44100",
		"-map", "0:v", "-map", "1:a", "-map", "2:a", "-t", "2", "-c:v", "ffv1", "-g", "1", "-c:a", "pcm_s16le", "-ac:a:1", "2", "-f", "matroska",
	}, OutputName: "endpoint-source.mkv"})
	if err != nil {
		t.Fatal(err)
	}
	variable, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{"-i", source.OutputPath, "-map", "0", "-vf", "select='not(eq(mod(n,5),2)+eq(mod(n,5),3))'", "-fps_mode:v", "passthrough", "-c:v", "ffv1", "-c:a", "copy", "-f", "matroska"}, OutputName: "endpoint-variable.mkv"})
	if err != nil {
		t.Fatal(err)
	}
	original := hashFile(t, source.OutputPath)
	for _, test := range []struct {
		name, path             string
		fps                    int64
		reordered, singleFrame bool
	}{
		{"60-to-24", source.OutputPath, 24, false, false}, {"60-to-30", source.OutputPath, 30, false, false},
		{"60-to-60", source.OutputPath, 60, false, false}, {"60-to-120", source.OutputPath, 120, false, false},
		{"variable-to-24", variable.OutputPath, 24, false, false}, {"reordered", source.OutputPath, 24, true, false},
		{"one-output-frame", source.OutputPath, 24, false, true},
	} {
		for _, container := range []domain.Container{domain.MP4, domain.MKV} {
			t.Run(test.name+"/"+string(container), func(t *testing.T) {
				request := planRequest(test.path)
				request.Settings.Container = container
				request.Settings.FrameRate = &domain.Rational{Numerator: test.fps, Denominator: 1}
				request.Project.Clips = request.Project.Clips[:1]
				request.Project.Clips[0].Range = domain.TimeRange{Start: nanosecondTimestamp(0), End: nanosecondTimestamp(1_000_000_000)}
				samples := []int64{44100, 48000}
				if test.singleFrame {
					request.Project.Clips[0].Range.Start = nanosecondTimestamp(966_000_000)
					request.AudioStreams = nil
					samples = nil
				}
				if test.reordered {
					earlier := request.Project.Clips[0]
					earlier.ID = "last"
					request.Project.Clips[0].Range = domain.TimeRange{Start: nanosecondTimestamp(1_250_000_000), End: nanosecondTimestamp(1_750_000_000)}
					request.Project.Clips = append(request.Project.Clips, earlier)
					samples = []int64{66150, 72000}
				}
				plan, err := Prepare(ctx, tools, request, BuiltinProfiles()[1], Resources{BufferedFrames: 32, Threads: 2})
				if err != nil {
					t.Fatal(err)
				}
				result, err := Export(ctx, plan, filepath.Join(t.TempDir(), "output."+string(container)), nil)
				if err != nil {
					t.Fatal(err)
				}
				if !slices.Equal(result.AudioSamples, samples) {
					t.Fatalf("endpoint selection changed audio: %v", result.AudioSamples)
				}
				raw, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{"-v", "error", "-i", result.Path, "-map", "0:v", "-an", "-vf", "format=gray", "-fps_mode:v", "passthrough", "-c:v", "rawvideo", "-threads:v", "2", "-f", "rawvideo"}, OutputName: test.name + "-" + string(container) + ".gray"})
				if err != nil {
					t.Fatal(err)
				}
				data, err := os.ReadFile(raw.OutputPath)
				if err != nil {
					t.Fatal(err)
				}
				const pixels = 64 * 64
				if len(data) != int(plan.Timeline().Cadence().Frames)*pixels {
					t.Fatal("endpoint selection changed the output frame count")
				}
				var sum int
				for _, pixel := range data[len(data)-pixels:] {
					sum += int(pixel)
				}
				if sum/pixels < 220 {
					t.Fatalf("last selected source frame was lost: final luma=%d, expected white", sum/pixels)
				}
				if !test.reordered && !test.singleFrame && data[0] > 30 {
					t.Fatal("endpoint selection changed the first frame")
				}
			})
		}
	}
	if hashFile(t, source.OutputPath) != original {
		t.Fatal("source changed")
	}
}
