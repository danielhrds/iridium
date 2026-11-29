package cut

import (
	"context"
	"errors"
	"slices"
	"sync"

	"video-editor/internal/diagnostics"
	"video-editor/internal/exportfile"
	"video-editor/internal/mediatools"
)

type TrimState struct {
	Busy, Preparing, Exporting, Cancelled bool
	Skipped                               bool
	Plan                                  *TrimPlan
	Join                                  *JoinPlan
	Guidance                              *RangeResult
	GuidanceIndex                         int
	Result                                TrimResult
	Status, Error                         string
}

func (s TrimState) Ready() bool { return s.Plan != nil || s.Join != nil }
func (s TrimState) Adjusted() bool {
	return s.Plan != nil && s.Plan.Adjusted || s.Join != nil && s.Join.Adjusted
}

type trimJob struct {
	ctx     context.Context
	request Request
	plan    *TrimPlan
	join    *JoinPlan
	all     bool
	target  exportfile.Target
	accept  bool
}

type Trimmer struct {
	mu     sync.Mutex
	state  TrimState
	closed bool
	cancel context.CancelFunc
	jobs   chan trimJob
	done   chan struct{}
	tools  mediatools.Paths
	notify func()
}

func NewTrimmer(tools mediatools.Paths, notify func()) *Trimmer {
	t := &Trimmer{tools: tools, notify: notify, jobs: make(chan trimJob, 1), done: make(chan struct{})}
	go t.run()
	return t
}

func (t *Trimmer) Snapshot() TrimState   { t.mu.Lock(); defer t.mu.Unlock(); return t.state }
func (t *Trimmer) Done() <-chan struct{} { return t.done }

func (t *Trimmer) Prepare(request Request) bool {
	return t.prepare(request, false)
}

func (t *Trimmer) PrepareAll(request Request) bool {
	return t.prepare(request, true)
}

func (t *Trimmer) prepare(request Request, all bool) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.state.Busy {
		return false
	}
	request.AudioStreams = slices.Clone(request.AudioStreams)
	request.Ranges = slices.Clone(request.Ranges)
	if request.Settings.FrameRate != nil {
		value := *request.Settings.FrameRate
		request.Settings.FrameRate = &value
	}
	if request.Settings.MaxBytes != nil {
		value := *request.Settings.MaxBytes
		request.Settings.MaxBytes = &value
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.cancel = cancel
	status := "Preparing video export..."
	if all {
		status = "Preparing kept ranges..."
	}
	t.state = TrimState{Busy: true, Preparing: true, Status: status}
	t.jobs <- trimJob{ctx: ctx, request: request, all: all}
	return true
}

func (t *Trimmer) Export(destination string, accept bool) bool {
	return t.ExportTo(exportfile.Target{Path: destination}, accept)
}

func (t *Trimmer) ExportTo(target exportfile.Target, accept bool) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.state.Busy || !t.state.Ready() {
		return false
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.cancel = cancel
	plan := t.state.Plan
	join := t.state.Join
	t.state = TrimState{Busy: true, Exporting: true, Plan: plan, Join: join, Status: "Starting export..."}
	t.jobs <- trimJob{ctx: ctx, plan: plan, join: join, target: target, accept: accept}
	return true
}

func (t *Trimmer) Cancel() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cancel != nil {
		t.cancel()
	}
	t.state.Plan = nil
	t.state.Join = nil
	t.state.Guidance = nil
	t.state.Result = TrimResult{}
	t.state.Error = ""
	t.state.Cancelled = t.state.Busy || t.state.Cancelled
	if !t.state.Busy {
		t.state.Status = ""
	}
}

func (t *Trimmer) Close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return
	}
	t.closed = true
	if t.cancel != nil {
		t.cancel()
	}
	close(t.jobs)
}

func (t *Trimmer) run() {
	defer func() {
		close(t.done)
		if t.notify != nil {
			t.notify()
		}
	}()
	for job := range t.jobs {
		var plan *TrimPlan
		var join *JoinPlan
		var result TrimResult
		var err error
		notifyStatus := func(status string) {
			t.mu.Lock()
			if !t.closed {
				t.state.Status = status
			}
			t.mu.Unlock()
			if t.notify != nil {
				t.notify()
			}
		}
		if job.plan == nil && job.join == nil {
			preparation := diagnostics.BeginExportStage(diagnostics.WithExport(job.ctx, "direct", "stream copy"), diagnostics.ExportPrepare)
			if job.all {
				join, err = PrepareJoin(job.ctx, t.tools, job.request)
			} else {
				plan, err = PrepareTrim(job.ctx, t.tools, job.request)
			}
			preparation.End()
		} else if job.join != nil {
			result, err = ExportJoinTo(job.ctx, t.tools, job.join, job.target, job.accept, notifyStatus)
		} else {
			result, err = ExportTrimTo(job.ctx, t.tools, job.plan, job.target, job.accept, notifyStatus)
		}
		t.mu.Lock()
		if !t.closed {
			// Publication wins a cancellation arriving after the final move.
			var recovery *exportfile.RecoveryError
			cancelled := result.Path == "" && (job.ctx.Err() != nil || errors.Is(err, context.Canceled)) && !errors.As(err, &recovery)
			t.state = TrimState{Plan: plan, Join: join, Result: result, Cancelled: cancelled, Skipped: !cancelled && errors.Is(err, exportfile.ErrSkipped)}
			if !cancelled && !t.state.Skipped && err != nil {
				t.state.Error = err.Error()
				var boundaryError *VideoBoundaryError
				if errors.As(err, &boundaryError) {
					result := boundaryError.Range
					t.state.Guidance = &result
					t.state.GuidanceIndex = boundaryError.Index
				}
			}
		}
		t.cancel()
		t.mu.Unlock()
		if t.notify != nil {
			t.notify()
		}
	}
}
