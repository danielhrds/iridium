package ffmpeg

import (
	"context"
	"encoding/json"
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

const helperEnvironment = "VIDEO_EDITOR_TEST_FFMPEG"

func TestMain(m *testing.M) {
	if os.Getenv(helperEnvironment) == "1" {
		runHelper()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func runHelper() {
	arguments := os.Args[1:]
	if len(arguments) < 10 || !reflect.DeepEqual(arguments[:8], []string{"-hide_banner", "-nostdin", "-nostats", "-n", "-progress", "pipe:1", "-stats_period", "0.5"}) {
		os.Exit(24)
	}
	mode, output := arguments[8], arguments[len(arguments)-1]
	if err := os.WriteFile(output, []byte("partial output"), 0600); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(25)
	}
	fmt.Fprintln(os.Stderr, "helper diagnostic")
	switch mode {
	case "helper-arguments":
		data, _ := json.Marshal(arguments)
		os.WriteFile(output, data, 0600)
	case "helper-logs":
		fmt.Fprint(os.Stderr, strings.Repeat("x", logLimit*4), "last diagnostic\n")
	case "helper-environment":
		data, _ := json.Marshal(map[string]string{"report": os.Getenv("FFREPORT"), "keep": os.Getenv("VIDEO_EDITOR_TEST_KEEP")})
		os.WriteFile(output, data, 0600)
	case "helper-failure":
		fmt.Fprint(os.Stdout, "progress=end\n")
		os.Exit(17)
	case "helper-hang":
		fmt.Fprint(os.Stdout, "frame=1\nout_time_us=1000\nprogress=continue\n")
		time.Sleep(30 * time.Second)
		return
	case "helper-no-end":
		fmt.Fprint(os.Stdout, "frame=1\nprogress=continue\n")
		return
	case "helper-truncated":
		fmt.Fprint(os.Stdout, "progress=end")
		return
	case "helper-bad-progress":
		fmt.Fprint(os.Stdout, strings.Repeat("x", progressLineLimit+1))
		time.Sleep(30 * time.Second)
		return
	case "helper-many-updates":
		for frame := 1; frame <= 5000; frame++ {
			fmt.Fprintf(os.Stdout, "frame=%d\nprogress=continue\n", frame)
		}
	}
	fmt.Fprint(os.Stdout, "frame=5001\nout_time_us=1250000\ntotal_size=42\nspeed=1.25x\nprogress=end\n")
}

func newTestWorkspace(t *testing.T) *Workspace {
	t.Helper()
	workspace, err := NewWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := workspace.Close(); err != nil {
			t.Errorf("close workspace: %v", err)
		}
	})
	return workspace
}

func helperRequest(t *testing.T, mode string) Request {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return Request{Executable: executable, Arguments: []string{mode}, OutputName: "result espa\u00e7o \u8a66\u9a13.mp4"}
}

func assertRemoved(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("expected %q to be removed, got %v", path, err)
	}
}

func TestRunSuccessAndExplicitCleanup(t *testing.T) {
	t.Setenv(helperEnvironment, "1")
	workspace := newTestWorkspace(t)
	result, err := workspace.Run(context.Background(), helperRequest(t, "helper-success"))
	if err != nil {
		t.Fatal(err)
	}
	if result.ExitCode != 0 || result.PID == 0 || !result.Progress.Done || !strings.Contains(result.Log, "helper diagnostic") {
		t.Fatalf("incomplete execution result: %#v", result)
	}
	if _, err := os.Stat(result.OutputPath); err != nil {
		t.Fatalf("successful output was removed before validation: %v", err)
	}
	if err := workspace.Close(); err != nil {
		t.Fatal(err)
	}
	assertRemoved(t, workspace.Directory())
	for range workspace.Updates() {
	}
	if _, err := workspace.Run(context.Background(), helperRequest(t, "helper-success")); !errors.Is(err, ErrClosed) {
		t.Fatalf("closed workspace accepted another run: %v", err)
	}
}

func TestRunPreservesArguments(t *testing.T) {
	t.Setenv(helperEnvironment, "1")
	workspace := newTestWorkspace(t)
	request := helperRequest(t, "helper-arguments")
	request.Arguments = append(request.Arguments, "space in path", "\u8a66\u9a13", "a; echo unsafe", "$(unused)")
	result, err := workspace.Run(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(result.OutputPath)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got[8:len(got)-1], request.Arguments) || got[len(got)-1] != result.OutputPath {
		t.Fatalf("arguments changed: %q", got)
	}
}

