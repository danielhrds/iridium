package reencode

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/encodercaps"
	"video-editor/internal/ffmpeg"
	"video-editor/internal/probe"
	"video-editor/internal/testmedia/require"
)

func TestAMFSourceCadenceIntegration(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows AMF export")
	}
	require.AllowMissing(t)
	ctx, tools, workspace := integrationWorkspace(t)
	report, err := encodercaps.Detect(ctx, tools, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(report.Encoders, func(s encodercaps.Support) bool { return s.Backend == "AMD AMF" && s.Available }) {
		t.Skip("AMF encoders unavailable")
	}
	source, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{
		"-f", "lavfi", "-i", "testsrc2=size=640x360:rate=60",
		"-f", "lavfi", "-i", "sine=sample_rate=48000",
		"-map", "0:v", "-map", "1:a", "-t", "16", "-c:v", "libx264", "-preset", "ultrafast",
		"-threads:v", "2", "-color_range", "tv", "-colorspace", "bt709", "-color_primaries", "bt709", "-color_trc", "bt709",
		"-c:a", "pcm_s16le", "-f", "matroska",
	}, OutputName: "source-cadence.mkv"})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		encoder, speed string
		vfr            bool
	}{
		{"h264_amf", "balanced", false},
		{"hevc_amf", "balanced", false},
		{"av1_amf", "balanced", false},
		{"av1_amf", "quality", true},
	} {
		t.Run(test.encoder+"/"+test.speed, func(t *testing.T) {
			if !slices.ContainsFunc(report.Encoders, func(s encodercaps.Support) bool { return s.Name == test.encoder && s.Available }) {
				t.Skip("AMF encoder unavailable")
			}
			path, start, end := source.OutputPath, time.Duration(0), 15*time.Second
			frames, firstPTS, lastPTS := 900, time.Duration(0), 14*time.Second+983*time.Millisecond
			if test.vfr {
				variable, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{
					"-i", source.OutputPath, "-vf", "select='not(eq(mod(n,5),1))'", "-t", "4",
					"-fps_mode:v", "passthrough", "-c:v", "ffv1", "-threads:v", "2", "-c:a", "copy",
				}, OutputName: "variable-cadence.mkv"})
				if err != nil {
					t.Fatal(err)
				}
				path, start, end = variable.OutputPath, 5*time.Millisecond, 3*time.Second
				frames, firstPTS, lastPTS = 143, 28*time.Millisecond, 2978*time.Millisecond
			}
			request := planRequest(path)
			request.Project.Assets[0].Duration = new(nanosecondTimestamp(int64(end)))
			request.Project.Assets[0].Streams = request.Project.Assets[0].Streams[:2]
			request.Project.Clips = request.Project.Clips[:1]
			request.Project.Clips[0].Range = domain.TimeRange{Start: nanosecondTimestamp(int64(start)), End: nanosecondTimestamp(int64(end))}
			request.AudioStreams = []int{1}
			request.Settings.Container = domain.MP4
			profile := BuiltinProfiles()[1]
			profile.VideoEncoder, profile.Speed, profile.RateControl, profile.VideoKbps = test.encoder, test.speed, AverageBitrate, 6000
			plan, err := Prepare(ctx, tools, request, profile, Resources{BufferedFrames: 128, Threads: 4})
			if err != nil {
				t.Fatal(err)
			}
			result, err := Export(ctx, plan, filepath.Join(t.TempDir(), "source-cadence.mp4"), nil)
			if err != nil {
				t.Fatal(err)
			}
			if result.VideoStart != firstPTS || result.VideoEnd != end-start || !slices.Equal(result.AudioSamples, []int64{int64(end-start) * 48000 / int64(time.Second)}) {
				t.Fatalf("unexpected video or audio timing: %+v", result)
			}
			var pts []int64
			err = probe.ScanPackets(ctx, tools.FFprobe, result.Path, func(packet probe.Packet) error {
				if packet.Stream != 0 {
					return nil
				}
				if packet.PTS == nil || strings.Contains(packet.Flags, "D") {
					t.Fatalf("video packet has missing PTS or is flagged for discard: %+v", packet)
				}
				pts = append(pts, *packet.PTS)
				return nil
			})
			if err != nil || len(pts) != frames || slices.Max(pts) != lastPTS.Microseconds() {
				t.Fatalf("video packets=%d, want %d ending at %s: %v", len(pts), frames, lastPTS, err)
			}
			t.Logf("%d video frames, last PTS %s, video end %s", frames, lastPTS, result.VideoEnd)
		})
	}
}

