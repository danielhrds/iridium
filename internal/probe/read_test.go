package probe

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const helperEnvironment = "VIDEO_EDITOR_TEST_PROBE"

func TestMain(m *testing.M) {
	if mode := os.Getenv(helperEnvironment); mode != "" {
		switch mode {
		case "normal":
			want := []string{"-v", "error", "-protocol_whitelist", "file", "-of", "json", "-show_data_hash", "sha256", "-show_entries", entries, "-i", os.Getenv("VIDEO_EDITOR_TEST_PROBE_INPUT")}
			if !reflect.DeepEqual(os.Args[1:], want) || os.Getenv("FFREPORT") != "" {
				fmt.Fprint(os.Stderr, "unexpected arguments or report environment")
				os.Exit(24)
			}
			fmt.Print(metadataFixture)
		case "hang":
			time.Sleep(30 * time.Second)
		case "overflow":
			fmt.Print(strings.Repeat("x", outputLimit+1))
		case "failure":
			fmt.Fprint(os.Stderr, "invalid media: ", strings.Repeat("x", logLimit+100))
			os.Exit(23)
		case "invalid JSON":
			fmt.Print("{broken")
		case "large log":
			fmt.Fprint(os.Stderr, strings.Repeat("x", logLimit*2))
			fmt.Print(metadataFixture)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func probeInputs(t *testing.T) (string, string) {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "espaço 試験 ; & ' media.mp4")
	if err := os.WriteFile(path, []byte("synthetic helper input"), 0600); err != nil {
		t.Fatal(err)
	}
	return executable, path
}

func TestRead(t *testing.T) {
	executable, path := probeInputs(t)
	t.Setenv(helperEnvironment, "normal")
	t.Setenv("VIDEO_EDITOR_TEST_PROBE_INPUT", path)
	t.Setenv("FFREPORT", "file=must-not-be-created.log")
	got, err := Read(context.Background(), executable, path)
	if err != nil || got.Path != path || len(got.Streams) != 4 {
		t.Fatalf("read metadata: %#v, %v", got, err)
	}
	if os.Getenv("FFREPORT") == "" {
		t.Fatal("parent environment was modified")
	}
}

func TestReadFailures(t *testing.T) {
	executable, path := probeInputs(t)
	for _, test := range []struct{ mode, diagnostic string }{
		{"overflow", "output limit"}, {"failure", "invalid media"}, {"invalid JSON", "invalid ffprobe metadata"},
	} {
		t.Run(test.mode, func(t *testing.T) {
			t.Setenv(helperEnvironment, test.mode)
			_, err := Read(context.Background(), executable, path)
			if err == nil || !strings.Contains(err.Error(), test.diagnostic) || len(err.Error()) > logLimit+1024 {
				t.Fatalf("incorrect bounded diagnostic: %v", err)
			}
			if test.mode == "failure" {
				var exit *exec.ExitError
				if !errors.As(err, &exit) || exit.ExitCode() != 23 || !strings.Contains(err.Error(), "truncated") {
					t.Fatalf("missing process exit details: %v", err)
				}
			}
		})
	}
	t.Run("large log", func(t *testing.T) {
		t.Setenv(helperEnvironment, "large log")
		if _, err := Read(context.Background(), executable, path); err != nil {
			t.Fatal(err)
		}
	})
	for _, test := range []struct{ executable, path string }{
		{"relative-ffprobe", path}, {executable, filepath.Dir(path)},
		{executable, path + ".missing"}, {executable + ".missing", path},
	} {
		if _, err := Read(context.Background(), test.executable, test.path); err == nil {
			t.Fatalf("accepted unusable executable/input: %#v", test)
		}
	}
}

func TestReadCancellation(t *testing.T) {
	executable, path := probeInputs(t)
	t.Setenv(helperEnvironment, "hang")
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	started := time.Now()
	if _, err := Read(ctx, executable, path); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline, got %v", err)
	}
	if time.Since(started) > 4*time.Second {
		t.Fatal("ffprobe did not terminate promptly")
	}
	ctx, cancel = context.WithCancel(context.Background())
	cancel()
	if _, err := Read(ctx, executable, path); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}
