package reencode

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"video-editor/internal/domain"
	"video-editor/internal/ffmpeg"
	"video-editor/internal/probe"
)

func TestVideoSeekPreservesDecodedSelection(t *testing.T) {
	ctx, tools, workspace := integrationWorkspace(t)
	source, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{
		"-f", "lavfi", "-i", "testsrc2=s=96x64:r=60",
		"-f", "lavfi", "-i", "anoisesrc=r=48000:amplitude=0.01:seed=12",
		"-f", "lavfi", "-i", "anoisesrc=r=44100:amplitude=0.01:seed=34",
		"-t", "12", "-map", "0:v", "-map", "1:a", "-map", "2:a", "-c:v", "libx264", "-g", "240", "-bf", "2", "-sc_threshold", "0", "-threads", "2", "-c:a", "aac",
	}, OutputName: "long-gop.mp4"})
	if err != nil {
		t.Fatal(err)
	}
	variable, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{
		"-i", source.OutputPath, "-map", "0", "-vf", "select='not(eq(mod(n,5),2))'", "-fps_mode:v", "passthrough", "-c:v", "ffv1", "-threads", "2", "-c:a", "copy",
	}, OutputName: "variable.mkv"})
	if err != nil {
		t.Fatal(err)
	}
	offset, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{
		"-copyts", "-itsoffset", "5", "-i", source.OutputPath, "-map", "0", "-c", "copy", "-avoid_negative_ts", "disabled",
	}, OutputName: "offset.mp4"})
	if err != nil {
		t.Fatal(err)
	}
	metadata, err := probe.Read(ctx, tools.FFprobe, offset.OutputPath)
	if err != nil || metadata.StartTime == nil || *metadata.StartTime <= 0 {
		t.Fatalf("fixture needs a nonzero container origin: %v", err)
	}
	for _, source := range []struct{ name, path string }{{"CFR", source.OutputPath}, {"VFR", variable.OutputPath}, {"nonzero-origin", offset.OutputPath}} {
		for _, fps := range []int64{0, 30} {
			t.Run(fmt.Sprintf("%s/%d", source.name, fps), func(t *testing.T) {
				request := planRequest(source.path)
				request.Project.Assets[0].Duration = new(nanosecondTimestamp(12_000_000_000))
				request.Project.Clips[0].Range = domain.TimeRange{Start: nanosecondTimestamp(6015_000_000), End: nanosecondTimestamp(7019_000_000)}
				request.Project.Clips[1].Range = domain.TimeRange{Start: nanosecondTimestamp(1031_000_000), End: nanosecondTimestamp(2020_000_000)}
				if fps != 0 {
					request.Settings.FrameRate = &domain.Rational{Numerator: fps, Denominator: 1}
				}
				plan, err := BuildPlan(request, 128)
				if err != nil {
					t.Fatal(err)
				}
				var reference []string
				for _, seek := range []bool{false, true} {
					args := plan.filterArguments(2)
					if !seek {
						sequential := make([]string, 0, len(args))
						for n := 0; n < len(args); n++ {
							switch args[n] {
							case "-ss":
								n++
							case "-noaccurate_seek", "-copyts", "-start_at_zero":
							default:
								sequential = append(sequential, args[n])
							}
						}
						args = sequential
					}
					for n := range args {
						if args[n] == "-filter_complex" {
							for track := range request.AudioStreams {
								args[n+1] += fmt.Sprintf(";[aout%d]asetnsamples=n=1024:p=0[afixed%d]", track, track)
							}
						}
						for track := range request.AudioStreams {
							if args[n] == fmt.Sprintf("[aout%d]", track) {
								args[n] = fmt.Sprintf("[afixed%d]", track)
							}
						}
					}
					args = append(args, "-enc_time_base:v", "filter", "-c:v", "rawvideo", "-threads:v", "2", "-c:a", "pcm_s32le", "-f", "framehash")
					out, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: args, OutputName: fmt.Sprintf("%s-%d-%t.sha256", source.name, fps, seek)})
					if err != nil {
						t.Fatal(err)
					}
					data, err := os.ReadFile(out.OutputPath)
					if err != nil {
						t.Fatal(err)
					}
					var rows []string
					for _, line := range strings.Split(string(data), "\n") {
						line = strings.TrimSpace(line)
						if line != "" && !strings.HasPrefix(line, "#") {
							rows = append(rows, line)
						}
					}
					slices.Sort(rows)
					if len(rows) == 0 {
						t.Fatal("empty decoded selection")
					}
					if !seek {
						reference = rows
					} else if !slices.Equal(reference, rows) {
						t.Fatal("seeking changed decoded video, PCM audio, timestamps or sample count")
					}
				}
			})
		}
	}
}
