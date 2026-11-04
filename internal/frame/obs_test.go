package frame

import (
	"context"
	"crypto/sha256"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"video-editor/internal/mediatools"
	"video-editor/internal/probe"
)

func TestPNGOBS(t *testing.T) {
	path := os.Getenv("VIDEO_EDITOR_PNG_OBS")
	if path == "" {
		t.Skip("set VIDEO_EDITOR_PNG_OBS for a read-only recording check")
	}
	tools := mediatools.Paths{FFmpeg: os.Getenv("VIDEO_EDITOR_FFMPEG_PATH"), FFprobe: os.Getenv("VIDEO_EDITOR_FFPROBE_PATH")}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	hash := func() [32]byte {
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
		return [32]byte(digest.Sum(nil))
	}
	original := hash()
	metadata, err := probe.Read(ctx, tools.FFprobe, path)
	if err != nil {
		t.Fatal(err)
	}
	if metadata.Duration == nil {
		t.Fatal("recording has no duration")
	}
	stream := -1
	for _, s := range metadata.Streams {
		if s.Video != nil && !s.Video.AttachedPicture {
			stream = s.Index
			break
		}
	}
	for _, at := range []time.Duration{0, 12401 * time.Millisecond, *metadata.Duration} {
		started := time.Now()
		result, err := Export(ctx, tools, Request{Source: metadata, Stream: stream, Position: at}, filepath.Join(t.TempDir(), "recording.png"))
		if err != nil {
			t.Fatal(err)
		}
		elapsed := time.Since(started)
		file, err := os.Open(result.Path)
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(file)
		file.Close()
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("source=%s PNG=%dx%d elapsed=%s selected timestamp=%d/%d", at, img.Bounds().Dx(), img.Bounds().Dy(), elapsed, result.Timestamp.Ticks, result.Timestamp.TimeBase.Denominator)
	}
	if hash() != original {
		t.Fatal("PNG extraction changed the OBS source")
	}
}
