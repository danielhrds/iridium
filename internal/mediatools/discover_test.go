package mediatools

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func toolFilename(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func discoveryFixture(t *testing.T, directory, name string) string {
	t.Helper()
	if err := os.MkdirAll(directory, 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, toolFilename(name))
	if err := os.WriteFile(path, []byte("discovery fixture; never executed"), 0755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDiscoveryPrecedence(t *testing.T) {
	root := t.TempDir()
	applicationDirectory := filepath.Join(root, "application")
	packaged := discoveryFixture(t, applicationDirectory, "ffmpeg")
	pathDirectory := filepath.Join(root, "path")
	fromPath := discoveryFixture(t, pathDirectory, "ffmpeg")
	explicit := discoveryFixture(t, filepath.Join(root, "espa\u00e7o \u8a66\u9a13"), "custom")
	t.Setenv("PATH", pathDirectory)

	for _, test := range []struct {
		name, explicit, directory, want string
	}{
		{"explicit before packaged and PATH", explicit, applicationDirectory, explicit},
		{"packaged before PATH", "", applicationDirectory, packaged},
		{"PATH fallback", "", filepath.Join(root, "no application tools"), fromPath},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := findTool("ffmpeg", test.explicit, test.directory)
			if err != nil || got != test.want {
				t.Fatalf("got %q, %v; want %q", got, err, test.want)
			}
		})
	}
}

func TestInvalidExplicitPathDoesNotFallBack(t *testing.T) {
	directory := t.TempDir()
	discoveryFixture(t, directory, "ffmpeg")
	t.Setenv("PATH", directory)
	_, err := findTool("ffmpeg", filepath.Join(directory, "missing.exe"), directory)
	if err == nil || !strings.Contains(err.Error(), "-ffmpeg") || !strings.Contains(err.Error(), "unusable") {
		t.Fatalf("expected an actionable explicit-path failure, got %v", err)
	}
}

func TestInvalidPackagedToolDoesNotFallBack(t *testing.T) {
	applicationDirectory := t.TempDir()
	if err := os.Mkdir(filepath.Join(applicationDirectory, toolFilename("ffmpeg")), 0755); err != nil {
		t.Fatal(err)
	}
	pathDirectory := t.TempDir()
	discoveryFixture(t, pathDirectory, "ffmpeg")
	t.Setenv("PATH", pathDirectory)
	if _, err := findTool("ffmpeg", "", applicationDirectory); err == nil {
		t.Fatal("silently fell back from an unusable packaged tool")
	}
}

func TestMissingTool(t *testing.T) {
	t.Setenv("PATH", "")
	_, err := findTool("ffprobe", "", t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "-ffprobe") || !strings.Contains(err.Error(), "install") {
		t.Fatalf("expected installation guidance, got %v", err)
	}
}

func TestExplicitRelativePath(t *testing.T) {
	directory := t.TempDir()
	want := discoveryFixture(t, directory, "ffmpeg")
	t.Chdir(directory)
	t.Setenv("PATH", "")
	got, err := findTool("ffmpeg", toolFilename("ffmpeg"), t.TempDir())
	if err != nil || got != want {
		t.Fatalf("got %q, %v; want %q", got, err, want)
	}
}

func TestRejectImplicitCurrentDirectory(t *testing.T) {
	directory := t.TempDir()
	discoveryFixture(t, directory, "ffmpeg")
	t.Chdir(directory)
	t.Setenv("PATH", ".")
	t.Setenv("GODEBUG", "execerrdot=1")
	_, err := findTool("ffmpeg", "", t.TempDir())
	if !errors.Is(err, exec.ErrDot) {
		t.Fatalf("expected current-directory lookup rejection, got %v", err)
	}
}

func TestResolveSkipsInspection(t *testing.T) {
	directory := t.TempDir()
	ffprobe := discoveryFixture(t, directory, "ffprobe")
	ffmpeg := discoveryFixture(t, directory, "ffmpeg")
	gotProbe, err := ResolveFFprobe(ffprobe)
	if err != nil || gotProbe != ffprobe {
		t.Fatalf("ResolveFFprobe: got %q, %v; want %q", gotProbe, err, ffprobe)
	}
	gotFFmpeg, err := ResolveFFmpeg(ffmpeg)
	if err != nil || gotFFmpeg != ffmpeg {
		t.Fatalf("ResolveFFmpeg: got %q, %v; want %q", gotFFmpeg, err, ffmpeg)
	}
}
