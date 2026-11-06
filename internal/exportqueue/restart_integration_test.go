package exportqueue

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/mediatools"
	"video-editor/internal/probe"
	"video-editor/internal/reencode"
)

const restartQueueEnvironment = "VIDEO_EDITOR_TEST_INTERRUPTED_QUEUE"

func TestQueueAbruptRestartIntegration(t *testing.T) {
	if path := os.Getenv(restartQueueEnvironment); path != "" {
		runQueueUntilPublicationCheck(t, path)
		return
	}
	ctx, tools, input := queueFixture(t)
	source := input.Request.Project.Assets[0].Path
	original, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "queue.json")
	existing := filepath.Join(dir, "previous-export.mp4")
	if err := os.WriteFile(existing, original, 0600); err != nil {
		t.Fatal(err)
	}
	saved, _ := testManager(t, path, nil)
	var ids [3]uint64
	for i, name := range []string{"interrupted.mp4", "pending-a.mp4", "pending-b.mp4"} {
		job := input
		job.Destination = filepath.Join(dir, name)
		if i == 0 {
			job.Request = input.Request.Clone()
			job.Request.Settings.FrameRate = new(domain.Rational{Numerator: 60, Denominator: 1})
			job.Request.Settings.MaxBytes = new(int64(500_000))
		}
		ids[i], err = saved.Add(job)
		if err != nil {
			t.Fatal(err)
		}
	}
	if !saved.Move(ids[2], -1) {
		t.Fatal("could not reorder pending jobs")
	}
	interrupted, ok := saved.CopyInput(ids[0])
	if !ok {
		t.Fatal("missing queued export settings")
	}
	saved.Close()
	<-saved.Done()
	if err := saved.Snapshot().StorageError; err != "" {
		t.Fatal(err)
	}

	candidate := interruptQueueProcess(t, ctx, path, ids[0])
	t.Logf("interrupted export after encoding %s and before validation", filepath.Base(candidate))
	wake := make(chan struct{}, 1)
	restored := New(Options{Path: path, Tools: tools, Resources: reencode.Resources{BufferedFrames: 64, Threads: 2}, Wake: func() { signal(wake) }})
	t.Cleanup(func() {
		restored.Close()
		select {
		case <-restored.Done():
		case <-time.After(5 * time.Second):
			t.Error("restored queue did not shut down")
		}
	})
	awaitQueue(t, wake, func() bool { return restored.Snapshot().Loaded })
	if state := restored.Snapshot(); state.Enabled || state.RunningID != 0 || state.StorageError != "" {
		t.Fatalf("unsafe restore: %+v", state)
	}
	rows := restored.Rows()
	if len(rows) != 3 || rows[0].ID != ids[0] || rows[0].State != Failed || rows[0].OutputPath != "" ||
		!strings.Contains(rows[0].Error, "Interrupted before completion") ||
		rows[1].ID != ids[2] || rows[1].State != Pending || rows[2].ID != ids[1] || rows[2].State != Pending {
		t.Fatalf("incorrect interrupted or pending jobs: %+v", rows)
	}
	for _, row := range rows {
		if _, err := os.Lstat(row.Destination); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("queue published %q during interruption or restore: %v", row.Destination, err)
		}
	}
	if runtime.GOOS == "windows" {
		for _, path := range []string{candidate, filepath.Dir(filepath.Dir(candidate))} {
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("interrupted workspace was not removed: %q, %v", path, err)
			}
		}
		t.Log("removed the abandoned workspace when reopening the queue")
	}
	retryID, err := restored.Retry(ids[0])
	if err != nil || retryID <= ids[2] {
		t.Fatalf("could not queue a new attempt: id=%d, error=%v", retryID, err)
	}
	if retry, ok := restored.CopyInput(retryID); !ok || !reflect.DeepEqual(retry, interrupted) {
		t.Fatal("retry changed the interrupted export settings")
	}
	if state := restored.Snapshot(); state.Enabled || state.RunningID != 0 {
		t.Fatalf("retry started without resuming the queue: %+v", state)
	}
	restored.Start()
	awaitQueue(t, wake, func() bool {
		state := restored.Snapshot()
		return !state.Enabled && state.RunningID == 0
	})
	rows = restored.Rows()
	if len(rows) != 3 || rows[0].ID != ids[2] || rows[1].ID != ids[1] || rows[2].ID != retryID {
		t.Fatalf("retry changed pending order: %+v", rows)
	}
	for _, row := range rows {
		if row.State != Completed || row.OutputPath != row.Destination {
			t.Fatalf("restored export did not finish: %+v", row)
		}
	}
	output := rows[2].OutputPath
	metadata, err := probe.Read(ctx, tools.FFprobe, output)
	if err != nil {
		t.Fatal(err)
	}
	if metadata.Size == nil || *metadata.Size <= 0 || *metadata.Size > *interrupted.Request.Settings.MaxBytes ||
		len(metadata.Streams) != 2 || metadata.Streams[0].Video == nil || metadata.Streams[1].Audio == nil ||
		metadata.Streams[0].Video.AverageFrameRate == nil || *metadata.Streams[0].Video.AverageFrameRate != *interrupted.Request.Settings.FrameRate {
		t.Fatalf("retry produced unexpected media: %+v", metadata)
	}
	if log, err := exec.CommandContext(ctx, tools.FFmpeg, "-v", "error", "-xerror", "-nostdin", "-i", output, "-f", "null", "-").CombinedOutput(); err != nil {
		t.Fatalf("retry output could not be decoded: %v; %s", err, log)
	}
	if current, err := os.ReadFile(source); err != nil || sha256.Sum256(current) != sha256.Sum256(original) {
		t.Fatalf("queue recovery changed the source: %v", err)
	}
	if current, err := os.ReadFile(existing); err != nil || !bytes.Equal(current, original) {
		t.Fatalf("queue recovery changed the previous export: %v", err)
	}
	if runtime.GOOS == "windows" {
		assertQueueWorkspacesRemoved(t, dir)
	}
	t.Logf("job %d restored as interrupted and retried as %d: %d bytes, 60 FPS, two streams", ids[0], retryID, *metadata.Size)
}