func TestSlowProgressConsumer(t *testing.T) {
	t.Setenv(helperEnvironment, "1")
	workspace := newTestWorkspace(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	result, err := workspace.Run(ctx, helperRequest(t, "helper-many-updates"))
	if err != nil {
		t.Fatal(err)
	}
	if len(workspace.updates) != 1 || cap(workspace.updates) != 1 {
		t.Fatal("progress backlog was not bounded")
	}
	latest := <-workspace.Updates()
	if !latest.Done || latest.Frame == nil || *latest.Frame != 5001 || !result.Progress.Done {
		t.Fatalf("latest progress was lost: %#v", latest)
	}
}

func TestLongLogsDoNotAbortProcessing(t *testing.T) {
	t.Setenv(helperEnvironment, "1")
	workspace := newTestWorkspace(t)
	result, err := workspace.Run(context.Background(), helperRequest(t, "helper-logs"))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Log) != logLimit || !result.LogTruncated || !strings.HasSuffix(result.Log, "last diagnostic\n") {
		t.Fatal("recent logs were not retained within the limit")
	}
}

func TestInheritedReportIsRemoved(t *testing.T) {
	t.Setenv(helperEnvironment, "1")
	t.Setenv("FFREPORT", "file=outside-the-workspace.log")
	t.Setenv("VIDEO_EDITOR_TEST_KEEP", "kept")
	workspace := newTestWorkspace(t)
	result, err := workspace.Run(context.Background(), helperRequest(t, "helper-environment"))
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(result.OutputPath)
	if err != nil {
		t.Fatal(err)
	}
	var environment map[string]string
	if err := json.Unmarshal(data, &environment); err != nil || environment["report"] != "" || environment["keep"] != "kept" {
		t.Fatalf("incorrect subprocess environment: %s, %v", data, err)
	}
	if os.Getenv("FFREPORT") != "file=outside-the-workspace.log" {
		t.Fatal("parent environment was modified")
	}
}

func TestProcessFailureCleansOnlyOwnedFiles(t *testing.T) {
	t.Setenv(helperEnvironment, "1")
	workspace := newTestWorkspace(t)
	outside := filepath.Join(filepath.Dir(workspace.Directory()), "existing source.mp4")
	if err := os.WriteFile(outside, []byte("preserve"), 0600); err != nil {
		t.Fatal(err)
	}
	result, err := workspace.Run(context.Background(), helperRequest(t, "helper-failure"))
	var exitError *exec.ExitError
	if !errors.As(err, &exitError) || result.ExitCode != 17 || !strings.Contains(result.Log, "helper diagnostic") {
		t.Fatalf("missing process failure: %#v, %v", result, err)
	}
	assertRemoved(t, workspace.Directory())
	if data, err := os.ReadFile(outside); err != nil || string(data) != "preserve" {
		t.Fatalf("existing source was changed: %q, %v", data, err)
	}
}

func TestStartFailureAndCancelledContextCleanWorkspace(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		t.Run(fmt.Sprint(cancelled), func(t *testing.T) {
			workspace := newTestWorkspace(t)
			request := helperRequest(t, "helper-success")
			request.Executable = filepath.Join(workspace.Directory(), "missing.exe")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if cancelled {
				cancel()
			}
			result, err := workspace.Run(ctx, request)
			if err == nil || result.PID != 0 || result.ExitCode != -1 {
				t.Fatalf("expected startup failure: %#v, %v", result, err)
			}
			if cancelled && !errors.Is(err, context.Canceled) {
				t.Fatalf("lost cancellation reason: %v", err)
			}
			assertRemoved(t, workspace.Directory())
		})
	}
}

func TestMalformedProgressCleansWorkspace(t *testing.T) {
	t.Setenv(helperEnvironment, "1")
	for _, mode := range []string{"helper-no-end", "helper-truncated", "helper-bad-progress"} {
		t.Run(mode, func(t *testing.T) {
			workspace := newTestWorkspace(t)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_, err := workspace.Run(ctx, helperRequest(t, mode))
			if !errors.Is(err, ErrProgress) {
				t.Fatalf("expected progress protocol failure, got %v", err)
			}
			assertRemoved(t, workspace.Directory())
		})
	}
}

