package reencode

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/ffmpeg"
	"video-editor/internal/probe"
)

func encodedFixture(t *testing.T, ctx context.Context, workspace *ffmpeg.Workspace, executable string) string {
	t.Helper()
	source, err := workspace.Run(ctx, ffmpeg.Request{Executable: executable, Arguments: []string{
		"-f", "lavfi", "-i", "testsrc2=s=96x64:r=30", "-f", "lavfi", "-i", "sine=r=48000", "-f", "lavfi", "-i", "sine=r=44100",
		"-map", "0:v", "-map", "1:a", "-map", "2:a", "-t", "4", "-c:v", "ffv1", "-g", "1", "-c:a", "pcm_s16le", "-ac:a:1", "2", "-f", "matroska",
	}, OutputName: "software source espaço.mkv"})
	if err != nil {
		t.Fatal(err)
	}
	return source.OutputPath
}

func TestSoftwareExportProfiles(t *testing.T) {
	ctx, tools, workspace := integrationWorkspace(t)
	source := encodedFixture(t, ctx, workspace, tools.FFmpeg)
	original := hashFile(t, source)
	profiles := BuiltinProfiles()
	custom := profiles[1]
	custom.Name = "Custom"
	custom.CRF = 20
	custom.Speed = "fast"
	custom.AudioKbps = 224
	profiles = append(profiles, custom)
	for _, container := range []domain.Container{domain.MP4, domain.MKV} {
		for _, profile := range profiles {
			t.Run(string(container)+"/"+profile.Name, func(t *testing.T) {
				request := planRequest(source)
				request.Settings.Container = container
				request.Project.Clips[0].Range = domain.TimeRange{Start: nanosecondTimestamp(2015_000_000), End: nanosecondTimestamp(3015_000_000)}
				request.Project.Clips[1].Range = domain.TimeRange{Start: nanosecondTimestamp(15_000_000), End: nanosecondTimestamp(1015_000_000)}
				plan, err := Prepare(ctx, tools, request, profile, Resources{BufferedFrames: 1024, Threads: 2})
				if err != nil {
					t.Fatal(err)
				}
				out := filepath.Join(t.TempDir(), "output."+string(container))
				result, err := Export(ctx, plan, out, nil)
				if err != nil {
					t.Fatal(err)
				}
				if result.Path != out || result.Duration < 2*time.Second || result.Duration > 2*time.Second+time.Second/30 || len(result.AudioSamples) != 2 || result.AudioSamples[0] != 88200 || result.AudioSamples[1] != 96000 {
					t.Fatalf("unexpected encoded result: %+v", result)
				}
				metadata, err := probe.Read(ctx, tools.FFprobe, out)
				if err != nil {
					t.Fatal(err)
				}
				if metadata.Streams[0].Codec != "h264" || metadata.Streams[1].Codec != "aac" || *metadata.Streams[1].Audio.SampleRate != 44100 || metadata.Streams[1].Audio.Channels != 2 || *metadata.Streams[2].Audio.SampleRate != 48000 || metadata.Streams[2].Audio.Channels != 1 {
					t.Fatal("software export changed independent stream mapping")
				}
				if _, err := Export(ctx, plan, out, nil); err == nil {
					t.Fatal("existing output was overwritten")
				}
			})
		}
	}
	if hashFile(t, source) != original {
		t.Fatal("source changed during software encoding")
	}
}

