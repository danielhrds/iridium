package reencode

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/ffmpeg"
)

func TestExportFrameCutIdentity(t *testing.T) {
	ctx, tools, workspace := integrationWorkspace(t)
	decode := func(path, name string) []string {
		t.Helper()
		report, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{
			"-i", path, "-map", "0:v:0", "-fps_mode:v", "passthrough", "-pix_fmt", "yuv420p",
			"-c:v", "rawvideo", "-threads:v", "1", "-f", "framehash",
		}, OutputName: name})
		if err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(report.OutputPath)
		if err != nil {
			t.Fatal(err)
		}
		var hashes []string
		for line := range strings.Lines(string(data)) {
			line = strings.TrimSpace(line)
			if line != "" && !strings.HasPrefix(line, "#") {
				fields := strings.Split(line, ",")
				hashes = append(hashes, strings.TrimSpace(fields[len(fields)-1]))
			}
		}
		return hashes
	}
	clock := domain.Rational{Numerator: 1, Denominator: 60}
	editorClock := domain.Rational{Numerator: 1, Denominator: int64(time.Second)}
	at := func(frame int64) int64 {
		t.Helper()
		tick, err := domain.RescaleTicks(frame, clock, editorClock)
		if err != nil {
			t.Fatal(err)
		}
		return tick
	}
	for _, test := range []struct {
		name     string
		variable bool
	}{{"CFR", false}, {"VFR", true}} {
		t.Run(test.name, func(t *testing.T) {
			filter := "geq=lum='16+2*N':cb=128:cr=128"
			if test.variable {
				filter += ",select='not(eq(mod(n,5),2))'"
			}
			source, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{
				"-f", "lavfi", "-i", "color=s=96x64:r=60:d=1.5", "-vf", filter, "-fps_mode:v", "passthrough",
				"-c:v", "libx264", "-g", "120", "-bf", "2", "-sc_threshold", "0", "-threads", "2", "-video_track_timescale", "60000",
			}, OutputName: test.name + "-source.mp4"})
			if err != nil {
				t.Fatal(err)
			}
			sourceHashes := decode(source.OutputPath, test.name+"-source.sha256")
			byFrame := make(map[int]string, len(sourceHashes))
			for n, i := 0, 0; n < 90; n++ {
				if test.variable && n%5 == 2 {
					continue
				}
				if i >= len(sourceHashes) {
					t.Fatal("source fixture lost frames")
				}
				byFrame[n] = sourceHashes[i]
				i++
			}
			request := planRequest(source.OutputPath)
			request.AudioStreams = nil
			request.Settings.Container = domain.MP4
			request.Project.Assets[0].Duration = new(nanosecondTimestamp(1_500_000_000))
			request.Project.Clips[0].Range = domain.TimeRange{Start: nanosecondTimestamp(at(51) + 1), End: nanosecondTimestamp(at(56))}
			request.Project.Clips[1].Range = domain.TimeRange{Start: nanosecondTimestamp(at(13)), End: nanosecondTimestamp(at(19))}
			var expected []string
			for _, bounds := range [][2]int{{52, 56}, {13, 19}} {
				for n := bounds[0]; n < bounds[1]; n++ {
					if hash, ok := byFrame[n]; ok {
						expected = append(expected, hash)
					}
				}
			}
			profile := BuiltinProfiles()[1]
			profile.CRF, profile.Speed = 0, "ultrafast"
			plan, err := Prepare(ctx, tools, request, profile, Resources{BufferedFrames: 128, Threads: 2})
			if err != nil {
				t.Fatal(err)
			}
			result, err := Export(ctx, plan, filepath.Join(t.TempDir(), "cuts.mp4"), nil)
			if err != nil {
				t.Fatal(err)
			}
			if actual := decode(result.Path, test.name+"-output.sha256"); !slices.Equal(actual, expected) {
				t.Fatalf("decoded frames differ at the cuts: got %d frames, want %d in the exact source order", len(actual), len(expected))
			}
		})
	}
}
