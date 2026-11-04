package testmedia

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"
	"video-editor/internal/ffmpeg"
)

func DecodedMarkers(t *testing.T, ctx context.Context, w *ffmpeg.Workspace, executable, path, name string) [3][]time.Duration {
	t.Helper()
	var markers [3][]time.Duration
	for stream := range markers {
		markers[stream] = DecodedStreamMarkers(t, ctx, w, executable, path, name, stream)
	}
	return markers
}

func DecodedStreamMarkers(t *testing.T, ctx context.Context, w *ffmpeg.Workspace, executable, path, name string, stream int) []time.Duration {
	t.Helper()
	args := []string{"-v", "error", "-copyts", "-protocol_whitelist", "file", "-i", path, "-map", fmt.Sprintf("0:%d", stream)}
	trace := fmt.Sprintf("%s-%d.txt", name, stream)
	pattern := `lavfi.black_end=([0-9.]+)`
	if stream == 0 {
		args = append(args, "-vf", "blackdetect=d=0.01:pix_th=0.1:pic_th=0.95,metadata=print:key=lavfi.black_end:file="+trace, "-fps_mode", "passthrough")
	} else {
		args = append(args, "-af", "silencedetect=noise=-30dB:duration=0.01,ametadata=print:key=lavfi.silence_end:file="+trace)
		pattern = `lavfi.silence_end=([0-9.]+)`
	}
	args = append(args, "-f", "null")
	r, err := w.Run(ctx, ffmpeg.Request{Executable: executable, Arguments: args, OutputName: fmt.Sprintf("%s-%d.null", name, stream)})
	if err != nil || r.LogTruncated {
		t.Fatalf("decode markers: %v; truncated=%t; %s", err, r.LogTruncated, r.Log)
	}
	data, err := os.ReadFile(filepath.Join(w.Directory(), trace))
	if err != nil {
		t.Fatal(err)
	}
	var markers []time.Duration
	for _, match := range regexp.MustCompile(pattern).FindAllStringSubmatch(string(data), -1) {
		at, err := time.ParseDuration(match[1] + "s")
		if err != nil {
			t.Fatal(err)
		}
		markers = append(markers, at)
	}
	return markers
}
