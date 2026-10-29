package reencode

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/ffmpeg"
	"video-editor/internal/probe"
)

func TestSizeControlledSoftwareExport(t *testing.T) {
	ctx, tools, workspace := integrationWorkspace(t)
	source := encodedFixture(t, ctx, workspace, tools.FFmpeg)
	vfr, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{"-i", source, "-map", "0", "-vf", "select='not(eq(mod(n,5),1))'", "-fps_mode:v", "passthrough", "-c:v", "ffv1", "-threads", "2", "-c:a", "copy", "-f", "matroska"}, OutputName: "variable.mkv"})
	if err != nil {
		t.Fatal(err)
	}
	original := hashFile(t, source)
	for _, test := range []struct {
		name, encoder, path string
		container           domain.Container
		fps                 int64
		audio               []int
		audioEncoder        string
		limit               int64
	}{
		{"H264-MP4-30", "libx264", source, domain.MP4, 30, []int{2, 1}, "aac", 200_000},
		{"H264-MKV-VFR", "libx264", vfr.OutputPath, domain.MKV, 0, nil, "aac", 200_000},
		{"HEVC-MP4-60", "libx265", source, domain.MP4, 60, []int{1}, "aac", 200_000},
		{"HEVC-MKV-PCM", "libx265", source, domain.MKV, 0, []int{2, 1}, "pcm_s16le", 500_000},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := planRequest(test.path)
			request.Project.Clips[0].Range = domain.TimeRange{Start: nanosecondTimestamp(2_015_000_000), End: nanosecondTimestamp(2_520_000_000)}
			request.Project.Clips[1].Range = domain.TimeRange{Start: nanosecondTimestamp(15_000_000), End: nanosecondTimestamp(520_000_000)}
			request.AudioStreams = test.audio
			request.Settings.Container, request.Settings.MaxBytes = test.container, new(test.limit)
			if test.fps > 0 {
				request.Settings.FrameRate = &domain.Rational{Numerator: test.fps, Denominator: 1}
			}
			profile := BuiltinProfiles()[1]
			profile.VideoEncoder, profile.AudioEncoder = test.encoder, test.audioEncoder
			plan, err := Prepare(ctx, tools, request, profile, Resources{BufferedFrames: 128, Threads: 2})
			if err != nil {
				t.Fatal(err)
			}
			if plan.Profile().RateControl != AverageBitrate || profile.RateControl == AverageBitrate {
				t.Fatal("size mode did not derive its own rate-control settings")
			}
			dir := t.TempDir()
			var stages []string
			result, err := Export(ctx, plan, filepath.Join(dir, "output espaço."+string(test.container)), func(update Update) {
				if len(stages) == 0 || stages[len(stages)-1] != update.Stage {
					stages = append(stages, update.Stage)
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(stages) != 3 || !strings.HasSuffix(stages[0], "(pass 1/2)") || !strings.HasSuffix(stages[1], "(pass 2/2)") {
				t.Fatalf("missing separate two-pass progress: %v", stages)
			}
			info, err := os.Stat(result.Path)
			if err != nil || info.Size() > test.limit {
				t.Fatalf("output exceeds its size limit: %v, %v", info, err)
			}
			metadata, err := probe.Read(ctx, tools.FFprobe, result.Path)
			if err != nil {
				t.Fatal(err)
			}
			if len(metadata.Streams) != 1+len(test.audio) || metadata.Streams[0].Codec != profile.videoCodec() {
				t.Fatal("size mode changed the selected streams or codec")
			}
			var samples []int64
			for _, index := range test.audio {
				if index == 2 {
					samples = append(samples, 44_541)
				} else {
					samples = append(samples, 48_480)
				}
			}
			if !slices.Equal(samples, result.AudioSamples) {
				t.Fatalf("size mode changed audio duration: %v", result.AudioSamples)
			}
			if test.fps > 0 {
				frames := (101*test.fps + 99) / 100
				observed := videoPacketTimes(t, ctx, tools.FFprobe, metadata)
				if int64(len(observed)) != frames {
					t.Fatal("size mode changed the selected frame count")
				}
				assertCadenceVideoDuration(t, ctx, tools.FFprobe, metadata, time.Duration(frames)*time.Second/time.Duration(test.fps))
			}
			if files, _ := filepath.Glob(filepath.Join(dir, "video-editor-*")); len(files) != 0 {
				t.Fatalf("temporary pass files were retained: %v", files)
			}
		})
	}
	if hashFile(t, source) != original {
		t.Fatal("source changed during size-controlled export")
	}
}

