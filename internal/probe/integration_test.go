package probe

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
)

func TestProbeIntegration(t *testing.T) {
	executable, generator := os.Getenv("VIDEO_EDITOR_FFPROBE_PATH"), os.Getenv("VIDEO_EDITOR_FFMPEG_PATH")
	if executable == "" || generator == "" {
		t.Skip("set VIDEO_EDITOR_FFPROBE_PATH and VIDEO_EDITOR_FFMPEG_PATH to test real media metadata")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	workspace, err := ffmpeg.NewWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := workspace.Close(); err != nil {
			t.Error(err)
		}
	})
	generate := func(name string, arguments ...string) string {
		t.Helper()
		result, err := workspace.Run(ctx, ffmpeg.Request{Executable: generator, Arguments: arguments, OutputName: name})
		if err != nil {
			t.Fatalf("generate %s: %v; %s", name, err, result.Log)
		}
		return result.OutputPath
	}
	read := func(path string) Metadata {
		t.Helper()
		before := mediaHash(t, path)
		got, err := Read(ctx, executable, path)
		if err != nil {
			t.Fatal(err)
		}
		if before != mediaHash(t, path) {
			t.Fatal("probing changed input media")
		}
		return got
	}
	source := generate("source espaço 試験.mp4",
		"-f", "lavfi", "-i", "testsrc2=size=96x66:rate=30000/1001",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000",
		"-f", "lavfi", "-i", "sine=frequency=880:sample_rate=48000",
		"-map", "0:v", "-map", "1:a", "-map", "2:a", "-t", "1.001",
		"-vf", "setsar=4/3", "-c:v", "mpeg4", "-c:a", "aac", "-metadata:s:a:0", "language=por")
	got := read(source)
	if len(got.Streams) != 3 || got.Duration == nil || *got.Duration < time.Second || *got.Duration > 1100*time.Millisecond || got.Size == nil || *got.Size <= 0 {
		t.Fatalf("incorrect container/streams: %#v", got)
	}
	video := got.Streams[0]
	if video.Codec != "mpeg4" || video.Video.Width != 96 || video.Video.Height != 66 || video.TimeBase == nil || *video.Video.NominalFrameRate != (Rational{Numerator: 30000, Denominator: 1001}) || *video.Video.AverageFrameRate != (Rational{Numerator: 30000, Denominator: 1001}) || *video.Video.SampleAspectRatio != (Rational{Numerator: 4, Denominator: 3}) {
		t.Fatalf("incorrect real video metadata: %#v, %#v", video, video.Video)
	}
	for position, audio := range got.Streams[1:] {
		if audio.Index != position+1 || audio.Type != "audio" || audio.Codec != "aac" || *audio.Audio.SampleRate != 48000 || audio.Audio.Channels != 1 {
			t.Fatalf("incorrect independent audio stream: %#v", audio)
		}
	}
	if got.Streams[1].Language != "por" {
		t.Fatal("audio language was lost")
	}
	rotated := read(generate("rotated.mp4", "-display_rotation:v:0", "90", "-i", source, "-map", "0", "-c", "copy"))
	if rotated.Streams[0].Video.RotationCCW == nil || *rotated.Streams[0].Video.RotationCCW != 90 || rotated.Streams[0].Video.DisplayMatrix == "" {
		t.Fatalf("missing actual display matrix: %#v", rotated.Streams[0].Video)
	}
	vfr := read(generate("variable.mp4", "-f", "lavfi", "-i", "testsrc2=size=64x64:rate=30", "-t", "1",
		"-vf", "select='lt(n,10)+not(mod(n,2))'", "-fps_mode", "vfr", "-c:v", "mpeg4"))
	if vfr.Streams[0].Video.AverageFrameRate == nil || vfr.Streams[0].Video.NominalFrameRate == nil || *vfr.Streams[0].Video.AverageFrameRate == *vfr.Streams[0].Video.NominalFrameRate {
		t.Fatalf("distinct nominal/average rates were lost: %#v", vfr.Streams[0].Video)
	}
	audioOnly := read(generate("audio.m4a", "-i", source, "-map", "0:a:0", "-c", "copy"))
	if len(audioOnly.Streams) != 1 || audioOnly.Streams[0].Audio == nil || audioOnly.Streams[0].Video != nil {
		t.Fatalf("audio-only metadata: %#v", audioOnly)
	}
	broken := filepath.Join(workspace.Directory(), "broken.mp4")
	if err := os.WriteFile(broken, []byte("not media"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(ctx, executable, broken); err == nil || !strings.Contains(err.Error(), "ffprobe failed") {
		t.Fatalf("invalid media should fail with a process diagnostic: %v", err)
	}
	t.Log("CFR/VFR, rational timing, non-square pixels, display matrix, two audio tracks, audio-only, Unicode paths, malformed media and unchanged input hashes passed")
}

func mediaHash(t *testing.T, path string) string {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		t.Fatal(err)
	}
	return string(hash.Sum(nil))
}
