package ffmpeg

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

func assertProcessExited(t *testing.T, pid int) {
	t.Helper()
	handle, err := syscall.OpenProcess(syscall.SYNCHRONIZE, false, uint32(pid))
	const errorInvalidParameter = syscall.Errno(87)
	if errors.Is(err, errorInvalidParameter) {
		return
	}
	if err != nil {
		t.Fatalf("inspect process %d: %v", pid, err)
	}
	defer syscall.CloseHandle(handle)
	state, err := syscall.WaitForSingleObject(handle, 0)
	if err != nil || state != syscall.WAIT_OBJECT_0 {
		t.Fatalf("process %d survived cancellation: state=%d, error=%v", pid, state, err)
	}
}

func TestWindowsCancellationReapsProcess(t *testing.T) {
	workspace := newTestWorkspace(t)
	job := startHangingTest(t, workspace)
	cancelRunningTest(t, job)
	assertProcessExited(t, job.result.PID)
}

const abruptExitDirectory = "VIDEO_EDITOR_TEST_ABRUPT_FFMPEG_EXIT"

func TestWindowsFFmpegExitsWithOwner(t *testing.T) {
	ffmpeg := os.Getenv("VIDEO_EDITOR_FFMPEG_PATH")
	if ffmpeg == "" {
		t.Skip("set VIDEO_EDITOR_FFMPEG_PATH to run real FFmpeg lifecycle checks")
	}
	if dir := os.Getenv(abruptExitDirectory); dir != "" {
		workspace, err := NewWorkspace(dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := workspace.Close(); err != nil {
				t.Error(err)
			}
		})
		recording := startRunningTest(t, workspace, Request{
			Executable: ffmpeg,
			Arguments:  []string{"-re", "-f", "lavfi", "-i", "testsrc2=size=64x64:rate=12", "-t", "12", "-an", "-c:v", "mpeg4", "-flush_packets", "1"},
			OutputName: "unfinished.mkv",
		})
		if err := os.WriteFile(filepath.Join(dir, "recording"), nil, 0600); err != nil {
			t.Fatal(err)
		}
		<-recording.done
		t.Fatalf("FFmpeg finished before its owner was interrupted: %v", recording.err)
	}

	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	owner := exec.CommandContext(ctx, executable, "-test.run=^TestWindowsFFmpegExitsWithOwner$", "-test.v")
	configureCommand(owner)
	owner.Env = append(os.Environ(), abruptExitDirectory+"="+dir)
	owner.WaitDelay = time.Second
	var log bytes.Buffer
	owner.Stdout, owner.Stderr = &log, &log
	if err := owner.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var waitErr error
	go func() {
		waitErr = owner.Wait()
		close(done)
	}()
	defer func() {
		_ = owner.Process.Kill()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("FFmpeg owner did not exit during cleanup")
		}
	}()

	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		if _, err := os.Stat(filepath.Join(dir, "recording")); err == nil {
			break
		}
		select {
		case <-done:
			t.Fatalf("owner exited before recording: %v; %s", waitErr, log.String())
		case <-ctx.Done():
			t.Fatal("FFmpeg did not start recording")
		case <-ticker.C:
		}
	}
	handle := openRecordingProcess(t, owner.Process.Pid, filepath.Base(ffmpeg))
	defer syscall.CloseHandle(handle)
	defer func() {
		if state, _ := syscall.WaitForSingleObject(handle, 0); state == syscall.WAIT_TIMEOUT {
			_ = syscall.TerminateProcess(handle, 1)
			_, _ = syscall.WaitForSingleObject(handle, 5000)
		}
	}()
	partial, err := filepath.Glob(filepath.Join(dir, "video-editor-*", "unfinished.mkv"))
	if err != nil || len(partial) != 1 {
		t.Fatalf("expected one in-progress output: %v, %v", partial, err)
	}
	if info, err := os.Stat(partial[0]); err != nil || info.Size() <= 0 {
		t.Fatalf("FFmpeg had not written its candidate: %v", err)
	}
	if state, err := syscall.WaitForSingleObject(handle, 0); err != nil || state != syscall.WAIT_TIMEOUT {
		t.Fatalf("FFmpeg was not active before owner termination: state=%d, error=%v", state, err)
	}
	if err := owner.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-done
	if waitErr == nil {
		t.Fatal("expected abrupt owner exit")
	}
	if state, err := syscall.WaitForSingleObject(handle, 1500); err != nil || state != syscall.WAIT_OBJECT_0 {
		t.Fatalf("FFmpeg survived its owner: state=%d, error=%v", state, err)
	}
	t.Log("Windows ended the active FFmpeg recording when its owner was terminated")
}

func openRecordingProcess(t *testing.T, ownerPID int, executable string) syscall.Handle {
	t.Helper()
	snapshot, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.CloseHandle(snapshot)
	var entry syscall.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err = syscall.Process32First(snapshot, &entry); err == nil; err = syscall.Process32Next(snapshot, &entry) {
		if int(entry.ParentProcessID) == ownerPID && strings.EqualFold(syscall.UTF16ToString(entry.ExeFile[:]), executable) {
			handle, err := syscall.OpenProcess(syscall.SYNCHRONIZE|syscall.PROCESS_TERMINATE, false, entry.ProcessID)
			if err != nil {
				t.Fatal(err)
			}
			return handle
		}
	}
	t.Fatalf("could not find the FFmpeg child of process %d: %v", ownerPID, err)
	return 0
}