func TestValidatePreservesExistingOutput(t *testing.T) {
	workspace := newTestWorkspace(t)
	request := helperRequest(t, "helper-success")
	output := filepath.Join(workspace.Directory(), request.OutputName)
	if err := os.WriteFile(output, []byte("valid existing output"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := workspace.Run(context.Background(), request); err == nil {
		t.Fatal("accepted an existing output")
	}
	if data, err := os.ReadFile(output); err != nil || string(data) != "valid existing output" {
		t.Fatalf("existing output was changed: %q, %v", data, err)
	}
}

func TestRejectUnsafeRequest(t *testing.T) {
	for _, output := range []string{"", ".", "..", "../outside.mp4", "nested/output.mp4"} {
		t.Run(output, func(t *testing.T) {
			workspace := newTestWorkspace(t)
			request := helperRequest(t, "helper-success")
			request.OutputName = output
			if _, err := workspace.Run(context.Background(), request); err == nil {
				t.Fatal("accepted a non-local output filename")
			}
		})
	}
	for _, option := range []string{"-y", "-n", "-progress", "-progress=pipe:2", "-stdin", "-nostdin", "-stats", "-nostats", "-stats_period", "-report"} {
		t.Run(option, func(t *testing.T) {
			workspace := newTestWorkspace(t)
			request := helperRequest(t, "helper-success")
			request.Arguments = []string{option}
			if _, err := workspace.Run(context.Background(), request); err == nil {
				t.Fatal("accepted a managed control option")
			}
		})
	}
	workspace := newTestWorkspace(t)
	if _, err := workspace.Run(context.Background(), Request{Executable: "ffmpeg", OutputName: "result.mp4"}); err == nil {
		t.Fatal("accepted an executable resolved relative to the working directory")
	}
}

func TestCleanupRefusesReplacedDirectoryAndCanRetry(t *testing.T) {
	workspace := newTestWorkspace(t)
	directory, original := workspace.Directory(), workspace.Directory()+"-original"
	if err := os.Rename(directory, original); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(directory, 0700); err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(directory, "foreign.txt")
	if err := os.WriteFile(foreign, []byte("preserve"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := workspace.Close(); !errors.Is(err, ErrCleanup) {
		t.Fatalf("expected explicit cleanup failure: %v", err)
	}
	if data, err := os.ReadFile(foreign); err != nil || string(data) != "preserve" {
		t.Fatal("replaced directory was deleted")
	}
	if _, err := workspace.Run(context.Background(), helperRequest(t, "helper-success")); !errors.Is(err, ErrClosed) {
		t.Fatalf("retired workspace accepted another run: %v", err)
	}
	if err := os.Remove(foreign); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(directory); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(original, directory); err != nil {
		t.Fatal(err)
	}
	if err := workspace.Close(); err != nil {
		t.Fatal(err)
	}
	assertRemoved(t, directory)
}

type runningTest struct {
	done   chan struct{}
	cancel context.CancelFunc
	result Result
	err    error
}

func startHangingTest(t *testing.T, workspace *Workspace) *runningTest {
	t.Helper()
	t.Setenv(helperEnvironment, "1")
	return startRunningTest(t, workspace, helperRequest(t, "helper-hang"))
}

func startRunningTest(t *testing.T, workspace *Workspace, request Request) *runningTest {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	job := &runningTest{done: make(chan struct{}), cancel: cancel}
	go func() {
		job.result, job.err = workspace.Run(ctx, request)
		close(job.done)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-job.done:
		case <-time.After(5 * time.Second):
			t.Error("test process did not stop")
		}
	})
	for {
		select {
		case progress := <-workspace.Updates():
			if progress.Frame != nil && *progress.Frame > 0 {
				return job
			}
		case <-job.done:
			t.Fatalf("process stopped before readiness: %v", job.err)
		case <-ctx.Done():
			t.Fatal("process did not publish initial progress")
		}
	}
}

func cancelRunningTest(t *testing.T, job *runningTest) {
	t.Helper()
	job.cancel()
	select {
	case <-job.done:
	case <-time.After(5 * time.Second):
		t.Fatal("cancellation did not finish")
	}
	if !errors.Is(job.err, context.Canceled) || job.result.PID == 0 {
		t.Fatalf("incorrect cancellation result: %#v, %v", job.result, job.err)
	}
}

func TestCancelRunningProcessAndRejectConcurrentUse(t *testing.T) {
	workspace := newTestWorkspace(t)
	job := startHangingTest(t, workspace)
	if err := workspace.Close(); !errors.Is(err, ErrBusy) {
		t.Fatalf("closed an active workspace: %v", err)
	}
	if _, err := workspace.Run(context.Background(), helperRequest(t, "helper-success")); !errors.Is(err, ErrBusy) {
		t.Fatalf("accepted concurrent execution: %v", err)
	}
	cancelRunningTest(t, job)
	assertRemoved(t, workspace.Directory())
}

func TestRunningProcessDeadline(t *testing.T) {
	t.Setenv(helperEnvironment, "1")
	workspace := newTestWorkspace(t)
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	_, err := workspace.Run(ctx, helperRequest(t, "helper-hang"))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("lost operation deadline: %v", err)
	}
	assertRemoved(t, workspace.Directory())
}
