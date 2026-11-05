package exportqueue

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"video-editor/internal/reencode"
)

func TestQueueCancellationWaitsForCleanupAndIsolatesJobs(t *testing.T) {
	directory := t.TempDir()
	cleanup := make(chan struct{})
	releaseCleanup := sync.OnceFunc(func() { close(cleanup) })
	nextDone := make(chan struct{})
	releaseNext := sync.OnceFunc(func() { close(nextDone) })
	started := make(chan string, 3)
	updates := make(chan func(reencode.Update), 3)
	m, wake := testManager(t, "", func(ctx context.Context, input Input, _ *preparedCopy, update func(reencode.Update)) error {
		started <- filepath.Base(input.Destination)
		updates <- update
		if filepath.Base(input.Destination) != "active.mp4" {
			select {
			case <-nextDone:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		<-ctx.Done()
		<-cleanup
		return errors.New("process stopped during cleanup")
	})
	t.Cleanup(releaseCleanup)
	t.Cleanup(releaseNext)
	for _, name := range []string{"active", "skipped", "next"} {
		if _, err := m.Add(queueInput(directory, name)); err != nil {
			t.Fatal(err)
		}
	}
	if !m.Cancel(2) || m.Cancel(2) {
		t.Fatal("pending cancellation was not terminal")
	}
	m.Start()
	awaitQueue(t, wake, func() bool { return m.Snapshot().RunningID == 1 })
	if got := <-started; got != "active.mp4" {
		t.Fatal(got)
	}
	lateUpdate := <-updates
	if !m.Cancel(1) || m.Cancel(1) {
		t.Fatal("running cancellation was not coalesced")
	}
	lateUpdate(reencode.Update{Stage: "obsolete progress"})
	state := m.Snapshot()
	if !state.Cancelling || state.RunningID != 1 || state.Progress.Stage != "Cancelling export..." || m.Rows()[0].State != Running {
		t.Fatalf("slot released before cleanup: %+v", state)
	}
	if _, err := m.Retry(1); err == nil {
		t.Fatal("running job retried before cleanup")
	}
	if m.Remove(1) {
		t.Fatal("cancelling job removed before cleanup")
	}
	m.Pause()
	releaseCleanup()
	awaitQueue(t, wake, func() bool { return m.Snapshot().RunningID == 0 })
	if rows := m.Rows(); rows[0].State != Cancelled || rows[1].State != Cancelled || rows[2].State != Pending {
		t.Fatal(rows)
	}
	lateUpdate(reencode.Update{Stage: "late progress"})
	if m.Snapshot().Progress.Stage != "" {
		t.Fatal("late progress changed idle state")
	}
	m.Start()
	awaitQueue(t, wake, func() bool { return m.Snapshot().RunningID == 3 })
	if got := <-started; got != "next.mp4" {
		t.Fatal("cancelled pending job ran or cancellation reached another job:", got)
	}
	currentUpdate := <-updates
	currentUpdate(reencode.Update{Stage: "Current export"})
	lateUpdate(reencode.Update{Stage: "Old export"})
	if m.Snapshot().Progress.Stage != "Current export" {
		t.Fatal("late progress overwrote another export")
	}
	releaseNext()
	awaitQueue(t, wake, func() bool { return !m.Snapshot().Enabled && m.Rows()[2].State == Completed })
}

func TestQueuePublicationWinsLateCancellation(t *testing.T) {
	for _, test := range []struct {
		name         string
		cleanupError error
		state        State
	}{
		{"completed", nil, Completed},
		{"cleanup failure after saving", errors.New("cannot remove temporary files"), Failed},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := queueInput(t.TempDir(), "published")
			m, wake := testManagerWithOutput(t, "", func(ctx context.Context, _ Input, _ *preparedCopy, _ func(reencode.Update)) (string, error) {
				<-ctx.Done()
				return input.Destination, test.cleanupError
			})
			id, err := m.Add(input)
			if err != nil {
				t.Fatal(err)
			}
			m.Start()
			awaitQueue(t, wake, func() bool { return m.Snapshot().RunningID == id })
			if !m.Cancel(id) {
				t.Fatal("cancellation was not submitted")
			}
			awaitQueue(t, wake, func() bool { return m.Snapshot().RunningID == 0 })
			rows := m.Rows()
			if rows[0].State != test.state || rows[0].OutputPath != input.Destination || m.Cancel(id) {
				t.Fatal("confirmed publication was reported cancelled:", rows)
			}
			if test.cleanupError != nil && (!strings.Contains(rows[0].Error, "Output saved") || !strings.Contains(rows[0].Error, test.cleanupError.Error())) {
				t.Fatal("published output or cleanup diagnostic was lost")
			}
			if test.state == Completed {
				if _, err := m.Retry(id); err == nil {
					t.Fatal("completed output could be retried")
				}
			}
		})
	}
}

func TestQueueRetryReplacesTerminalAttemptAtCapacityAndPersists(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "queue.json")
	m, _ := testManager(t, path, nil)
	input := queueInput(directory, "original")
	id, err := m.Add(input)
	if err != nil {
		t.Fatal(err)
	}
	previous := m.jobs[0]
	for i := 1; i < MaxJobs; i++ {
		next := queueInput(directory, fmt.Sprint(i))
		if _, err := m.Add(next); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.Retry(id); err == nil {
		t.Fatal("pending job was retried")
	}
	if !m.Cancel(id) {
		t.Fatal("pending job did not cancel")
	}
	retried, err := m.Retry(id)
	if err != nil {
		t.Fatal(err)
	}
	rows := m.Rows()
	if m.Snapshot().Enabled || len(rows) != MaxJobs || rows[MaxJobs-1].ID != retried || rows[MaxJobs-1].State != Pending || previous.Status().State != Cancelled {
		t.Fatal("retry changed queue bounds, order, pause or terminal state")
	}
	if _, exists := m.CopyInput(id); exists {
		t.Fatal("old attempt remained in the queue")
	}
	if copy, _ := m.CopyInput(retried); !reflect.DeepEqual(copy, input) {
		t.Fatal("retry changed captured settings")
	}
	m.Close()
	<-m.Done()
	restored, _ := testManager(t, path, nil)
	if state := restored.Snapshot(); state.Count != MaxJobs || state.Enabled || state.StorageError != "" {
		t.Fatal(state)
	}
	if copy, _ := restored.CopyInput(retried); !reflect.DeepEqual(copy, input) {
		t.Fatal("restored retry changed settings")
	}
}
