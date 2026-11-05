package exportqueue

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/reencode"
)

func queueInput(directory, name string) Input {
	start := domain.Timestamp{TimeBase: domain.Rational{Numerator: 1, Denominator: 30}}
	end := start
	end.Ticks = 60
	return Input{Request: domain.ExportRequest{Project: domain.Project{Assets: []domain.Asset{{ID: "source", Path: filepath.Join(directory, "source.mp4"), Duration: &end, Streams: []domain.Stream{{Index: 0, Kind: domain.VideoStream, Codec: "h264"}}}}, Clips: []domain.Clip{{ID: "clip", AssetID: "source", Range: domain.TimeRange{Start: start, End: end}}}}, VideoStream: 0, Settings: domain.ExportSettings{Mode: domain.Reencode, Container: domain.MP4}}, Profile: reencode.BuiltinProfiles()[1], Destination: filepath.Join(directory, name+".mp4")}
}

func awaitQueue(t *testing.T, wake <-chan struct{}, condition func() bool) {
	t.Helper()
	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()
	for !condition() {
		select {
		case <-wake:
		case <-timer.C:
			t.Fatal("queue did not reach the expected state")
		}
	}
}

func testManager(t *testing.T, path string, execute func(context.Context, Input, *preparedCopy, func(reencode.Update)) error) (*Manager, <-chan struct{}) {
	t.Helper()
	var executor queueExecutor
	if execute != nil {
		executor = func(ctx context.Context, input Input, prepared *preparedCopy, update func(reencode.Update)) (string, error) {
			return "", execute(ctx, input, prepared, update)
		}
	}
	return testManagerWithOutput(t, path, executor)
}

func testManagerWithOutput(t *testing.T, path string, execute queueExecutor) (*Manager, <-chan struct{}) {
	t.Helper()
	wake := make(chan struct{}, 1)
	m := newManager(Options{Path: path, Wake: func() { signal(wake) }}, execute)
	t.Cleanup(func() {
		m.Close()
		select {
		case <-m.Done():
		case <-time.After(5 * time.Second):
			t.Error("queue did not shut down")
		}
	})
	awaitQueue(t, wake, func() bool { return m.Snapshot().Loaded })
	return m, wake
}

func TestQueueOrderPauseAndOwnership(t *testing.T) {
	directory := t.TempDir()
	started := make(chan string, 4)
	release := make(chan struct{})
	var active atomic.Int32
	m, wake := testManager(t, "", func(ctx context.Context, input Input, _ *preparedCopy, update func(reencode.Update)) error {
		if active.Add(1) != 1 {
			t.Error("more than one export was active")
		}
		defer active.Add(-1)
		started <- filepath.Base(input.Destination)
		update(reencode.Update{Stage: "Encoding", OutputTime: time.Second})
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-release:
			return nil
		}
	})
	add := func(name string) uint64 {
		t.Helper()
		id, err := m.Add(queueInput(directory, name))
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	a, b, c := add("a"), add("b"), add("c")
	if !m.Move(c, -1) || !m.Move(c, -1) || m.Move(c, -1) {
		t.Fatal("pending reordering failed")
	}
	if !m.Remove(b) {
		t.Fatal("pending removal failed")
	}
	input, _ := m.CopyInput(c)
	input.Request.Project.Assets[0].Path = "changed"
	copy, _ := m.CopyInput(c)
	if copy.Request.Project.Assets[0].Path == "changed" {
		t.Fatal("mutable queue input escaped")
	}
	m.Start()
	awaitQueue(t, wake, func() bool { return m.Snapshot().RunningID == c })
	if m.Move(c, 1) || m.Remove(c) {
		t.Fatal("running job was editable")
	}
	m.Pause()
	release <- struct{}{}
	awaitQueue(t, wake, func() bool { return m.Snapshot().RunningID == 0 })
	if got := <-started; got != "c.mp4" {
		t.Fatal(got)
	}
	if rows := m.Rows(); rows[0].State != Completed || rows[1].ID != a || rows[1].State != Pending {
		t.Fatalf("unexpected paused rows: %+v", rows)
	}
	m.Start()
	awaitQueue(t, wake, func() bool { return m.Snapshot().RunningID == a })
	release <- struct{}{}
	awaitQueue(t, wake, func() bool { return !m.Snapshot().Enabled && m.Snapshot().RunningID == 0 })
	if got := <-started; got != "a.mp4" {
		t.Fatal(got)
	}
	m.ClearFinished()
	if m.Snapshot().Count != 0 {
		t.Fatal("finished jobs retained")
	}
}

