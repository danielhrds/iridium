package encodercaps

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"video-editor/internal/mediatools"
)

func TestEncoderDetectionIntegration(t *testing.T) {
	tools := mediatools.Paths{FFmpeg: os.Getenv("VIDEO_EDITOR_FFMPEG_PATH"), FFprobe: os.Getenv("VIDEO_EDITOR_FFPROBE_PATH")}
	if tools.FFmpeg == "" || tools.FFprobe == "" {
		t.Skip("set VIDEO_EDITOR_FFMPEG_PATH and VIDEO_EDITOR_FFPROBE_PATH")
	}
	directory := t.TempDir()
	for _, variable := range []string{"TEMP", "TMP", "TMPDIR"} {
		t.Setenv(variable, directory)
	}
	ctx, cancel := context.WithTimeout(context.Background(), detectionTimeout+5*time.Second)
	defer cancel()
	started := time.Now()
	report, err := Detect(ctx, tools, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Encoders) != len(supportedEncoders) {
		t.Fatal("incomplete encoder report")
	}
	for _, support := range report.Encoders {
		t.Logf("%s: compiled=%t available=%t %s", support.Name, support.Compiled, support.Available, support.Reason)
		if support.Available && (!support.Compiled || support.Reason != "") {
			t.Fatal("invalid positive result:", support)
		}
		if !support.Available && support.Reason == "" {
			t.Fatal("missing unavailability reason:", support)
		}
		if !support.Hardware && !support.Available {
			t.Fatal("required software encoder did not pass:", support)
		}
	}
	t.Logf("Detection completed in %s", time.Since(started))
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "video-editor-") {
			t.Fatal("encoder probe workspace survived:", entry.Name())
		}
	}
	if err := validateEncoder(ctx, tools, Encoder{Name: "libx264", Codec: "av1"}); err == nil || !strings.Contains(err.Error(), "unexpected codec") {
		t.Fatalf("wrong bitstream codec was accepted: %v", err)
	}
}
