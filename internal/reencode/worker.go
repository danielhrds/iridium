package reencode

import (
	"context"
	"errors"
	"slices"
	"sync"

	"video-editor/internal/domain"
	"video-editor/internal/exportfile"
	"video-editor/internal/mediatools"
)

type State struct {
	Busy, Preparing, Exporting, Cancelled bool
	Skipped                               bool
	Plan                                  *ExportPlan
	Result                                Result
	Progress                              Update
	Error                                 string
}

type encoderJob struct {
	ctx       context.Context
	request   domain.ExportRequest
	profile   Profile
	resources Resources
	plan      *ExportPlan
	target    exportfile.Target
}

type Worker struct {
	mu     sync.Mutex
	state  State
	closed bool
	cancel context.CancelFunc
	jobs   chan encoderJob
	done   chan struct{}
	tools  mediatools.Paths
	notify func()
}

func NewWorker(tools mediatools.Paths, notify func()) *Worker {
	w := &Worker{tools: tools, notify: notify, jobs: make(chan encoderJob, 1), done: make(chan struct{})}
	go w.run()
	return w
}

func (w *Worker) Snapshot() State {
	w.mu.Lock()
	defer w.mu.Unlock()
	state := w.state
	state.Result.AudioSamples = slices.Clone(state.Result.AudioSamples)
	return state
}

func (w *Worker) Done() <-chan struct{} { return w.done }

func (w *Worker) Prepare(request domain.ExportRequest, profile Profile, resources Resources) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed || w.state.Busy {
		return false
	}
	request = request.Clone()
	ctx, cancel := context.WithCancel(context.Background())
	w.cancel = cancel
	w.state = State{Busy: true, Preparing: true, Progress: Update{Stage: "Preparing export"}}
	if request.Settings.Mode == domain.Hybrid {
		w.state.Progress.Stage = "Preparing hybrid export"
	}
	w.jobs <- encoderJob{ctx: ctx, request: request, profile: profile, resources: resources}
	return true
}

func (w *Worker) Export(destination string) bool {
	return w.ExportTo(exportfile.Target{Path: destination})
}

func (w *Worker) ExportTo(target exportfile.Target) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed || w.state.Busy || w.state.Plan == nil {
		return false
	}
	ctx, cancel := context.WithCancel(context.Background())
	w.cancel = cancel
	plan := w.state.Plan
	w.state = State{Busy: true, Exporting: true, Plan: plan, Progress: Update{Stage: "Starting export"}}
	if plan.plan.mode == domain.Hybrid {
		w.state.Progress.Stage = "Starting hybrid export"
	}
	w.jobs <- encoderJob{ctx: ctx, plan: plan, target: target}
	return true
}

func (w *Worker) Cancel() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.cancel != nil {
		w.cancel()
	}
	w.state.Plan = nil
	w.state.Result = Result{}
	w.state.Error = ""
	w.state.Cancelled = w.state.Busy || w.state.Cancelled
}

func (w *Worker) Close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return
	}
	w.closed = true
	if w.cancel != nil {
		w.cancel()
	}
	close(w.jobs)
}

func (w *Worker) run() {
	defer func() {
		close(w.done)
		if w.notify != nil {
			w.notify()
		}
	}()
	for job := range w.jobs {
		var plan *ExportPlan
		var result Result
		var err error
		if job.plan == nil {
			plan, err = Prepare(job.ctx, w.tools, job.request, job.profile, job.resources)
		} else {
			result, err = ExportTo(job.ctx, job.plan, job.target, func(update Update) {
				w.mu.Lock()
				if !w.closed {
					w.state.Progress = update
				}
				w.mu.Unlock()
				if w.notify != nil {
					w.notify()
				}
			})
		}
		w.mu.Lock()
		var recovery *exportfile.RecoveryError
		cancelled := result.Path == "" && (job.ctx.Err() != nil || errors.Is(err, context.Canceled)) && !errors.As(err, &recovery)
		w.cancel()
		if !w.closed {
			if cancelled {
				plan = nil
				result = Result{}
			}
			w.state = State{Plan: plan, Result: result, Cancelled: cancelled, Skipped: !cancelled && errors.Is(err, exportfile.ErrSkipped)}
			if err != nil && !cancelled && !w.state.Skipped {
				w.state.Error = err.Error()
			}
		}
		w.mu.Unlock()
		if w.notify != nil {
			w.notify()
		}
	}
}
