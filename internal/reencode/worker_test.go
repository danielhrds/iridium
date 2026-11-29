package reencode

import (
	"path/filepath"
	"testing"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/mediatools"
)

func awaitEncoder(t *testing.T, worker *Worker, wake <-chan struct{}) State {
	t.Helper()
	timeout := time.NewTimer(30 * time.Second)
	defer timeout.Stop()
	for {
		if state := worker.Snapshot(); !state.Busy {
			return state
		}
		select {
		case <-wake:
		case <-timeout.C:
			t.Fatal("software worker did not finish")
		}
	}
}

func closeEncoder(t *testing.T, worker *Worker) {
	t.Helper()
	worker.Close()
	select {
	case <-worker.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("software worker did not shut down")
	}
}

func TestSoftwareWorkerSnapshotAndExport(t *testing.T) {
	ctx, tools, workspace := integrationWorkspace(t)
	source := encodedFixture(t, ctx, workspace, tools.FFmpeg)
	wake := make(chan struct{}, 1)
	worker := NewWorker(tools, func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	})
	t.Cleanup(func() { closeEncoder(t, worker) })
	request := planRequest(source)
	request.Settings.FrameRate = &domain.Rational{Numerator: 60, Denominator: 1}
	request.Settings.MaxBytes = new(int64(500_000))
	if !worker.Prepare(request, BuiltinProfiles()[1], Resources{BufferedFrames: 1024, Threads: 2}) {
		t.Fatal("preparation was refused")
	}
	if worker.Prepare(request, BuiltinProfiles()[1], Resources{BufferedFrames: 1024, Threads: 2}) {
		t.Fatal("accepted concurrent preparation")
	}
	request.Project.Assets[0].Path = "missing"
	request.Project.Assets[0].Streams[0].Index = 99
	*request.Project.Assets[0].Duration = nanosecondTimestamp(1)
	request.Project.Clips[0].Range.End = nanosecondTimestamp(1)
	request.AudioStreams[0] = 99
	request.Settings.FrameRate.Numerator = 24
	*request.Settings.MaxBytes = 1
	state := awaitEncoder(t, worker, wake)
	if state.Error != "" || state.Cancelled || state.Plan == nil {
		t.Fatalf("preparation failed: %+v", state)
	}
	if state.Plan.Streams()[1].SourceIndex != 2 {
		t.Fatal("queued stream selection was mutated")
	}
	if state.Plan.Timeline().Cadence().FrameRate.Numerator != 60 {
		t.Fatal("queued frame rate was mutated")
	}
	if state.Plan.Timeline().MaxBytes() != 500_000 {
		t.Fatal("queued size limit was mutated")
	}
	out := filepath.Join(t.TempDir(), "worker.mkv")
	if !worker.Export(out) || worker.Export(out) {
		t.Fatal("worker did not enforce one active export")
	}
	state = awaitEncoder(t, worker, wake)
	if state.Error != "" || state.Cancelled || state.Result.Path != out {
		t.Fatalf("background export failed: %+v", state)
	}
	state.Result.AudioSamples[0] = 0
	if worker.Snapshot().Result.AudioSamples[0] != 88200 {
		t.Fatal("worker result was mutated through a snapshot")
	}
}

func TestSoftwareWorkerCancel(t *testing.T) {
	ctx, tools, workspace := integrationWorkspace(t)
	source := encodedFixture(t, ctx, workspace, tools.FFmpeg)
	wake := make(chan struct{}, 1)
	var worker *Worker
	worker = NewWorker(tools, func() {
		state := worker.Snapshot()
		if state.Exporting && state.Progress.Stage == "Encoding CPU / H.264 (libx264) / AAC" {
			worker.Cancel()
		}
		select {
		case wake <- struct{}{}:
		default:
		}
	})
	t.Cleanup(func() { closeEncoder(t, worker) })
	if !worker.Prepare(planRequest(source), BuiltinProfiles()[1], Resources{BufferedFrames: 1024, Threads: 2}) {
		t.Fatal("preparation was refused")
	}
	if state := awaitEncoder(t, worker, wake); state.Error != "" || state.Plan == nil {
		t.Fatalf("prepare: %+v", state)
	}
	if !worker.Export(filepath.Join(t.TempDir(), "cancelled.mkv")) {
		t.Fatal("export was refused")
	}
	state := awaitEncoder(t, worker, wake)
	if !state.Cancelled || state.Error != "" || state.Plan != nil || state.Result.Path != "" {
		t.Fatalf("cancelled job published state: %+v", state)
	}
}

func TestClosedSoftwareWorker(t *testing.T) {
	worker := NewWorker(mediatools.Paths{}, nil)
	closeEncoder(t, worker)
	worker.Close()
	worker.Cancel()
	if worker.Prepare(planRequest("missing"), BuiltinProfiles()[1], Resources{BufferedFrames: 1, Threads: 1}) || worker.Export("missing.mkv") {
		t.Fatal("closed worker accepted a job")
	}
}
