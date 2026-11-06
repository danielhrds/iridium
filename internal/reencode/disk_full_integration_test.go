package reencode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"video-editor/internal/exportfile"
)

const diskFullFFmpegEnvironment = "VIDEO_EDITOR_TEST_DISK_FULL_FFMPEG"

func TestMain(m *testing.M) {
	if executable := os.Getenv(diskFullFFmpegEnvironment); executable != "" {
		os.Exit(runDiskFullFFmpeg(executable))
	}
	if executable := os.Getenv(missingEncoderFFmpegEnvironment); executable != "" {
		os.Exit(runMissingEncoderFFmpeg(executable))
	}
	os.Exit(m.Run())
}

func runDiskFullFFmpeg(executable string) int {
	args := os.Args[1:]
	if len(args) < 10 || args[0] != "-hide_banner" {
		fmt.Fprintln(os.Stderr, "expected a managed FFmpeg command")
		return 2
	}
	output := args[len(args)-1]
	switch filepath.Base(output) {
	case "source-timeline.crc":
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		command := exec.CommandContext(ctx, executable, args...)
		command.Stdout, command.Stderr = os.Stdout, os.Stderr
		if err := command.Run(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		return 0
	case "encoded.mkv":
		pass := slices.Index(args[:len(args)-1], "-pass:v")
		if pass >= 0 && args[pass+1] == "2" {
			const partial = "partial encoded output"
			if err := os.WriteFile(output, []byte(partial), 0600); err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 2
			}
			fmt.Fprintf(os.Stdout, "frame=1\nout_time_us=33333\ntotal_size=%d\nprogress=continue\n", len(partial))
			fmt.Fprintln(os.Stderr, "Error writing a packet: No space left on device")
			return 1
		}
	}
	fmt.Fprintln(os.Stderr, "unexpected disk-full test command")
	return 2
}

func TestSoftwareExportDiskFullRecovery(t *testing.T) {
	ctx, tools, workspace := integrationWorkspace(t)
	source := encodedFixture(t, ctx, workspace, tools.FFmpeg)
	sourceHash := hashFile(t, source)
	const maxBytes = int64(500_000)
	request := planRequest(source)
	request.Settings.MaxBytes = new(maxBytes)
	plan, err := Prepare(ctx, tools, request, BuiltinProfiles()[1], Resources{BufferedFrames: 128, Threads: 2})
	if err != nil {
		t.Fatal(err)
	}
	helper, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	failingPlan := *plan
	failingPlan.tools.FFmpeg = helper
	t.Setenv(diskFullFFmpegEnvironment, plan.tools.FFmpeg)

	for _, name := range []string{"new-destination", "approved-overwrite"} {
		t.Run(name, func(t *testing.T) {
			overwrite := name == "approved-overwrite"
			if overwrite && runtime.GOOS != "windows" {
				t.Skip("approved overwrite requires Windows")
			}
			dir := t.TempDir()
			target := exportfile.Target{Path: filepath.Join(dir, "exportação 試験.mkv")}
			expectedFiles := 0
			if overwrite {
				contents, err := os.ReadFile(source)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(target.Path, contents, 0600); err != nil {
					t.Fatal(err)
				}
				target.Policy = exportfile.Overwrite
				target.Replacement, err = exportfile.CaptureReplacement(ctx, target.Path, source)
				if err != nil {
					t.Fatal(err)
				}
				expectedFiles = 1
			}

			result, err := ExportTo(ctx, &failingPlan, target, nil)
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 1 || !strings.Contains(err.Error(), "No space left on device") {
				t.Fatalf("expected the disk-full diagnostic from encoding: %v", err)
			}
			if result.Path != "" || result.Bytes != 0 {
				t.Fatalf("published a partial export: %+v", result)
			}
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != expectedFiles {
				t.Fatalf("disk-full export left unexpected files: %v, %v", entries, err)
			}
			if overwrite && hashFile(t, target.Path) != sourceHash {
				t.Fatal("disk-full export changed the approved destination")
			}
			if hashFile(t, source) != sourceHash {
				t.Fatal("disk-full export changed the source")
			}
			t.Logf("preserved files after %v", err)

			result, err = ExportTo(ctx, plan, target, nil)
			if err != nil || result.Path != target.Path {
				t.Fatalf("retry did not publish a verified export: %+v, %v", result, err)
			}
			metadata := inspectSizeLimitedOutput(t, ctx, tools.FFprobe, result, maxBytes)
			if len(metadata.Streams) != 3 || metadata.Streams[0].Codec != "h264" ||
				!slices.Equal(result.AudioSamples, []int64{88200, 96000}) {
				t.Fatalf("retry produced unexpected streams: %+v, audio samples %v", metadata.Streams, result.AudioSamples)
			}
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
				t.Fatalf("successful retry left unexpected files: %v, %v", entries, err)
			}
			if hashFile(t, source) != sourceHash {
				t.Fatal("retry changed the source")
			}
		})
	}
}
