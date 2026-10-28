package cut

import (
	"context"
	"errors"
	"slices"
	"sync"

	"video-editor/internal/mediatools"
)

type TrimState struct {
	Busy, Preparing, Exporting, Cancelled bool
	Plan                                  *TrimPlan
	Guidance                              *RangeResult
	Result                                TrimResult
	Status, Error                         string
}

type trimJob struct {
	ctx         context.Context
	request     Request
	plan        *TrimPlan
	destination string
	accept      bool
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
	t.state = TrimState{Busy: true, Preparing: true, Status: "Preparing selected range..."}
	t.jobs <- trimJob{ctx: ctx, request: request}
	return true
}

func (t *Trimmer) Export(destination string, accept bool) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.state.Busy || t.state.Plan == nil {
		return false
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.cancel = cancel
	plan := t.state.Plan
	t.state = TrimState{Busy: true, Exporting: true, Plan: plan, Status: "Starting export..."}
	t.jobs <- trimJob{ctx: ctx, plan: plan, destination: destination, accept: accept}
	return true
}

func (t *Trimmer) Cancel() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cancel != nil {
		t.cancel()
	}
	t.state.Plan = nil
	t.state.Guidance = nil
	t.state.Result = TrimResult{}
	t.state.Error = ""
	t.state.Cancelled = true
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
		var result TrimResult
		var err error
		if job.plan == nil {
			plan, err = PrepareTrim(job.ctx, t.tools, job.request)
		} else {
			result, err = ExportTrim(job.ctx, t.tools, job.plan, job.destination, job.accept, func(status string) {
				t.mu.Lock()
				if !t.closed {
					t.state.Status = status
				}
				t.mu.Unlock()
				if t.notify != nil {
					t.notify()
				}
			})
		}
		t.mu.Lock()
		if !t.closed {
			// Publication wins a cancellation arriving after the atomic final link.
			cancelled := result.Path == "" && (job.ctx.Err() != nil || errors.Is(err, context.Canceled))
			t.state = TrimState{Plan: plan, Result: result, Cancelled: cancelled}
			if !cancelled && err != nil {
				t.state.Error = err.Error()
				var boundaryError *VideoBoundaryError
				if errors.As(err, &boundaryError) {
					result := boundaryError.Range
					t.state.Guidance = &result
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
