package source

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"video-editor/internal/probe"
)

func TestLatestSourceCancelsAndRejectsStaleResult(t *testing.T) {
	started, cancelled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	paths := make(chan string, 4)
	l := newLoader(func(ctx context.Context, path string) (probe.Metadata, error) {
		paths <- filepath.Base(path)
		if filepath.Base(path) == "first.mp4" {
			close(started)
			<-ctx.Done()
			close(cancelled)
			<-release
		}
		return probe.Metadata{Path: path, Format: "mp4"}, nil
	}, nil, nil)
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
		l.Close()
		await(t, l.Done())
	}()
	l.Load("first.mp4")
	await(t, started)
	l.Load("obsolete.mp4")
	await(t, cancelled)
	l.Load("último 試験.mp4")
	close(release)
	s := waitState(t, l)
	if s.Generation != 3 || filepath.Base(s.Metadata.Path) != "último 試験.mp4" || s.Error != "" {
		t.Fatalf("stale source published: %+v", s)
	}
	if first, last := <-paths, <-paths; first != "first.mp4" || last != "último 試験.mp4" || len(paths) != 0 {
		t.Fatalf("unexpected work: %q %q; pending=%d", first, last, len(paths))
	}
}

func TestInspectionFailureAndRecovery(t *testing.T) {
	l := newLoader(func(_ context.Context, path string) (probe.Metadata, error) {
		if filepath.Base(path) == "bad.mp4" {
			return probe.Metadata{}, errors.New("malformed source")
		}
		return probe.Metadata{Path: path, Streams: []probe.Stream{{Index: 0, Type: "video", Codec: "h264"}}}, nil
	}, nil, nil)
	defer func() { l.Close(); await(t, l.Done()) }()
	l.Load("bad.mp4")
	if s := waitState(t, l); s.Error != "malformed source" || len(s.Metadata.Streams) != 0 {
		t.Fatalf("error not reported: %+v", s)
	}
	l.Load("good.mp4")
	if s := waitState(t, l); s.Error != "" || len(s.Metadata.Streams) != 1 || s.Generation != 2 {
		t.Fatalf("did not recover: %+v", s)
	}
}

func TestCloseCancelsInspection(t *testing.T) {
	started := make(chan struct{})
	l := newLoader(func(ctx context.Context, _ string) (probe.Metadata, error) {
		close(started)
		<-ctx.Done()
		return probe.Metadata{}, ctx.Err()
	}, nil, nil)
	l.Load("slow.mp4")
	await(t, started)
	l.Close()
	await(t, l.Done())
	l.Load("ignored.mp4")
	if l.Snapshot().Generation != 1 {
		t.Fatal("accepted a request after closing")
	}
}

func waitState(t *testing.T, l *Loader) State {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if s := l.Snapshot(); !s.Loading {
			return s
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("inspection did not finish")
	return State{}
}

func await(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(3 * time.Second):
		t.Fatal("worker did not signal")
	}
}

func TestHeldSourceWaitsForRelease(t *testing.T) {
	read := make(chan string, 2)
	notified := make(chan struct{}, 4)
	l := newLoader(func(_ context.Context, path string) (probe.Metadata, error) {
		read <- filepath.Base(path)
		return probe.Metadata{Path: path, Format: "mp4"}, nil
	}, func() { notified <- struct{}{} }, nil)
	defer func() {
		l.Close()
		await(t, l.Done())
	}()
	l.Hold("held.mp4")
	if s := l.Snapshot(); !s.Loading || s.Path != "held.mp4" {
		t.Fatalf("held source not published as loading: %+v", s)
	}
	l.signal() // a stray wake must not start a held probe
	select {
	case path := <-read:
		t.Fatalf("held source %s was probed before release", path)
	case <-time.After(100 * time.Millisecond):
	}
	l.Release()
	select {
	case path := <-read:
		if path != "held.mp4" {
			t.Fatalf("released probe read %s", path)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("released source was not probed")
	}
	<-notified
	if s := l.Snapshot(); s.Loading || s.Metadata.Format != "mp4" {
		t.Fatalf("released source did not finish: %+v", s)
	}
}
