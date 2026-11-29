package reencode

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/ffmpeg"
	"video-editor/internal/mediatools"
)

func TestAverageVideoBitrateTolerance(t *testing.T) {
	for _, test := range []struct {
		actualKbps int64
		rejected   bool
	}{{86, true}, {599, true}, {600, false}, {4434, false}, {60000, false}, {60001, true}} {
		err := verifyAverageVideoBitrate(test.actualKbps*125, time.Second, 6000)
		if test.rejected && !errors.Is(err, errAverageVideoBitrate) || !test.rejected && err != nil {
			t.Errorf("actual bitrate %d kbit/s, rejected=%t: %v", test.actualKbps, test.rejected, err)
		}
	}
}

func TestPrepareBlocksAV1AMFSourceJoin(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows AMF export")
	}
	profile := BuiltinProfiles()[1]
	profile.VideoEncoder, profile.Speed, profile.RateControl, profile.VideoKbps = "av1_amf", "balanced", AverageBitrate, 6000
	profileQP := profile
	profileQP.RateControl, profileQP.Quantizer = ConstantQP, 128
	source := filepath.Join(t.TempDir(), "missing.mkv")
	resources := Resources{BufferedFrames: 128, Threads: 2}
	for _, container := range []domain.Container{domain.MP4, domain.MKV} {
		request := planRequest(source)
		request.Settings.Container = container
		for _, preset := range []Profile{profile, profileQP} {
			if _, err := Prepare(context.Background(), mediatools.Paths{}, request, preset, resources); !errors.Is(err, errAMFSourceCadence) {
				t.Errorf("%s %s: expected a Source FPS error before opening media, got %v", container, preset.RateControl, err)
			}
		}
		request.Settings.FrameRate = &domain.Rational{Numerator: 60, Denominator: 1}
		if _, err := Prepare(context.Background(), mediatools.Paths{}, request, profile, resources); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: explicit FPS should reach the source check, got %v", container, err)
		}
	}
	request := planRequest(source)
	request.Project.Clips = request.Project.Clips[:1]
	if _, err := Prepare(context.Background(), mediatools.Paths{}, request, profile, resources); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("single segment should reach the source check, got %v", err)
	}
	request.ExternalAudio = []domain.AudioSlice{{Path: filepath.Join(t.TempDir(), "tail.wav"), End: 2 * time.Second}}
	if _, err := Prepare(context.Background(), mediatools.Paths{}, request, profile, resources); !errors.Is(err, errAMFSourceCadence) {
		t.Errorf("expected a Source FPS error for a generated video tail, got %v", err)
	}
}

func TestAverageVideoBitrateRejectsOutputBeforePublication(t *testing.T) {
	ctx, tools, workspace := integrationWorkspace(t)
	source, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{
		"-f", "lavfi", "-i", "color=black:s=96x64:r=30",
		"-f", "lavfi", "-i", "sine=sample_rate=48000",
		"-t", "4", "-c:v", "ffv1", "-threads:v", "2", "-c:a", "pcm_s16le",
	}, OutputName: "low-bitrate-source.mkv"})
	if err != nil {
		t.Fatal(err)
	}
	request := planRequest(source.OutputPath)
	request.Project.Clips = request.Project.Clips[:1]
	request.Project.Assets[0].Streams = request.Project.Assets[0].Streams[:2]
	request.AudioStreams = []int{1}
	profile := BuiltinProfiles()[1]
	// The PCM track alone exceeds the lower bound and must not mask the tiny video stream.
	profile.AudioEncoder, profile.RateControl, profile.VideoKbps = "pcm_s16le", AverageBitrate, 6000
	plan, err := Prepare(ctx, tools, request, profile, Resources{BufferedFrames: 128, Threads: 2})
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	result, err := Export(ctx, plan, filepath.Join(directory, "unverified.mkv"), nil)
	if !errors.Is(err, errAverageVideoBitrate) || result.Path != "" {
		t.Fatalf("expected rejection before publication, got %+v, %v", result, err)
	}
	t.Log(err)
	if entries, err := os.ReadDir(directory); err != nil || len(entries) != 0 {
		t.Fatalf("rejected export left files: %v, %v", entries, err)
	}
}
