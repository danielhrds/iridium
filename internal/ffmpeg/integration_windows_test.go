package ffmpeg

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestFFmpegIntegration(t *testing.T) {
	executable := os.Getenv("VIDEO_EDITOR_FFMPEG_PATH")
	if executable == "" {
		t.Skip("set VIDEO_EDITOR_FFMPEG_PATH to run real FFmpeg lifecycle checks")
	}
	executable, err := filepath.Abs(executable)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	sourceWorkspace := newTestWorkspace(t)
	source, err := sourceWorkspace.Run(ctx, Request{
		Executable: executable,
		Arguments:  []string{"-f", "lavfi", "-i", "testsrc2=size=64x64:rate=12", "-t", "1", "-an", "-c:v", "mpeg4"},
		OutputName: "source espa\u00e7o \u8a66\u9a13.mp4",
	})
	if err != nil {
		t.Fatalf("generate synthetic source: %v; %s", err, source.Log)
	}
	sourceHash := integrationFileHash(t, source.OutputPath)

	workspace := newTestWorkspace(t)
	output, err := workspace.Run(ctx, Request{Executable: executable, Arguments: []string{"-i", source.OutputPath, "-c", "copy"}, OutputName: "copy espa\u00e7o \u8a66\u9a13.mp4"})
	if err != nil {
		t.Fatalf("synthetic copy: %v; %s", err, output.Log)
	}
	if output.ExitCode != 0 || !output.Progress.Done || output.Progress.Frame == nil || *output.Progress.Frame != 12 || output.Progress.OutputTime == nil || *output.Progress.OutputTime <= 0 || output.Progress.Bytes == nil || *output.Progress.Bytes <= 0 {
		t.Fatalf("incomplete real progress: %#v", output)
	}
	if _, err := os.Stat(output.OutputPath); err != nil {
		t.Fatalf("output was removed before caller validation: %v", err)
	}
	assertProcessExited(t, output.PID)
	decoded, err := workspace.Run(ctx, Request{Executable: executable, Arguments: []string{"-i", output.OutputPath, "-f", "null"}, OutputName: "decode.null"})
	if err != nil {
		t.Fatalf("decode completed output: %v; %s", err, decoded.Log)
	}
	if err := workspace.Close(); err != nil {
		t.Fatal(err)
	}
	assertRemoved(t, workspace.Directory())

	cancelWorkspace := newTestWorkspace(t)
	job := startRunningTest(t, cancelWorkspace, Request{
		Executable: executable,
		Arguments:  []string{"-re", "-stream_loop", "-1", "-i", source.OutputPath, "-c", "copy"},
		OutputName: "cancelled.mp4",
	})
	cancelRunningTest(t, job)
	assertProcessExited(t, job.result.PID)
	assertRemoved(t, cancelWorkspace.Directory())

	failureWorkspace := newTestWorkspace(t)
	failed, err := failureWorkspace.Run(ctx, Request{
		Executable: executable,
		Arguments:  []string{"-i", source.OutputPath, "-c:v", "video_editor_missing_encoder"},
		OutputName: "failed.mp4",
	})
	var exitError *exec.ExitError
	if !errors.As(err, &exitError) || failed.Log == "" {
		t.Fatalf("missing real failure diagnostic: %#v, %v", failed, err)
	}
	assertProcessExited(t, failed.PID)
	assertRemoved(t, failureWorkspace.Directory())
	if integrationFileHash(t, source.OutputPath) != sourceHash {
		t.Fatal("source changed during processing")
	}
	t.Log("software MPEG-4 64x64, 12 FPS, 1 s: Unicode paths, create/copy/decode, active cancellation, failure diagnostics, process exit, cleanup and source hash passed")
}

func integrationFileHash(t *testing.T, path string) [sha256.Size]byte {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	hash := sha256.New()
	count, err := io.Copy(hash, file)
	if err != nil || count == 0 {
		t.Fatalf("hash non-empty synthetic media: count=%d, error=%v", count, err)
	}
	var sum [sha256.Size]byte
	copy(sum[:], hash.Sum(nil))
	return sum
}
