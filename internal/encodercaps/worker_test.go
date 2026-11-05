package encodercaps

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"video-editor/internal/mediatools"
)

func waitForWorker(t *testing.T, wake <-chan struct{}, condition func() bool) {
	t.Helper()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for !condition() {
		select {
		case <-wake:
		case <-timer.C:
			t.Fatal("encoder check did not reach the expected state")
		}
	}
}

func TestWorkerCacheRefreshCancellationAndShutdown(t *testing.T) {
	wake := make(chan struct{}, 1)
	release := make(chan struct{})
	var calls, active atomic.Int32
	w := newWorker(mediatools.Paths{}, func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}, func(ctx context.Context, _ mediatools.Paths, progress func(string)) (Report, error) {
		call := calls.Add(1)
		if active.Add(1) != 1 {
			t.Error("concurrent encoder checks")
		}
		defer active.Add(-1)
		progress("Testing encoder")
		if call == 1 {
			select {
			case <-release:
				return Report{Encoders: []Support{{Encoder: supportedEncoders[0], Compiled: true, Available: true}}}, nil
			case <-ctx.Done():
				return Report{}, ctx.Err()
			}
		}
		<-ctx.Done()
		progress("late progress after cancellation")
		return Report{}, ctx.Err()
	})
	t.Cleanup(func() {
		w.Close()
		select {
		case <-w.Done():
		case <-time.After(5 * time.Second):
			t.Error("encoder worker survived shutdown")
		}
	})
	if !w.Check(false) || w.Check(false) || w.Check(true) {
		t.Fatal("duplicate checks were scheduled")
	}
	close(release)
	waitForWorker(t, wake, func() bool { return w.Status().Ready })
	if w.Check(false) || calls.Load() != 1 {
		t.Fatal("completed check was not cached")
	}
	copy := w.Result()
	copy.Encoders[0].Available = false
	if !w.Result().Encoders[0].Available {
		t.Fatal("mutable report escaped the worker")
	}
	if !w.Check(true) {
		t.Fatal("explicit refresh did not run")
	}
	waitForWorker(t, wake, func() bool { return calls.Load() == 2 })
	w.Cancel()
	w.Cancel()
	waitForWorker(t, wake, func() bool { return !w.Status().Running })
	if state := w.Status(); state.Ready || state.Error != "Encoder check cancelled." || len(w.Result().Encoders) != 0 {
		t.Fatalf("partial or stale result survived cancellation: %+v", state)
	}
	if !w.Check(false) {
		t.Fatal("cancelled check could not be restarted")
	}
	w.Close()
	<-w.Done()
	w.Cancel()
	if w.Check(true) || w.Status().Running || active.Load() != 0 {
		t.Fatal("worker accepted work after shutdown or left an active check")
	}
}

func BenchmarkWorkerStatus(b *testing.B) {
	w := NewWorker(mediatools.Paths{}, nil)
	defer func() { w.Close(); <-w.Done() }()
	b.ReportAllocs()
	for b.Loop() {
		w.Status()
	}
}
