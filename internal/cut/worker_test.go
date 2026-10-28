package cut

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func await(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("worker did not settle")
	}
}

func TestCoalescesCancelsAndRejectsStaleReports(t *testing.T) {
	started, cancelled, release, notified := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{}, 4)
	requests := make(chan string, 3)
	w := newWorker(func(ctx context.Context, r Request) (Report, error) {
		requests <- r.Path
		if r.Path == "first" {
			close(started)
			<-ctx.Done()
			close(cancelled)
			<-release
		}
		return Report{Reasons: []string{r.Path}}, nil
	}, func() { notified <- struct{}{} })
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
		w.Close()
		await(t, w.Done())
	})
	w.Analyze(Request{Path: "first"})
	await(t, started)
	for n := 0; n < 2000; n++ {
		w.Analyze(Request{Path: fmt.Sprint(n)})
	}
	await(t, cancelled)
	if s := w.Snapshot(); !s.Loading || s.Generation != 2001 {
		t.Fatalf("unbounded/stale state: %+v", s)
	}
	close(release)
	await(t, notified)
	if s := w.Snapshot(); s.Loading || len(s.Report.Reasons) != 1 || s.Report.Reasons[0] != "1999" {
		t.Fatalf("late result published: %+v", s)
	}
	if first, last := <-requests, <-requests; first != "first" || last != "1999" || len(requests) != 0 {
		t.Fatalf("obsolete work executed: %s %s", first, last)
	}
}

func TestRequestSnapshotCancelAndClose(t *testing.T) {
	started, cancelled := make(chan struct{}), make(chan struct{})
	w := newWorker(func(ctx context.Context, r Request) (Report, error) {
		close(started)
		<-ctx.Done()
		close(cancelled)
		return Report{Verdict: Candidate}, nil
	}, nil)
	r := testRequest(0, time.Second)
	w.Analyze(r)
	r.Ranges[0].End = stamp(2 * time.Second)
	await(t, started)
	if w.request.Ranges[0].End.Ticks != int64(time.Second) {
		t.Fatal("caller changed captured request")
	}
	w.Cancel()
	await(t, cancelled)
	w.Close()
	await(t, w.Done())
	if s := w.Snapshot(); s.Loading || s.Report.Verdict != "" {
		t.Fatalf("cancelled result published: %+v", s)
	}
	w.Analyze(r)
	if s := w.Snapshot(); s.Loading {
		t.Fatal("closed worker accepted work")
	}
}