func runQueueUntilPublicationCheck(t *testing.T, path string) {
	tools := mediatools.Paths{FFmpeg: os.Getenv("VIDEO_EDITOR_FFMPEG_PATH"), FFprobe: os.Getenv("VIDEO_EDITOR_FFPROBE_PATH")}
	started := make(chan struct{})
	var pause sync.Once
	queue, _ := testManagerWithOutput(t, path, func(ctx context.Context, input Input, prepared *preparedCopy, progress func(reencode.Update)) (string, error) {
		return execute(ctx, tools, reencode.Resources{BufferedFrames: 64, Threads: 2}, input, prepared, func(update reencode.Update) {
			progress(update)
			if update.Stage == "Checking encoded timeline" {
				pause.Do(func() {
					close(started)
					<-ctx.Done()
				})
			}
		})
	})
	if err := queue.Snapshot().StorageError; err != "" {
		t.Fatal(err)
	}
	queue.Start()
	select {
	case <-started:
	case <-time.After(20 * time.Second):
		t.Fatalf("export did not reach validation: %+v", queue.Rows())
	}
	if err := os.WriteFile(path+".candidate", nil, 0600); err != nil {
		t.Fatal(err)
	}
	<-time.After(25 * time.Second)
	t.Fatal("helper was not interrupted")
}

func interruptQueueProcess(t *testing.T, parent context.Context, path string, id uint64) string {
	t.Helper()
	queueDirectory, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	defer queueDirectory.Close()
	ctx, cancel := context.WithTimeout(parent, 25*time.Second)
	defer cancel()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(ctx, executable, "-test.run=^TestQueueAbruptRestartIntegration$", "-test.v", "-test.timeout=50s")
	command.Env = append(os.Environ(), restartQueueEnvironment+"="+path)
	command.WaitDelay = time.Second
	var log bytes.Buffer
	command.Stdout, command.Stderr = &log, &log
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var processErr error
	go func() {
		processErr = command.Wait()
		close(done)
	}()
	t.Cleanup(func() {
		_ = command.Process.Kill()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("interrupted queue process was not reaped")
		}
	})

	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		_, markerErr := queueDirectory.Stat(filepath.Base(path) + ".candidate")
		// A rooted read shares deletion on Windows while the store replaces its snapshot.
		data, readErr := queueDirectory.ReadFile(filepath.Base(path))
		var saved document
		if markerErr == nil && readErr == nil && json.Unmarshal(data, &saved) == nil &&
			len(saved.Jobs) == 3 && saved.Jobs[0].Status.ID == id && saved.Jobs[0].Status.State == Running {
			pattern := filepath.Join(filepath.Dir(path), "video-editor-*", "encoded.mp4")
			if runtime.GOOS == "windows" {
				pattern = filepath.Join(filepath.Dir(path), ".video-editor-work-*", "video-editor-*", "encoded.mp4")
			}
			candidates, err := filepath.Glob(pattern)
			if err != nil || len(candidates) != 1 {
				t.Fatalf("expected an encoded candidate: %v, %v", candidates, err)
			}
			if info, err := os.Stat(candidates[0]); err != nil || info.Size() <= 0 {
				t.Fatalf("encoded candidate is unavailable: %v", err)
			}
			if err := command.Process.Kill(); err != nil {
				t.Fatal(err)
			}
			select {
			case <-done:
				var exit *exec.ExitError
				if !errors.As(processErr, &exit) {
					t.Fatalf("expected an abrupt process exit: %v; %s", processErr, log.String())
				}
				return candidates[0]
			case <-ctx.Done():
				t.Fatal("interrupted queue process did not exit")
			}
		}
		select {
		case <-done:
			t.Fatalf("queue process exited before the interruption point: %v; %s", processErr, log.String())
		case <-ctx.Done():
			t.Fatal("queue did not persist the active export before the deadline")
		case <-ticker.C:
		}
	}
}