func TestSizeControlledPassFailureCleanup(t *testing.T) {
	ctx, tools, workspace := integrationWorkspace(t)
	source := encodedFixture(t, ctx, workspace, tools.FFmpeg)
	for _, encoder := range []string{"libx264", "libx265"} {
		for _, failure := range []string{"cancel-first", "cancel-second", "missing-stats", "oversize"} {
			t.Run(encoder+"/"+failure, func(t *testing.T) {
				request := planRequest(source)
				request.Settings.MaxBytes = new(int64(500_000))
				if failure == "oversize" {
					request.Settings.Container = domain.MP4
				}
				profile := BuiltinProfiles()[1]
				profile.VideoEncoder = encoder
				plan, err := Prepare(ctx, tools, request, profile, Resources{BufferedFrames: 128, Threads: 2})
				if err != nil {
					t.Fatal(err)
				}
				dir := t.TempDir()
				output := filepath.Join(dir, "failed."+string(request.Settings.Container))
				child, cancel := context.WithCancel(ctx)
				defer cancel()
				triggered := false
				_, err = Export(child, plan, output, func(update Update) {
					pass := "(pass 2/2)"
					if failure == "cancel-first" {
						pass = "(pass 1/2)"
					}
					matches := strings.HasSuffix(update.Stage, pass)
					if failure == "oversize" {
						matches = update.Stage == "Checking encoded timeline"
					}
					if triggered || !matches {
						return
					}
					triggered = true
					if failure == "oversize" {
						files, _ := filepath.Glob(filepath.Join(dir, "video-editor-*", "encoded.mp4"))
						if len(files) != 1 {
							t.Error("missing pending MP4 output")
							return
						}
						file, err := os.OpenFile(files[0], os.O_WRONLY|os.O_APPEND, 0600)
						if err != nil {
							t.Error(err)
							return
						}
						padding := make([]byte, 1_000_000)
						binary.BigEndian.PutUint32(padding, uint32(len(padding)))
						copy(padding[4:], "free")
						_, err = file.Write(padding)
						if err := errors.Join(err, file.Close()); err != nil {
							t.Error(err)
						}
						return
					}
					if failure != "missing-stats" {
						cancel()
						return
					}
					files, _ := filepath.Glob(filepath.Join(dir, "video-editor-*", "video-stats*"))
					if len(files) == 0 {
						t.Error("first pass produced no statistics")
					}
					for _, file := range files {
						if err := os.Remove(file); err != nil {
							t.Error(err)
						}
					}
				})
				if !triggered || err == nil || strings.HasPrefix(failure, "cancel-") && !errors.Is(err, context.Canceled) {
					t.Fatalf("pass failure was not propagated: %v", err)
				}
				if failure == "oversize" && !strings.Contains(err.Error(), "above the 500000-byte maximum") {
					t.Fatalf("oversized media was not rejected by its byte count: %v", err)
				}
				if _, err := os.Stat(output); !os.IsNotExist(err) {
					t.Fatal("failed pass published an output")
				}
				if files, _ := filepath.Glob(filepath.Join(dir, "video-editor-*")); len(files) != 0 {
					t.Fatalf("failed pass leaked temporary files: %v", files)
				}
			})
		}
	}
}

