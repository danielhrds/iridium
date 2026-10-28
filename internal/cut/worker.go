package cut

import (
	"context"
	"slices"
	"sync"

	"video-editor/internal/mediatools"
)

type State struct {
	Generation uint64
	Loading    bool
	Report     Report
	Error      string
}

// Worker retains one active analysis and one replaceable request. Reports are
// immutable; cancellation and generations prevent late results from publishing.
type Worker struct {
	mu      sync.Mutex
	state   State
	request Request
	cancel  context.CancelFunc
	closed  bool
	wake    chan struct{}
	done    chan struct{}
	notify  func()
	inspect func(context.Context, Request) (Report, error)
}

func NewWorker(tools mediatools.Paths, notify func()) *Worker {
	return newWorker(func(ctx context.Context, request Request) (Report, error) { return Inspect(ctx, tools, request) }, notify)
}

func newWorker(inspect func(context.Context, Request) (Report, error), notify func()) *Worker {
	w := &Worker{wake: make(chan struct{}, 1), done: make(chan struct{}), notify: notify, inspect: inspect}
	go w.run()
	return w
}

func (w *Worker) Analyze(request Request) {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	if w.cancel != nil {
		w.cancel()
	}
	request.Ranges = slices.Clone(request.Ranges)
	request.AudioStreams = slices.Clone(request.AudioStreams)
	if request.Settings.FrameRate != nil {
		value := *request.Settings.FrameRate
		request.Settings.FrameRate = &value
	}
	if request.Settings.MaxBytes != nil {
		value := *request.Settings.MaxBytes
		request.Settings.MaxBytes = &value
	}
	w.request = request
	w.state = State{Generation: w.state.Generation + 1, Loading: true}
	w.mu.Unlock()
	w.signal()
}

func (w *Worker) Snapshot() State       { w.mu.Lock(); defer w.mu.Unlock(); return w.state }
func (w *Worker) Done() <-chan struct{} { return w.done }

func (w *Worker) Cancel() {
	w.mu.Lock()
	if w.cancel != nil {
		w.cancel()
	}
	w.state = State{Generation: w.state.Generation + 1}
	w.mu.Unlock()
}

func (w *Worker) Close() {
	w.mu.Lock()
	w.closed = true
	if w.cancel != nil {
		w.cancel()
	}
	w.mu.Unlock()
	w.signal()
}

func (w *Worker) signal() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func (w *Worker) run() {
	defer func() {
		close(w.done)
		if w.notify != nil {
			w.notify()
		}
	}()
	for range w.wake {
		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			return
		}
		if !w.state.Loading {
			w.mu.Unlock()
			continue
		}
		generation, request := w.state.Generation, w.request
		ctx, cancel := context.WithCancel(context.Background())
		w.cancel = cancel
		w.mu.Unlock()
		report, err := w.inspect(ctx, request)
		cancel()
		w.mu.Lock()
		current := !w.closed && w.state.Generation == generation
		if current {
			w.state.Loading, w.state.Report = false, report
			if err != nil {
				w.state.Error = err.Error()
			}
		}
		w.mu.Unlock()
		if current && w.notify != nil {
			w.notify()
		}
	}
}
