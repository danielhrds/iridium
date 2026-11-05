package exportqueue

import (
	"context"
	"errors"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"video-editor/internal/encodercaps"
	"video-editor/internal/ffmpeg"
	"video-editor/internal/mediatools"
)

func TestHardwareProcessCancellationIntegration(t *testing.T) {
	tools := mediatools.Paths{FFmpeg: os.Getenv("VIDEO_EDITOR_FFMPEG_PATH"), FFprobe: os.Getenv("VIDEO_EDITOR_FFPROBE_PATH")}
	if tools.FFmpeg == "" || tools.FFprobe == "" {
		t.Skip("set VIDEO_EDITOR_FFMPEG_PATH and VIDEO_EDITOR_FFPROBE_PATH")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	report, err := encodercaps.Detect(ctx, tools, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, support := range report.Encoders {
		if !support.Hardware {
			continue
		}
		t.Run(support.Name, func(t *testing.T) {
			if !support.Available {
				t.Skip(strings.Split(support.Reason, "\n")[0])
			}
			workspace, err := ffmpeg.NewWorkspace(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			finished := make(chan struct{})
			var result ffmpeg.Result
			var runErr error
			go func() {
				result, runErr = workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{"-re", "-f", "lavfi", "-i", "testsrc2=size=640x360:rate=30", "-c:v", support.Name, "-pix_fmt", "nv12", "-f", "matroska"}, OutputName: "cancelled.mkv"})
				close(finished)
			}()
			t.Cleanup(func() {
				cancel()
				select {
				case <-finished:
				case <-time.After(5 * time.Second):
					t.Error("GPU process survived test cleanup")
					return
				}
				if err := workspace.Close(); err != nil {
					t.Error(err)
				}
			})
			ready := false
			for !ready {
				select {
				case progress := <-workspace.Updates():
					ready = progress.Frame != nil && *progress.Frame > 0
				case <-finished:
					t.Fatalf("GPU stopped before publishing encoded frames: %v; %s", runErr, result.Log)
				case <-ctx.Done():
					t.Fatal("GPU did not publish encoded frames before the deadline")
				}
			}
			cancel()
			select {
			case <-finished:
			case <-time.After(5 * time.Second):
				t.Fatal("GPU cancellation did not finish")
			}
			if !errors.Is(runErr, context.Canceled) || result.PID == 0 {
				t.Fatalf("GPU process cancellation: pid=%d, error=%v", result.PID, runErr)
			}
			const errorInvalidParameter = syscall.Errno(87)
			handle, err := syscall.OpenProcess(syscall.SYNCHRONIZE, false, uint32(result.PID))
			if err == nil {
				defer syscall.CloseHandle(handle)
				state, err := syscall.WaitForSingleObject(handle, 0)
				if err != nil || state != syscall.WAIT_OBJECT_0 {
					t.Fatalf("GPU process %d remained active: state=%d, error=%v", result.PID, state, err)
				}
			} else if !errors.Is(err, errorInvalidParameter) {
				t.Fatalf("inspect GPU process %d: %v", result.PID, err)
			}
			if _, err := os.Stat(workspace.Directory()); !os.IsNotExist(err) {
				t.Fatalf("cancelled GPU workspace retained: %v", err)
			}
		})
	}
}
