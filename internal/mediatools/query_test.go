package mediatools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const helperEnvironment = "VIDEO_EDITOR_TEST_MEDIA_TOOL"

func TestMain(m *testing.M) {
	if mode := os.Getenv(helperEnvironment); mode != "" {
		runHelper(mode)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func runHelper(mode string) {
	switch mode {
	case "arguments":
		json.NewEncoder(os.Stdout).Encode(os.Args[1:])
		return
	case "hang":
		time.Sleep(30 * time.Second)
		return
	case "overflow":
		chunk := strings.Repeat("x", queryOutputLimit/2+1)
		fmt.Fprint(os.Stdout, chunk)
		fmt.Fprint(os.Stderr, chunk)
		return
	case "failure":
		fmt.Fprint(os.Stderr, "required library missing: ", strings.Repeat("x", errorOutputLimit*2))
		os.Exit(23)
	}
	name, version := "ffmpeg", "N-123-gabc"
	if strings.HasPrefix(filepath.Base(os.Args[0]), "ffprobe") {
		name, version = "ffprobe", "6.1-full_build-test"
	}
	if len(os.Args) != 3 || os.Args[1] != "-hide_banner" {
		os.Exit(24)
	}
	switch os.Args[2] {
	case "-version":
		if mode == "wrong tool" {
			fmt.Println("other-tool version 1.0")
			return
		}
		fmt.Printf("%s version %s\nconfiguration: --enable-gpl\n", name, version)
	case "-L":
		if mode != "empty license" {
			fmt.Printf("%s is free software; GNU GPL version 3 or later.\n", name)
		}
	case "-codecs":
		if mode == "bad table" {
			fmt.Println("unexpected response")
			return
		}
		fmt.Print(codecFixture)
	case "-encoders":
		fmt.Print(encoderFixture)
	case "-decoders":
		fmt.Print(decoderFixture)
	case "-demuxers":
		fmt.Print(demuxerFixture)
	case "-muxers":
		fmt.Print(muxerFixture)
	default:
		os.Exit(25)
	}
}

func testExecutable(t *testing.T) string {
	t.Helper()
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func helperPaths(t *testing.T) Paths {
	t.Helper()
	directory := filepath.Join(t.TempDir(), "tools espa\u00e7o \u8a66\u9a13")
	if err := os.Mkdir(directory, 0755); err != nil {
		t.Fatal(err)
	}
	paths := Paths{FFmpeg: filepath.Join(directory, toolFilename("ffmpeg")), FFprobe: filepath.Join(directory, toolFilename("ffprobe"))}
	for _, path := range []string{paths.FFmpeg, paths.FFprobe} {
		func() {
			input, err := os.Open(testExecutable(t))
			if err != nil {
				t.Fatal(err)
			}
			defer input.Close()
			output, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0755)
			if err != nil {
				t.Fatal(err)
			}
			_, copyErr := io.Copy(output, input)
			closeErr := output.Close()
			if copyErr != nil || closeErr != nil {
				t.Fatalf("copy helper: %v; close: %v", copyErr, closeErr)
			}
		}()
	}
	return paths
}

func TestQueryPreservesArguments(t *testing.T) {
	t.Setenv(helperEnvironment, "arguments")
	want := []string{"-hide_banner", "path with spaces", "\u8a66\u9a13", "a; echo unsafe", "$(unused)"}
	output, err := query(context.Background(), testExecutable(t), want...)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	if err := json.Unmarshal(output, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("arguments changed: got %q, want %q", got, want)
	}
}

func TestQueryDeadline(t *testing.T) {
	t.Setenv(helperEnvironment, "hang")
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, err := query(ctx, testExecutable(t))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline error, got %v", err)
	}
	if time.Since(started) > 4*time.Second {
		t.Fatal("query did not terminate promptly")
	}
}

func TestQueryCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := query(ctx, testExecutable(t))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}

func TestQueryCombinedOutputLimit(t *testing.T) {
	t.Setenv(helperEnvironment, "overflow")
	_, err := query(context.Background(), testExecutable(t))
	if err == nil || !strings.Contains(err.Error(), "query output limit") {
		t.Fatalf("expected combined stdout/stderr limit error, got %v", err)
	}
}

func TestQueryFailureDiagnostics(t *testing.T) {
	t.Setenv(helperEnvironment, "failure")
	_, err := query(context.Background(), testExecutable(t))
	if err == nil || !strings.Contains(err.Error(), "required library missing") || !strings.Contains(err.Error(), "truncated") {
		t.Fatalf("missing subprocess diagnostic: %v", err)
	}
	if len(err.Error()) > errorOutputLimit+1024 {
		t.Fatalf("unbounded error output: %d bytes", len(err.Error()))
	}
}

func TestInspect(t *testing.T) {
	paths := helperPaths(t)
	t.Run("complete report with distinct tool versions", func(t *testing.T) {
		t.Setenv(helperEnvironment, "normal")
		report, err := Inspect(context.Background(), paths)
		if err != nil {
			t.Fatal(err)
		}
		if report.FFmpeg.Path != paths.FFmpeg || report.FFprobe.Path != paths.FFprobe || report.FFmpeg.Version != "N-123-gabc" || report.FFprobe.Version != "6.1-full_build-test" {
			t.Fatalf("incorrect tool identities: %#v", report)
		}
		if report.FFmpeg.Configuration != "--enable-gpl" || !strings.Contains(report.FFprobe.License, "GPL") {
			t.Fatalf("missing build/license metadata: %#v", report)
		}
		if len(report.Capabilities.Codecs) != 2 || len(report.Capabilities.Encoders) != 2 || len(report.Capabilities.Decoders) != 2 || len(report.Capabilities.Demuxers) != 2 || len(report.Capabilities.Muxers) != 2 {
			t.Fatalf("incomplete capabilities: %#v", report.Capabilities)
		}
	})
	for _, test := range []struct{ mode, diagnostic string }{
		{"wrong tool", "version header"},
		{"empty license", "empty license response"},
		{"bad table", "-codecs response"},
	} {
		t.Run(test.mode, func(t *testing.T) {
			t.Setenv(helperEnvironment, test.mode)
			_, err := Inspect(context.Background(), paths)
			if err == nil || !strings.Contains(err.Error(), test.diagnostic) {
				t.Fatalf("expected %q diagnostic, got %v", test.diagnostic, err)
			}
		})
	}
}

func TestQueryUnusableExecutable(t *testing.T) {
	path := filepath.Join(t.TempDir(), toolFilename("broken"))
	if err := os.WriteFile(path, []byte("not a native executable"), 0755); err != nil {
		t.Fatal(err)
	}
	_, err := query(context.Background(), path, "-version")
	if err == nil || !strings.Contains(err.Error(), "check the executable") {
		t.Fatalf("expected executable guidance, got %v", err)
	}
}
