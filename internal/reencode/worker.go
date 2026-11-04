package reencode

import (
	"context"
	"errors"
	"slices"
	"sync"

	"video-editor/internal/domain"
	"video-editor/internal/mediatools"
)

type State struct {
	Busy, Preparing, Exporting, Cancelled bool
	Plan                                  *ExportPlan
	Result                                Result
	Progress                              Update
	Error                                 string
}

type encoderJob struct {
	ctx         context.Context
	request     domain.ExportRequest
	profile     Profile
	resources   Resources
	plan        *ExportPlan
	destination string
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
	request.Project.Clips = slices.Clone(request.Project.Clips)
	for index := range request.Project.Clips {
		request.Project.Clips[index].MutedAudio = slices.Clone(request.Project.Clips[index].MutedAudio)
		request.Project.Clips[index].AudioGains = slices.Clone(request.Project.Clips[index].AudioGains)
	}
	request.Project.Assets = slices.Clone(request.Project.Assets)
	for index := range request.Project.Assets {
		asset := &request.Project.Assets[index]
		asset.Streams = slices.Clone(asset.Streams)
		if asset.Duration != nil {
			duration := *asset.Duration
			asset.Duration = &duration
		}
	}
	request.AudioStreams = slices.Clone(request.AudioStreams)
	request.ExternalAudio = slices.Clone(request.ExternalAudio)
	if request.Settings.FrameRate != nil {
		fps := *request.Settings.FrameRate
		request.Settings.FrameRate = &fps
	}
	if request.Settings.MaxBytes != nil {
		size := *request.Settings.MaxBytes
		request.Settings.MaxBytes = &size
	}
	ctx, cancel := context.WithCancel(context.Background())
	w.cancel = cancel
	w.state = State{Busy: true, Preparing: true, Progress: Update{Stage: "Preparing software export"}}
	if request.Settings.Mode == domain.Hybrid {
		w.state.Progress.Stage = "Preparing hybrid export"
	}
	w.jobs <- encoderJob{ctx: ctx, request: request, profile: profile, resources: resources}
	return true
}

func (w *Worker) Export(destination string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed || w.state.Busy || w.state.Plan == nil {
		return false
	}
	ctx, cancel := context.WithCancel(context.Background())
	w.cancel = cancel
	plan := w.state.Plan
	w.state = State{Busy: true, Exporting: true, Plan: plan, Progress: Update{Stage: "Starting software export"}}
	if plan.plan.mode == domain.Hybrid {
		w.state.Progress.Stage = "Starting hybrid export"
	}
	w.jobs <- encoderJob{ctx: ctx, plan: plan, destination: destination}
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
			result, err = Export(job.ctx, job.plan, job.destination, func(update Update) {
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
		cancelled := result.Path == "" && (job.ctx.Err() != nil || errors.Is(err, context.Canceled))
		w.cancel()
		if !w.closed {
			if cancelled {
				plan = nil
				result = Result{}
			}
			w.state = State{Plan: plan, Result: result, Cancelled: cancelled}
			if err != nil && !cancelled {
				w.state.Error = err.Error()
			}
		}
		w.mu.Unlock()
		if w.notify != nil {
			w.notify()
		}
	}
}
