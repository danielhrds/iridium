package encodercaps

import (
	"context"
	"slices"
	"sync"

	"video-editor/internal/mediatools"
)

type State struct {
	Running, Cancelling, Ready, Closed bool
	Revision                           uint64
	Progress, Error                    string
}

type Worker struct {
	mu     sync.Mutex
	state  State
	result Report
	paths  mediatools.Paths
	jobs   chan context.Context
	done   chan struct{}
	cancel context.CancelFunc
	wake   func()
	detect func(context.Context, mediatools.Paths, func(string)) (Report, error)
}

func NewWorker(paths mediatools.Paths, wake func()) *Worker { return newWorker(paths, wake, Detect) }

func newWorker(paths mediatools.Paths, wake func(), detect func(context.Context, mediatools.Paths, func(string)) (Report, error)) *Worker {
	w := &Worker{paths: paths, wake: wake, detect: detect, jobs: make(chan context.Context, 1), done: make(chan struct{})}
	go w.run()
	return w
}

func (w *Worker) Status() State         { w.mu.Lock(); defer w.mu.Unlock(); return w.state }
func (w *Worker) Done() <-chan struct{} { return w.done }
func (w *Worker) Result() Report {
	w.mu.Lock()
	defer w.mu.Unlock()
	result := w.result
	result.Encoders = slices.Clone(result.Encoders)
	return result
}

func (w *Worker) Check(refresh bool) bool {
	w.mu.Lock()
	if w.state.Closed || w.state.Running || w.state.Ready && !refresh {
		w.mu.Unlock()
		return false
	}
	ctx, cancel := context.WithCancel(context.Background())
	w.cancel = cancel
	w.state = State{Running: true, Revision: w.state.Revision + 1, Progress: "Inspecting FFmpeg..."}
	w.result = Report{}
	w.jobs <- ctx
	w.mu.Unlock()
	w.notify()
	return true
}

func (w *Worker) Cancel() {
	w.mu.Lock()
	if w.state.Closed || !w.state.Running || w.state.Cancelling {
		w.mu.Unlock()
		return
	}
	w.state.Cancelling = true
	w.state.Progress = "Cancelling encoder check..."
	cancel := w.cancel
	w.mu.Unlock()
	cancel()
	w.notify()
}

func (w *Worker) Close() {
	w.mu.Lock()
	if w.state.Closed {
		w.mu.Unlock()
		return
	}
	w.state.Closed = true
	cancel := w.cancel
	close(w.jobs)
	w.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (w *Worker) notify() {
	if w.wake != nil {
		w.wake()
	}
}

func (w *Worker) run() {
	defer func() { close(w.done); w.notify() }()
	for ctx := range w.jobs {
		result, err := w.detect(ctx, w.paths, func(progress string) {
			w.mu.Lock()
			publish := !w.state.Closed && !w.state.Cancelling
			if publish {
				w.state.Progress = progress
			}
			w.mu.Unlock()
			if publish {
				w.notify()
			}
		})
		w.mu.Lock()
		w.state.Running, w.state.Cancelling, w.state.Progress = false, false, ""
		if !w.state.Closed {
			if ctx.Err() != nil {
				w.state.Error = "Encoder check cancelled."
			} else if err != nil {
				w.state.Error = err.Error()
			} else {
				w.result = result
				w.state.Ready = true
			}
			w.state.Revision++
		}
		w.cancel()
		w.cancel = nil
		w.mu.Unlock()
		w.notify()
	}
}