func TestSizeControlledRetry(t *testing.T) {
	ctx, tools, workspace := integrationWorkspace(t)
	source := encodedFixture(t, ctx, workspace, tools.FFmpeg)
	original := hashFile(t, source)
	parameters := filepath.Join(workspace.Directory(), "video-padding.bsf")
	if err := os.WriteFile(parameters, []byte("h264_metadata=sei_user_data=00112233445566778899aabbccddeeff+"+strings.Repeat("p", 200_000)), 0600); err != nil {
		t.Fatal(err)
	}
	for _, outcome := range []string{"success", "oversize-again", "cancel", "corrupt", "collision"} {
		t.Run(outcome, func(t *testing.T) {
			request := planRequest(source)
			request.Settings.Container = domain.MP4
			request.Settings.FrameRate = new(domain.Rational{Numerator: 60, Denominator: 1})
			request.Settings.MaxBytes = new(int64(200_000))
			plan, err := Prepare(ctx, tools, request, BuiltinProfiles()[1], Resources{BufferedFrames: 128, Threads: 2})
			if err != nil {
				t.Fatal(err)
			}
			profile := plan.Profile()
			dir := t.TempDir()
			output := filepath.Join(dir, "retry espaço.mp4")
			child, cancel := context.WithCancel(ctx)
			defer cancel()
			checks, analyses, retrySeen := 0, 0, false
			lastStage := ""
			result, err := Export(child, plan, output, func(update Update) {
				if update.Stage == lastStage {
					return
				}
				lastStage = update.Stage
				if strings.HasSuffix(update.Stage, "(pass 1/2)") {
					analyses++
				}
				if strings.HasPrefix(update.Stage, "Retry 2/2: ") {
					retrySeen = true
					if outcome == "cancel" {
						cancel()
					}
				}
				if !strings.HasSuffix(update.Stage, "Checking encoded timeline") {
					return
				}
				checks++
				files, _ := filepath.Glob(filepath.Join(dir, "video-editor-*", "encoded.mp4"))
				if len(files) != 1 {
					t.Errorf("expected one pending candidate, got %v", files)
					return
				}
				if checks == 1 || outcome == "oversize-again" {
					padded, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{"-copyts", "-i", files[0], "-map", "0", "-c", "copy", "-/bsf:v", parameters, "-avoid_negative_ts", "disabled", "-f", "mp4"}, OutputName: fmt.Sprintf("%s-%d.mp4", outcome, checks)})
					if err != nil {
						t.Error(err)
						return
					}
					data, err := os.ReadFile(padded.OutputPath)
					if err != nil {
						t.Error(err)
						return
					}
					if err := os.WriteFile(files[0], data, 0600); err != nil {
						t.Error(err)
					}
				} else if outcome == "corrupt" {
					if err := os.WriteFile(files[0], []byte("invalid media"), 0600); err != nil {
						t.Error(err)
					}
				} else if outcome == "collision" {
					if err := os.WriteFile(output, []byte("keep existing data"), 0600); err != nil {
						t.Error(err)
					}
				}
			})
			if !retrySeen || analyses != 1 || checks > 2 || outcome != "cancel" && checks != 2 {
				t.Fatalf("retry was skipped or repeated analysis: checks=%d, analyses=%d, retry=%t, error=%v", checks, analyses, retrySeen, err)
			}
			if outcome == "success" {
				if err != nil {
					t.Fatal(err)
				}
				info, err := os.Stat(output)
				if err != nil || result.Bytes != info.Size() || result.Bytes > 200_000 || result.Attempts != 2 || !slices.Equal(result.AudioSamples, []int64{88200, 96000}) {
					t.Fatalf("retry changed size or stream duration: %+v, %v", result, err)
				}
				metadata, err := probe.Read(ctx, tools.FFprobe, output)
				if err != nil {
					t.Fatal(err)
				}
				if len(videoPacketTimes(t, ctx, tools.FFprobe, metadata)) != 120 {
					t.Fatal("retry changed the 60 FPS frame count")
				}
			} else {
				if err == nil || result.Path != "" {
					t.Fatal("failed retry published a successful result")
				}
				diagnostic := map[string]string{"oversize-again": "after 2 encoding attempts", "corrupt": "output decoding", "collision": "cannot publish"}[outcome]
				if outcome == "cancel" {
					if !errors.Is(err, context.Canceled) {
						t.Fatalf("retry cancellation was lost: %v", err)
					}
				} else if !strings.Contains(err.Error(), diagnostic) {
					t.Fatalf("expected %q, got %v", diagnostic, err)
				}
				if outcome == "collision" {
					data, err := os.ReadFile(output)
					if err != nil || string(data) != "keep existing data" {
						t.Fatal("retry replaced an existing destination")
					}
				} else if _, err := os.Stat(output); !os.IsNotExist(err) {
					t.Fatal("failed retry left a destination file")
				}
			}
			if plan.Profile() != profile || plan.Timeline().MaxBytes() != 200_000 {
				t.Fatal("retry mutated the prepared export settings")
			}
			if files, _ := filepath.Glob(filepath.Join(dir, "video-editor-*")); len(files) != 0 {
				t.Fatalf("retry retained temporary workspaces: %v", files)
			}
		})
	}
	if hashFile(t, source) != original {
		t.Fatal("retry modified the source file")
	}
}
