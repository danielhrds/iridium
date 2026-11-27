// Package require checks the prerequisites of the standard media tests.
package require

import (
	"os"
	"testing"

	"video-editor/internal/mediatools"
)

const requireMedia = "VIDEO_EDITOR_REQUIRE_MEDIA"

// AllowMissing keeps shared prerequisites skippable for an opt-in test.
func AllowMissing(t *testing.T) {
	t.Helper()
	if os.Getenv(requireMedia) == "1" {
		t.Setenv(requireMedia, "")
	}
}

func Tools(t *testing.T) mediatools.Paths {
	t.Helper()
	return mediatools.Paths{FFmpeg: FFmpeg(t), FFprobe: FFprobe(t)}
}

func FFmpeg(t *testing.T) string {
	t.Helper()
	return requirePath(t, "VIDEO_EDITOR_FFMPEG_PATH", "ffmpeg")
}

func FFprobe(t *testing.T) string {
	t.Helper()
	return requirePath(t, "VIDEO_EDITOR_FFPROBE_PATH", "ffprobe")
}

func MPV(t *testing.T) string {
	t.Helper()
	return requirePath(t, "VIDEO_EDITOR_MPV_DLL", "libmpv-2.dll")
}

func SmokeVideo(t *testing.T) string {
	t.Helper()
	return requirePath(t, "VIDEO_EDITOR_SMOKE_VIDEO", "the smoke-test video")
}

func Fixture(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		missing(t, `media fixture is unavailable at %q. Restore the missing file or generate the fixture set from the repository root with .\scripts\media-fixtures.ps1 generate -OutputDirectory .cache\media-fixtures\fnd07-final -FFmpegExecutable .\bin\ffmpeg.exe -FFprobeExecutable .\bin\ffprobe.exe (the output directory must be absent)`, path)
	}
}

func requirePath(t *testing.T, variable, description string) string {
	t.Helper()
	path := os.Getenv(variable)
	if path == "" {
		missing(t, "set %s to the path to %s", variable, description)
	}
	return path
}

func missing(t *testing.T, format string, args ...any) {
	t.Helper()
	if os.Getenv(requireMedia) == "1" {
		t.Fatalf(format, args...)
	}
	t.Skipf(format, args...)
}
