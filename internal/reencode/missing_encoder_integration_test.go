package reencode

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"video-editor/internal/probe"
)

const (
	missingEncoderFFmpegEnvironment = "VIDEO_EDITOR_TEST_MISSING_ENCODER_FFMPEG"
	missingVideoEncoder             = "libx264"
)

func runMissingEncoderFFmpeg(executable string) int {
	args := os.Args[1:]
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, executable, args...)
	command.Stdout, command.Stderr = os.Stdout, os.Stderr
	var encoders bytes.Buffer
	listEncoders := slices.Equal(args, []string{"-hide_banner", "-encoders"})
	if listEncoders {
		command.Stdout = &encoders
	}
	if err := command.Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if listEncoders {
		for line := range strings.SplitSeq(encoders.String(), "\n") {
			fields := strings.Fields(line)
			if len(fields) > 1 && fields[1] == missingVideoEncoder {
				continue
			}
			fmt.Fprintln(os.Stdout, line)
		}
	}
	return 0
}

func TestSoftwareWorkerRecoversFromMissingEncoder(t *testing.T) {
	ctx, tools, workspace := integrationWorkspace(t)
	source := encodedFixture(t, ctx, workspace, tools.FFmpeg)
	sourceHash := hashFile(t, source)
	t.Setenv(missingEncoderFFmpegEnvironment, tools.FFmpeg)
	helper, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	tools.FFmpeg = helper
	wake := make(chan struct{}, 1)
	worker := NewWorker(tools, func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	})
	t.Cleanup(func() { closeEncoder(t, worker) })

	request := planRequest(source)
	profile := BuiltinProfiles()[1]
	profile.VideoEncoder = missingVideoEncoder
	resources := Resources{BufferedFrames: 128, Threads: 2}
	if !worker.Prepare(request, profile, resources) {
		t.Fatal("preparation was refused")
	}
	state := awaitEncoder(t, worker, wake)
	diagnostic := "required encoder " + missingVideoEncoder + " is unavailable"
	if state.Plan != nil || state.Cancelled || !strings.Contains(state.Error, diagnostic) {
		t.Fatalf("expected an unavailable encoder error during preparation: %+v", state)
	}
	dir := t.TempDir()
	out := filepath.Join(dir, "retry.mkv")
	if worker.Export(out) {
		t.Fatal("export accepted after preparation failed")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("failed preparation left files: %v, %v", entries, err)
	}

	profile.VideoEncoder = "libx265"
	if !worker.Prepare(request, profile, resources) {
		t.Fatal("retry with an available encoder was refused")
	}
	state = awaitEncoder(t, worker, wake)
	if state.Error != "" || state.Cancelled || state.Plan == nil || state.Plan.Profile().VideoEncoder != profile.VideoEncoder {
		t.Fatalf("retry did not prepare the selected encoder: %+v", state)
	}
	if !worker.Export(out) {
		t.Fatal("prepared export was refused")
	}
	state = awaitEncoder(t, worker, wake)
	if state.Error != "" || state.Result.Path != out || state.Result.Bytes <= 0 || state.Result.Duration != 2*time.Second {
		t.Fatalf("retry did not publish a verified export: %+v", state)
	}
	metadata, err := probe.Read(ctx, tools.FFprobe, out)
	if err != nil {
		t.Fatal(err)
	}
	if len(metadata.Streams) != 3 || metadata.Streams[0].Codec != "hevc" ||
		!slices.Equal(state.Result.AudioSamples, []int64{88200, 96000}) {
		t.Fatalf("unexpected streams after retry: %+v, audio samples %v", metadata.Streams, state.Result.AudioSamples)
	}
	if hashFile(t, source) != sourceHash {
		t.Fatal("export changed the source")
	}
	t.Logf("retry produced %d bytes of HEVC with both audio tracks", state.Result.Bytes)
}