func TestSoftwareExportFailureSafety(t *testing.T) {
	ctx, tools, workspace := integrationWorkspace(t)
	source := encodedFixture(t, ctx, workspace, tools.FFmpeg)
	request := planRequest(source)
	plan, err := Prepare(ctx, tools, request, BuiltinProfiles()[1], Resources{BufferedFrames: 1024, Threads: 2})
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"cancel", "collision", "source-change", "corrupt-output", "shifted-audio", "shifted-video"} {
		t.Run(kind, func(t *testing.T) {
			activePlan := plan
			if kind == "shifted-video" {
				fixed := request
				fixed.Settings.FrameRate = &domain.Rational{Numerator: 60, Denominator: 1}
				activePlan, err = Prepare(ctx, tools, fixed, BuiltinProfiles()[1], Resources{BufferedFrames: 1024, Threads: 2})
				if err != nil {
					t.Fatal(err)
				}
			}
			dir := t.TempDir()
			out := filepath.Join(dir, "protected.mkv")
			child, cancel := context.WithCancel(ctx)
			defer cancel()
			identity, err := os.Stat(source)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.Chtimes(source, identity.ModTime(), identity.ModTime()); err != nil {
					t.Error(err)
				}
			})
			changed := false
			callback := func(update Update) {
				if changed || update.Stage != "Checking encoded timeline" {
					return
				}
				changed = true
				switch kind {
				case "cancel":
					cancel()
				case "collision":
					if err := os.WriteFile(out, []byte("keep existing data"), 0600); err != nil {
						t.Error(err)
					}
				case "source-change":
					if err := os.Chtimes(source, identity.ModTime(), identity.ModTime().Add(time.Second)); err != nil {
						t.Error(err)
					}
				case "corrupt-output":
					files, _ := filepath.Glob(filepath.Join(dir, "video-editor-*", "encoded.mkv"))
					if len(files) != 1 {
						t.Errorf("pending output: %v", files)
						return
					}
					if err := os.WriteFile(files[0], []byte("invalid media"), 0600); err != nil {
						t.Error(err)
					}
				case "shifted-audio", "shifted-video":
					files, _ := filepath.Glob(filepath.Join(dir, "video-editor-*", "encoded.mkv"))
					if len(files) != 1 {
						t.Errorf("pending output: %v", files)
						return
					}
					bitstreamOption := "-bsf:a"
					if kind == "shifted-video" {
						bitstreamOption = "-bsf:v"
					}
					modified, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{"-copyts", "-i", files[0], "-map", "0", "-c", "copy", bitstreamOption, "setts=pts=PTS+0.25/TB:dts=DTS+0.25/TB", "-avoid_negative_ts", "disabled", "-f", "matroska"}, OutputName: kind + ".mkv"})
					if err != nil {
						t.Error(err)
						return
					}
					data, err := os.ReadFile(modified.OutputPath)
					if err != nil {
						t.Error(err)
						return
					}
					if err := os.WriteFile(files[0], data, 0600); err != nil {
						t.Error(err)
					}
				}
			}
			_, err = Export(child, activePlan, out, callback)
			if err == nil {
				t.Fatal("unsafe export succeeded")
			}
			if kind == "cancel" {
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("expected cancellation: %v", err)
				}
			} else {
				diagnostic := map[string]string{"collision": "cannot publish", "source-change": "source changed", "corrupt-output": "output decoding", "shifted-audio": "discontinuous presentation timing", "shifted-video": "changed presentation time"}[kind]
				if !strings.Contains(err.Error(), diagnostic) {
					t.Fatalf("expected %q: %v", diagnostic, err)
				}
			}
			if !changed {
				t.Fatal("failure trigger was not reached")
			}
			if kind == "collision" {
				data, err := os.ReadFile(out)
				if err != nil || string(data) != "keep existing data" {
					t.Fatal("existing file was replaced")
				}
			} else if _, err := os.Stat(out); !os.IsNotExist(err) {
				t.Fatal("failed output was published")
			}
			if files, _ := filepath.Glob(filepath.Join(dir, "video-editor-*")); len(files) != 0 {
				t.Fatalf("workspace leaked: %v", files)
			}
		})
	}
}

func TestSoftwareExportAudioSelection(t *testing.T) {
	ctx, tools, workspace := integrationWorkspace(t)
	source := encodedFixture(t, ctx, workspace, tools.FFmpeg)
	for _, selection := range []struct {
		name  string
		audio []int
	}{{"silent", nil}, {"first", []int{1}}, {"second", []int{2}}} {
		for _, container := range []domain.Container{domain.MP4, domain.MKV} {
			t.Run(selection.name+"/"+string(container), func(t *testing.T) {
				request := planRequest(source)
				request.AudioStreams = selection.audio
				request.Settings.Container = container
				plan, err := Prepare(ctx, tools, request, BuiltinProfiles()[1], Resources{BufferedFrames: 1024, Threads: 2})
				if err != nil {
					t.Fatal(err)
				}
				result, err := Export(ctx, plan, filepath.Join(t.TempDir(), "output."+string(container)), nil)
				if err != nil {
					t.Fatal(err)
				}
				if len(result.AudioSamples) != len(selection.audio) {
					t.Fatal("audio selection changed")
				}
			})
		}
	}
}

func TestSoftwareExportRejectsUnsupportedSource(t *testing.T) {
	ctx, tools, workspace := integrationWorkspace(t)
	for _, test := range []struct {
		name       string
		arguments  []string
		diagnostic string
	}{
		{"odd-dimensions", []string{"-f", "lavfi", "-i", "testsrc=s=97x65:r=30", "-t", "4", "-c:v", "ffv1", "-pix_fmt", "yuv444p"}, "even source dimensions"},
		{"ten-bit", []string{"-f", "lavfi", "-i", "testsrc2=s=96x64:r=30", "-t", "4", "-c:v", "ffv1", "-pix_fmt", "yuv420p10le"}, "8-bit"},
		{"audio-rate", []string{"-f", "lavfi", "-i", "testsrc2=s=96x64:r=30", "-f", "lavfi", "-i", "sine=r=12345", "-t", "4", "-map", "0:v", "-map", "1:a", "-c:v", "ffv1", "-c:a", "pcm_s16le"}, "sample rate"},
	} {
		t.Run(test.name, func(t *testing.T) {
			source, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: test.arguments, OutputName: test.name + ".mkv"})
			if err != nil {
				t.Fatal(err)
			}
			request := planRequest(source.OutputPath)
			if test.name == "audio-rate" {
				request.AudioStreams = []int{1}
			} else {
				request.AudioStreams = nil
			}
			if _, err := Prepare(ctx, tools, request, BuiltinProfiles()[1], Resources{BufferedFrames: 1024, Threads: 2}); err == nil || !strings.Contains(err.Error(), test.diagnostic) {
				t.Fatalf("expected %q error: %v", test.diagnostic, err)
			}
		})
	}
}
