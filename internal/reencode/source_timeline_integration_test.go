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

func TestEditedMultitrackSynchronization(t *testing.T) {
	ctx, tools, workspace := integrationWorkspace(t)
	source, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{
		"-f", "lavfi", "-i", "color=black:s=96x64:r=30,drawbox=color=white:t=fill:enable='eq(n,3)+eq(n,21)+eq(n,69)+eq(n,87)'",
		"-f", "lavfi", "-i", "aevalsrc='0.4*sin(2*PI*1000*t)*(between(t,0.1,0.14)+between(t,0.7,0.74)+between(t,2.3,2.34)+between(t,2.9,2.94))':s=44100",
		"-f", "lavfi", "-i", "aevalsrc='0.3*sin(2*PI*700*t)*(between(t,0.25,0.29)+between(t,0.85,0.89)+between(t,2.15,2.19)+between(t,2.6,2.64))':s=48000",
		"-map", "0:v", "-map", "1:a", "-map", "2:a", "-t", "4", "-c:v", "libx264", "-g", "30", "-bf", "2", "-sc_threshold", "0", "-threads", "2", "-c:a", "alac", "-output_ts_offset", "7",
	}, OutputName: "multitrack-markers.mp4"})
	if err != nil {
		t.Fatal(err)
	}
	imported, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{
		"-f", "lavfi", "-i", "aevalsrc='0.5*sin(2*PI*1300*t)*(between(t,0.25,0.29)+between(t,0.5,0.54)+between(t,1.25,1.29)+between(t,1.5,1.54))':s=44100",
		"-t", "2", "-c:a", "pcm_s16le",
	}, OutputName: "imported-markers.wav"})
	if err != nil {
		t.Fatal(err)
	}
	sourceHash, importedHash := hashFile(t, source.OutputPath), hashFile(t, imported.OutputPath)
	ms := time.Millisecond
	videoMarkers := []time.Duration{300 * ms, 900 * ms, 1100 * ms, 1700 * ms}
	microphoneMarkers := []time.Duration{1250 * ms, 1850 * ms}
	importedMarkers := []time.Duration{450 * ms, 700 * ms, 1350 * ms}
	type audioExpectation struct {
		rate    int64
		markers []time.Duration
	}
	for _, mode := range []domain.ExportMode{domain.Reencode, domain.Hybrid} {
		for _, tc := range []struct {
			name      string
			container domain.Container
			selected  []int
			mix       bool
			imported  bool
			expect    []audioExpectation
		}{
			{name: "separate", container: domain.MKV, selected: []int{2, 1}, imported: true,
				expect: []audioExpectation{{48000, microphoneMarkers}, {44100, videoMarkers}, {44100, importedMarkers}}},
			{name: "selected microphone", container: domain.MP4, selected: []int{2},
				expect: []audioExpectation{{48000, microphoneMarkers}}},
			{name: "mixed", container: domain.MP4, selected: []int{2, 1}, mix: true, imported: true,
				expect: []audioExpectation{{48000, []time.Duration{300 * ms, 450 * ms, 700 * ms, 900 * ms, 1100 * ms, 1250 * ms, 1350 * ms, 1700 * ms, 1850 * ms}}}},
		} {
			t.Run(string(mode)+"/"+tc.name, func(t *testing.T) {
				request := planRequest(source.OutputPath)
				request.Settings.Mode, request.Settings.Container = mode, tc.container
				request.AudioStreams = tc.selected
				request.Project.Clips[0].MutedAudio = []int{2}
				request.Project.Clips[0].AudioGains = []domain.AudioGain{{Stream: 1, Decibels: -6}}
				request.Project.Clips[1].AudioGains = []domain.AudioGain{{Stream: 2, Decibels: -3}}
				if tc.imported {
					request.ExternalAudio = []domain.AudioSlice{
						{Path: imported.OutputPath, Track: 1, Start: time.Second, End: 1600 * ms, Position: 200 * ms, GainDB: -9},
						{Path: imported.OutputPath, Track: 1, End: 400 * ms, Position: 1100 * ms, GainDB: -3},
						{Path: imported.OutputPath, Track: 1, Start: 400 * ms, End: 600 * ms, Position: 1500 * ms, Muted: true},
					}
				}
				if tc.mix {
					request.Settings.Audio = domain.AudioOutput{Mix: true, SampleRate: 48000, Layout: "mono", Average: true}
				}
				profile := BuiltinProfiles()[1]
				profile.Speed = "ultrafast"
				if tc.container == domain.MKV {
					profile.AudioEncoder = "pcm_s16le"
				}
				plan, err := Prepare(ctx, tools, request, profile, Resources{BufferedFrames: 128, Threads: 2})
				if err != nil {
					t.Fatal(err)
				}
				output, err := Export(ctx, plan, filepath.Join(t.TempDir(), "edited."+string(tc.container)), nil)
				if err != nil {
					t.Fatal(err)
				}
				metadata, err := probe.Read(ctx, tools.FFprobe, output.Path)
				if err != nil {
					t.Fatal(err)
				}
				if len(metadata.Streams) != len(tc.expect)+1 || len(output.AudioSamples) != len(tc.expect) || output.Duration != 2*time.Second {
					t.Fatalf("wrong output streams or duration: %+v, %+v", metadata.Streams, output)
				}
				name := string(mode) + "-" + string(tc.container) + "-" + tc.name
				observed := testmedia.DecodedStreamMarkers(t, ctx, workspace, tools.FFmpeg, output.Path, name, 0)
				assertMarkerTimes(t, 0, observed, videoMarkers)
				for i, want := range tc.expect {
					stream := metadata.Streams[i+1]
					if stream.Audio == nil || stream.Audio.SampleRate == nil || *stream.Audio.SampleRate != want.rate || stream.Audio.Channels != 1 || output.AudioSamples[i] != 2*want.rate {
						t.Fatalf("stream #%d changed audio format or sample count: %+v, %d samples", i+1, stream.Audio, output.AudioSamples[i])
					}
					observed := testmedia.DecodedStreamMarkers(t, ctx, workspace, tools.FFmpeg, output.Path, name, i+1)
					assertMarkerTimes(t, i+1, observed, want.markers)
				}
			})
		}
	}
	if sourceHash != hashFile(t, source.OutputPath) || importedHash != hashFile(t, imported.OutputPath) {
		t.Fatal("export changed source media")
	}
}

func assertMarkerTimes(t *testing.T, stream int, observed, expected []time.Duration) {
	t.Helper()
	if len(observed) != len(expected) {
		t.Fatalf("stream #%d markers=%v, expected %v", stream, observed, expected)
	}
	var maxDelta time.Duration
	for i, at := range expected {
		delta := observed[i] - at
		maxDelta = max(maxDelta, delta, -delta)
		if delta < -time.Millisecond || delta > time.Millisecond {
			t.Errorf("stream #%d marker #%d at %s, expected %s", stream, i, observed[i], at)
		}
	}
	t.Logf("stream #%d: %d decoded markers, max timestamp error=%s", stream, len(observed), maxDelta)
}
