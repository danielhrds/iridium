package reencode

import (
	"context"
	"crypto/sha256"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"video-editor/internal/ffmpeg"
	"video-editor/internal/mediatools"
	"video-editor/internal/probe"
)

func integrationWorkspace(t *testing.T) (context.Context, mediatools.Paths, *ffmpeg.Workspace) {
	t.Helper()
	tools := mediatools.Paths{FFmpeg: os.Getenv("VIDEO_EDITOR_FFMPEG_PATH"), FFprobe: os.Getenv("VIDEO_EDITOR_FFPROBE_PATH")}
	if tools.FFmpeg == "" || tools.FFprobe == "" {
		t.Skip("run scripts/dev.ps1 reencode-check with FFmpeg and ffprobe")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	workspace, err := ffmpeg.NewWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := workspace.Close(); err != nil {
			t.Error(err)
		}
	})
	return ctx, tools, workspace
}

func TestPlanStreamMappingIntegration(t *testing.T) {
	ctx, tools, workspace := integrationWorkspace(t)
	source, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{
		"-f", "lavfi", "-i", "testsrc2=size=96x64:rate=30",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000",
		"-f", "lavfi", "-i", "sine=frequency=880:sample_rate=44100",
		"-map", "0:v", "-map", "1:a", "-map", "2:a", "-t", "4", "-c:v", "ffv1", "-g", "1", "-c:a", "pcm_s16le", "-ac:a:1", "2", "-f", "matroska",
	}, OutputName: "source espaço '&.mkv"})
	if err != nil {
		t.Fatal(err)
	}
	original := hashFile(t, source.OutputPath)
	sourceMetadata, err := probe.Read(ctx, tools.FFprobe, source.OutputPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(sourceMetadata.Streams) != 3 || sourceMetadata.Streams[1].Audio == nil || sourceMetadata.Streams[2].Audio == nil || sourceMetadata.Streams[1].Audio.SampleRate == nil || sourceMetadata.Streams[2].Audio.SampleRate == nil {
		t.Fatal("fixture must expose video and two independent audio streams")
	}
	if *sourceMetadata.Streams[1].Audio.SampleRate != 48000 || sourceMetadata.Streams[1].Audio.Channels != 1 || *sourceMetadata.Streams[2].Audio.SampleRate != 44100 || sourceMetadata.Streams[2].Audio.Channels != 2 {
		t.Fatal("fixture audio streams are not distinguishable")
	}
	for _, selection := range []struct {
		name  string
		audio []int
	}{{"no-audio", nil}, {"first", []int{1}}, {"second", []int{2}}, {"reordered", []int{2, 1}}} {
		t.Run(selection.name, func(t *testing.T) {
			_, _, outputWorkspace := integrationWorkspace(t)
			request := planRequest(source.OutputPath)
			request.AudioStreams = selection.audio
			plan, err := BuildPlan(request, 1024)
			if err != nil {
				t.Fatal(err)
			}
			arguments := append(plan.FFmpegFilterArguments(), "-c:v", "ffv1", "-c:a", "pcm_s16le", "-f", "matroska")
			output, err := outputWorkspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: arguments, OutputName: "output.mkv"})
			if err != nil {
				t.Fatal(err)
			}
			metadata, err := probe.Read(ctx, tools.FFprobe, output.OutputPath)
			if err != nil {
				t.Fatal(err)
			}
			if len(metadata.Streams) != 1+len(selection.audio) || metadata.Duration == nil || *metadata.Duration < 1999*time.Millisecond || *metadata.Duration > 2001*time.Millisecond {
				t.Fatalf("unexpected output layout/duration: %+v", metadata)
			}
			for slot, index := range append([]int{0}, selection.audio...) {
				actual, expected := metadata.Streams[slot], sourceMetadata.Streams[index]
				if actual.Type != expected.Type || actual.Codec != expected.Codec {
					t.Fatalf("output #%d changed source #%d type/codec", slot, index)
				}
				if expected.Audio != nil && (actual.Audio == nil || actual.Audio.Channels != expected.Audio.Channels || actual.Audio.SampleRate == nil || *actual.Audio.SampleRate != *expected.Audio.SampleRate) {
					t.Fatalf("output #%d does not map source #%d independently: %+v", slot, index, actual.Audio)
				}
			}
			_, err = outputWorkspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{"-v", "error", "-xerror", "-i", output.OutputPath, "-map", "0:v", "-map", "0:a?", "-f", "null"}, OutputName: "decode.null"})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
	if hashFile(t, source.OutputPath) != original {
		t.Fatal("source changed during plan execution")
	}
}

func TestPlanBlocksNetworkMediaReferences(t *testing.T) {
	ctx, tools, workspace := integrationWorkspace(t)
	path := filepath.Join(t.TempDir(), "remote.m3u8")
	content := "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:1\n#EXTINF:1.0,\nhttp://127.0.0.1:1/segment.ts\n#EXT-X-ENDLIST\n"
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	original := hashFile(t, path)
	request := planRequest(path)
	plan, err := BuildPlan(request, 64)
	if err != nil {
		t.Fatal(err)
	}
	result, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: append(plan.FFmpegFilterArguments(), "-c:v", "ffv1", "-c:a", "pcm_s16le", "-f", "matroska"), OutputName: "blocked.mkv"})
	if err == nil || !strings.Contains(result.Log, "not on whitelist") {
		t.Fatalf("network reference was not blocked by the protocol policy: %v; %s", err, result.Log)
	}
	if hashFile(t, path) != original {
		t.Fatal("input playlist changed")
	}
}

func hashFile(t *testing.T, path string) [sha256.Size]byte {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	digest := sha256.New()
	if _, err := io.Copy(digest, file); err != nil {
		t.Fatal(err)
	}
	var result [sha256.Size]byte
	copy(result[:], digest.Sum(nil))
	return result
}
