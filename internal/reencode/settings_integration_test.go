package reencode

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"video-editor/internal/domain"
	"video-editor/internal/ffmpeg"
	"video-editor/internal/probe"
)

func TestEssentialEncodingSettings(t *testing.T) {
	ctx, tools, workspace := integrationWorkspace(t)
	source := encodedFixture(t, ctx, workspace, tools.FFmpeg)
	for _, codec := range []string{"libx264", "libx265"} {
		for _, container := range []domain.Container{domain.MP4, domain.MKV} {
			for _, mode := range []RateControl{Quality, AverageBitrate} {
				// Four cases still cover every codec/container, codec/mode and container/mode pair.
				if (codec == "libx265") != (container == domain.MKV) != (mode == AverageBitrate) {
					continue
				}
				t.Run(codec+"/"+string(container)+"/"+string(mode), func(t *testing.T) {
					profile := BuiltinProfiles()[1]
					profile.VideoEncoder = codec
					profile.RateControl = mode
					profile.VideoKbps = 350
					profile.Resolution = Resolution{Width: 128, Height: 96}
					if container == domain.MKV {
						profile.AudioEncoder = "pcm_s16le"
					}
					request := planRequest(source)
					request.Settings.Container = container
					request.Settings.FrameRate = &domain.Rational{Numerator: 60, Denominator: 1}
					plan, err := Prepare(ctx, tools, request, profile, Resources{BufferedFrames: 128, Threads: 2})
					if err != nil {
						t.Fatal(err)
					}
					result, err := Export(ctx, plan, filepath.Join(t.TempDir(), "output."+string(container)), nil)
					if err != nil {
						t.Fatal(err)
					}
					m, err := probe.Read(ctx, tools.FFprobe, result.Path)
					if err != nil {
						t.Fatal(err)
					}
					if m.Streams[0].Codec != profile.videoCodec() || m.Streams[0].Video.Width != 128 || m.Streams[0].Video.Height != 96 || m.Streams[1].Codec != profile.AudioEncoder || m.Streams[2].Codec != profile.AudioEncoder {
						t.Fatalf("settings were not applied: %+v", m.Streams)
					}
					if !slices.Equal(result.AudioSamples, []int64{88200, 96000}) {
						t.Fatalf("settings changed the audio clock: %v", result.AudioSamples)
					}
				})
			}
		}
	}
}

func TestResizePreservesDisplayAspect(t *testing.T) {
	ctx, tools, workspace := integrationWorkspace(t)
	source, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{"-f", "lavfi", "-i", "color=white:s=96x64:r=30,setsar=2/1", "-t", "2", "-c:v", "libx264", "-threads", "2"}, OutputName: "wide-pixels.mp4"})
	if err != nil {
		t.Fatal(err)
	}
	rotated, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{"-display_rotation", "90", "-i", source.OutputPath, "-map", "0:v", "-c", "copy"}, OutputName: "rotated.mp4"})
	if err != nil {
		t.Fatal(err)
	}
	metadata, err := probe.Read(ctx, tools.FFprobe, rotated.OutputPath)
	if err != nil {
		t.Fatal(err)
	}
	if metadata.Streams[0].Video.RotationCCW == nil || *metadata.Streams[0].Video.RotationCCW != 90 {
		t.Fatal("fixture is missing its 90-degree display matrix")
	}
	for _, test := range []struct {
		name, path string
		vertical   bool
	}{{"wide-pixels", source.OutputPath, false}, {"metadata-rotation", rotated.OutputPath, true}} {
		t.Run(test.name, func(t *testing.T) {
			request := planRequest(test.path)
			request.AudioStreams = nil
			request.Project.Clips = request.Project.Clips[:1]
			request.Project.Clips[0].Range = domain.TimeRange{Start: nanosecondTimestamp(0), End: nanosecondTimestamp(1_000_000_000)}
			profile := BuiltinProfiles()[1]
			profile.Resolution = Resolution{Width: 96, Height: 96}
			plan, err := Prepare(ctx, tools, request, profile, Resources{BufferedFrames: 128, Threads: 2})
			if err != nil {
				t.Fatal(err)
			}
			result, err := Export(ctx, plan, filepath.Join(t.TempDir(), "square.mkv"), nil)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{"-i", result.Path, "-map", "0:v", "-frames:v", "1", "-vf", "format=gray", "-c:v", "rawvideo", "-threads", "2", "-f", "rawvideo"}, OutputName: test.name + ".gray"})
			if err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(raw.OutputPath)
			if err != nil {
				t.Fatal(err)
			}
			if len(data) != 96*96 {
				t.Fatal("wrong output dimensions")
			}
			for y := 0; y < 96; y++ {
				for x := 0; x < 96; x++ {
					inside := y >= 32 && y < 64
					if test.vertical {
						inside = x >= 32 && x < 64
					}
					value := data[y*96+x]
					if inside && value < 220 || !inside && value > 30 {
						t.Fatalf("display aspect changed at %d,%d: luma=%d", x, y, value)
					}
				}
			}
		})
	}
}
