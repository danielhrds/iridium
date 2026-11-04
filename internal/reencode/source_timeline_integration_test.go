package reencode

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"
	"video-editor/internal/domain"
	"video-editor/internal/ffmpeg"
	"video-editor/internal/probe"
	"video-editor/internal/testmedia"
)

func TestReencodePreservesSourceTimeline(t *testing.T) {
	ctx, tools, workspace := integrationWorkspace(t)
	video := "color=black:s=96x64:r=30,drawbox=color=white:t=fill:enable='between(mod(n,30),3,4)+between(mod(n,30),27,28)'"
	audio := "aevalsrc='0.5*sin(2*PI*1000*t)*(between(mod(t,1),0.1,0.14)+between(mod(t,1),0.90,0.94))':s=48000"
	source, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{
		"-f", "lavfi", "-i", video, "-f", "lavfi", "-i", audio, "-map", "0:v", "-map", "1:a", "-map", "1:a", "-t", "4", "-c:v", "ffv1", "-c:a", "pcm_s16le", "-f", "matroska",
	}, OutputName: "reencode-source.mkv"})
	if err != nil {
		t.Fatal(err)
	}
	delayed, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{
		"-copyts", "-i", source.OutputPath, "-map", "0", "-c", "copy", "-bsf:a", "setts=pts=PTS+0.25/TB:dts=DTS+0.25/TB", "-avoid_negative_ts", "disabled", "-f", "matroska",
	}, OutputName: "reencode-delayed.mkv"})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, path string
		spans      [][2]time.Duration
	}{
		{"subframe", source.OutputPath, [][2]time.Duration{{15 * time.Millisecond, 2015 * time.Millisecond}}},
		{"reordered", source.OutputPath, [][2]time.Duration{{2015 * time.Millisecond, 3015 * time.Millisecond}, {15 * time.Millisecond, 1015 * time.Millisecond}}},
		{"delayed-audio", delayed.OutputPath, [][2]time.Duration{{15 * time.Millisecond, 2015 * time.Millisecond}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			markers := testmedia.DecodedMarkers(t, ctx, workspace, tools.FFmpeg, test.path, test.name+"-source")
			metadata, err := probe.Read(ctx, tools.FFprobe, test.path)
			if err != nil || metadata.Duration == nil {
				t.Fatalf("fixture duration: %v", err)
			}
			duration := nanosecondTimestamp(int64(*metadata.Duration))
			request := domain.ExportRequest{Project: domain.Project{Assets: []domain.Asset{{ID: "source", Path: test.path, Duration: &duration, Streams: []domain.Stream{{Index: 0, Kind: domain.VideoStream}, {Index: 1, Kind: domain.AudioStream}, {Index: 2, Kind: domain.AudioStream}}}}}, VideoStream: 0, AudioStreams: []int{1, 2}, Settings: domain.ExportSettings{Mode: domain.Reencode, Container: domain.MKV}}
			var expected [3][]time.Duration
			var offset time.Duration
			for index, span := range test.spans {
				request.Project.Clips = append(request.Project.Clips, domain.Clip{ID: fmt.Sprint(index), AssetID: "source", Range: domain.TimeRange{Start: nanosecondTimestamp(int64(span[0])), End: nanosecondTimestamp(int64(span[1]))}})
				for stream := range markers {
					for _, at := range markers[stream] {
						if at >= span[0] && at < span[1] {
							expected[stream] = append(expected[stream], at-span[0]+offset)
						}
					}
				}
				offset += span[1] - span[0]
			}
			for _, encoding := range []string{"ffv1", "mp4", "mkv"} {
				t.Run(encoding, func(t *testing.T) {
					var outputPath string
					if encoding == "ffv1" {
						plan, err := BuildPlan(request, 1024)
						if err != nil {
							t.Fatal(err)
						}
						arguments := append(plan.FFmpegFilterArguments(), "-c:v", "ffv1", "-c:a", "pcm_s16le", "-f", "matroska")
						output, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: arguments, OutputName: test.name + "-lossless-output.mkv"})
						if err != nil {
							t.Fatal(err)
						}
						outputPath = output.OutputPath
					} else {
						request.Settings.Container = domain.Container(encoding)
						plan, err := Prepare(ctx, tools, request, BuiltinProfiles()[1], Resources{BufferedFrames: 1024, Threads: 2})
						if err != nil {
							t.Fatal(err)
						}
						result, err := Export(ctx, plan, filepath.Join(t.TempDir(), "encoded."+encoding), nil)
						if err != nil {
							t.Fatal(err)
						}
						outputPath = result.Path
					}
					observed := testmedia.DecodedMarkers(t, ctx, workspace, tools.FFmpeg, outputPath, test.name+"-output-"+encoding)
					for stream := range expected {
						if len(observed[stream]) != len(expected[stream]) {
							t.Fatalf("stream #%d marker count=%d, expected %d", stream, len(observed[stream]), len(expected[stream]))
						}
						for index, at := range expected[stream] {
							if delta := observed[stream][index] - at; delta < -time.Millisecond || delta > time.Millisecond {
								t.Errorf("stream #%d marker #%d at %s, expected %s", stream, index, observed[stream][index], at)
							}
						}
					}
				})
			}
		})
	}
}