func TestHardwareExportIntegration(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows GPU export")
	}
	require.AllowMissing(t)
	ctx, tools, w := integrationWorkspace(t)
	report, err := encodercaps.Detect(ctx, tools, nil)
	if err != nil {
		t.Fatal(err)
	}
	source, err := w.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{
		"-f", "lavfi", "-i", "testsrc2=size=640x360:rate=60",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000",
		"-f", "lavfi", "-i", "sine=frequency=880:sample_rate=44100",
		"-map", "0:v", "-map", "1:a", "-map", "2:a", "-t", "4", "-c:v", "ffv1", "-c:a", "pcm_s16le",
		"-color_range", "tv", "-colorspace", "bt709", "-color_primaries", "bt709", "-color_trc", "bt709", "-f", "matroska",
	}, OutputName: "source espaço.mkv"})
	if err != nil {
		t.Fatal(err)
	}
	fullRange, err := w.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{"-i", source.OutputPath, "-map", "0", "-vf", "scale=in_range=tv:out_range=pc,setparams=range=full:colorspace=bt709:color_primaries=bt709:color_trc=bt709", "-c:v", "ffv1", "-c:a", "copy"}, OutputName: "full-range.mkv"})
	if err != nil {
		t.Fatal(err)
	}
	original := hashFile(t, source.OutputPath)
	t.Run("unavailable-encoder", func(t *testing.T) {
		for _, support := range report.Encoders {
			if !support.Hardware || !support.Compiled || support.Available {
				continue
			}
			p := BuiltinProfiles()[1]
			p.VideoEncoder, p.Speed, p.RateControl, p.VideoKbps = support.Name, "balanced", AverageBitrate, 6000
			plan, err := Prepare(ctx, tools, planRequest(source.OutputPath), p, Resources{BufferedFrames: 128, Threads: 2})
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			_, err = Export(ctx, plan, filepath.Join(dir, "failed.mkv"), nil)
			if err == nil || !strings.Contains(err.Error(), support.Backend) || !strings.Contains(err.Error(), "CPU") {
				t.Fatalf("missing GPU diagnostic: %v", err)
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 0 {
				t.Fatalf("failed GPU export retained partial files: %v; %v", entries, err)
			}
			return
		}
		t.Skip("no compiled but unavailable GPU encoder")
	})
	for _, support := range report.Encoders {
		if !support.Hardware {
			continue
		}
		t.Run(support.Name, func(t *testing.T) {
			if !support.Available {
				t.Skip(strings.Split(support.Reason, "\n")[0])
			}
			for _, container := range []domain.Container{domain.MP4, domain.MKV} {
				for _, mode := range []RateControl{AverageBitrate, ConstantQP} {
					// Pair the plain MP4 path with bitrate and the transformed full-range
					// MKV path with constant QP, so the decoded comparison covers the harder case.
					if (container == domain.MKV) != (mode == ConstantQP) {
						continue
					}
					t.Run(string(container)+"/"+string(mode), func(t *testing.T) {
						p := BuiltinProfiles()[1]
						p.VideoEncoder, p.Speed, p.RateControl, p.VideoKbps, p.Quantizer = support.Name, "balanced", mode, 6000, 20
						if support.Codec == "av1" {
							p.Quantizer = 80
						}
						r := planRequest(source.OutputPath)
						if container == domain.MKV {
							r.Project.Assets[0].Path = fullRange.OutputPath
							r.Settings.Video = domain.VideoTransform{ApplyCrop: true, Crop: domain.VideoCrop{Left: 64, Top: 36, Right: 576, Bottom: 324}, QuarterTurns: 1, FlipH: true}
							p.Resolution = Resolution{Width: 640, Height: 360}
						}
						r.Settings.Container = container
						r.Settings.FrameRate = &domain.Rational{Numerator: 24, Denominator: 1}
						r.Project.Clips[0].Range.End = nanosecondTimestamp(2_950_000_000)
						plan, err := Prepare(ctx, tools, r, p, Resources{BufferedFrames: 128, Threads: 2})
						if err != nil {
							t.Fatal(err)
						}
						maps := slices.Clone(plan.plan.outputMaps)
						filter := plan.plan.filterGraph
						var stages []string
						result, err := Export(ctx, plan, filepath.Join(t.TempDir(), "output."+string(container)), func(u Update) { stages = append(stages, u.Stage) })
						if err != nil {
							t.Fatal(err)
						}
						if result.Bytes <= 0 || result.Attempts != 1 || !slices.Equal(result.AudioSamples, []int64{85995, 93600}) {
							t.Fatalf("unexpected result: %+v", result)
						}
						if !slices.Equal(maps, plan.plan.outputMaps) || filter != plan.plan.filterGraph {
							t.Fatal("hardware encoding mutated the prepared plan")
						}
						for _, stage := range stages {
							if stage == "Reading selected source timeline" {
								t.Fatal("GPU performed a redundant reference pass")
							}
						}
						if mode == ConstantQP {
							_, _, compare := integrationWorkspace(t)
							args := append(plan.plan.filterArguments(2), "-c:v", "ffv1", "-pix_fmt", "yuv420p", "-c:a", "pcm_s16le", "-fps_mode:v", "passthrough", "-enc_time_base:v", "filter", "-f", "matroska")
							reference, err := compare.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: args, OutputName: "reference.mkv"})
							if err != nil {
								t.Fatal(err)
							}
							quality, err := compare.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{"-i", reference.OutputPath, "-i", result.Path, "-filter_complex", "[0:v]settb=1/24,setpts=N[a];[1:v]settb=1/24,setpts=N[b];[a][b]ssim=stats_file=quality.txt", "-an", "-f", "null"}, OutputName: "quality.null"})
							if err != nil {
								t.Fatal(err)
							}
							data, err := os.ReadFile(filepath.Join(compare.Directory(), "quality.txt"))
							if err != nil || !strings.Contains(string(data), "All:") {
								t.Fatalf("missing decoded comparison: %v; %s", err, quality.Log)
							}
							for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
								_, all, ok := strings.Cut(line, "All:")
								if !ok {
									t.Fatalf("missing frame quality: %s", line)
								}
								score, err := strconv.ParseFloat(strings.Fields(all)[0], 64)
								if err != nil || score < 0.9 {
									t.Fatalf("decoded picture differs from the edited reference: %s; %v", line, err)
								}
							}
						}
					})
				}
			}
		})
	}
	if hashFile(t, source.OutputPath) != original {
		t.Fatal("source was changed")
	}
}