func TestQueueCapacityAndDuplicateDestination(t *testing.T) {
	m, _ := testManager(t, "", nil)
	directory := t.TempDir()
	for i := range MaxJobs {
		input := queueInput(directory, strings.Repeat("x", i+1))
		if _, err := m.Add(input); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.Add(queueInput(directory, "extra")); err == nil {
		t.Fatal("queue exceeded its bound")
	}
	m.Remove(1)
	if _, err := m.Add(queueInput(directory, "xx")); err == nil {
		t.Fatal("duplicate destination accepted")
	}
}

func TestQueuePersistenceRequiresManualResume(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "queue.json")
	m, wake := testManager(t, path, func(ctx context.Context, _ Input, _ *preparedCopy, _ func(reencode.Update)) error {
		<-ctx.Done()
		return ctx.Err()
	})
	a, err := m.Add(queueInput(directory, "first"))
	if err != nil {
		t.Fatal(err)
	}
	input := queueInput(directory, "second")
	input.Request.Settings.FrameRate = &domain.Rational{Numerator: 60000, Denominator: 1001}
	if _, err := m.Add(input); err != nil {
		t.Fatal(err)
	}
	m.Move(2, -1)
	m.Start()
	awaitQueue(t, wake, func() bool { return m.Snapshot().RunningID == 2 })
	m.Close()
	<-m.Done()
	restored, _ := testManager(t, path, nil)
	if s := restored.Snapshot(); s.Enabled || s.RunningID != 0 || s.StorageError != "" {
		t.Fatalf("unsafe restore: %+v", s)
	}
	rows := restored.Rows()
	if len(rows) != 2 || rows[0].ID != 2 || rows[0].State != Cancelled || rows[1].ID != a || rows[1].State != Pending {
		t.Fatalf("incorrect restored order/states: %+v", rows)
	}
	copy, ok := restored.CopyInput(2)
	if !ok || !reflect.DeepEqual(copy, input) {
		t.Fatal("saved settings changed")
	}
}

func TestInterruptedAndInvalidSavedQueues(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "queue.json")
	input := queueInput(directory, "export")
	saved := document{Version: storeVersion, NextID: 2, Jobs: []record{{Input: input, Status: Status{ID: 1, State: Running}}}}
	data, _ := json.Marshal(saved)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	m, _ := testManager(t, path, nil)
	if rows := m.Rows(); rows[0].State != Failed || rows[0].Error == "" {
		t.Fatal(rows)
	}
	m.Close()
	<-m.Done()
	invalid := []byte(`{"Version":999,"NextID":1,"Jobs":[]}`)
	if err := os.WriteFile(path, invalid, 0600); err != nil {
		t.Fatal(err)
	}
	m, _ = testManager(t, path, nil)
	if m.Snapshot().StorageError == "" {
		t.Fatal("invalid queue was silently discarded")
	}
	m.Close()
	<-m.Done()
	got, _ := os.ReadFile(path)
	if string(got) != string(invalid) {
		t.Fatal("invalid saved queue was overwritten")
	}
}

func TestQueueStoreLockAndExternalChanges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "queue.json")
	m, _ := testManager(t, path, nil)
	other, _ := testManager(t, path, nil)
	if other.Snapshot().StorageError == "" {
		t.Fatal("two writers acquired the saved queue")
	}
	other.Close()
	<-other.Done()
	m.Close()
	<-m.Done()
	storage, saved, err := openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer storage.lock.Close()
	foreign := []byte("external change")
	if err := os.WriteFile(path, foreign, 0600); err != nil {
		t.Fatal(err)
	}
	if err := storage.write(saved); err == nil {
		t.Fatal("external change overwritten")
	}
	got, _ := os.ReadFile(path)
	if string(got) != string(foreign) {
		t.Fatal("external contents changed")
	}
}

func TestQueueFailureDoesNotBlockFollowingJobs(t *testing.T) {
	directory := t.TempDir()
	count := 0
	m, wake := testManager(t, "", func(context.Context, Input, *preparedCopy, func(reencode.Update)) error {
		count++
		if count == 1 {
			return errors.New("invalid media")
		}
		return nil
	})
	for _, name := range []string{"bad", "good"} {
		if _, err := m.Add(queueInput(directory, name)); err != nil {
			t.Fatal(err)
		}
	}
	m.Start()
	awaitQueue(t, wake, func() bool { return !m.Snapshot().Enabled && m.Rows()[1].State == Completed })
	rows := m.Rows()
	if rows[0].State != Failed || rows[0].Error != "invalid media" {
		t.Fatal(rows)
	}
}

func BenchmarkQueueSnapshot(b *testing.B) {
	wake := make(chan struct{}, 1)
	m := New(Options{Wake: func() { signal(wake) }})
	defer func() { m.Close(); <-m.Done() }()
	for !m.Snapshot().Loaded {
		<-wake
	}
	b.ReportAllocs()
	for b.Loop() {
		m.Snapshot()
	}
}
