package ffmpeg

import (
	"errors"
	"syscall"
	"testing"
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
