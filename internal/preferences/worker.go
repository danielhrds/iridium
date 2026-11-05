package preferences

import (
	"slices"
	"sync"
	"time"
)

const saveDelay = 250 * time.Millisecond

type State struct {
	Config              Config
	Revision, Processed uint64
	Closed              bool
	Notice, Error       string
}

type Worker struct {
	mu     sync.Mutex
	state  State
	reset  bool
	wake   chan struct{}
	done   chan struct{}
	notify func()
	store  *store
}

func Open(path string, notify func()) *Worker {
	store, config, notice, save := openStore(path)
	w := &Worker{state: State{Config: config, Notice: notice}, store: store, notify: notify, wake: make(chan struct{}, 1), done: make(chan struct{})}
	if store.blocked != nil {
		w.state.Error = store.blocked.Error()
	}
	if save {
		w.state.Revision = 1
		w.signal()
	}
	go w.run()
	return w
}

func (w *Worker) snapshot() State { w.mu.Lock(); defer w.mu.Unlock(); return w.state }

func (w *Worker) Snapshot() State {
	state := w.snapshot()
	state.Config.Profiles = slices.Clone(state.Config.Profiles)
	return state
}

func (w *Worker) Messages() (notice, saveError string) {
	state := w.snapshot()
	return state.Notice, state.Error
}

func (w *Worker) Done() <-chan struct{}     { return w.done }
func (w *Worker) Submit(config Config) bool { return w.submit(config, false) }
func (w *Worker) Reset() bool               { return w.submit(Defaults(), true) }

func (w *Worker) ResetExport() bool {
	config := w.Snapshot().Config
	config.Export = Defaults().Export
	return w.submit(config, true)
}

func (w *Worker) ResetShortcuts() bool {
	config := w.Snapshot().Config
	config.Shortcuts = Defaults().Shortcuts
	return w.submit(config, true)
}

func (w *Worker) ResetAppearance() bool {
	config := w.Snapshot().Config
	config.Appearance = DefaultAppearance()
	return w.submit(config, true)
}

func (w *Worker) submit(config Config, reset bool) bool {
	if config.Validate() != nil {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.state.Closed || !reset && config.Equal(w.state.Config) {
		return false
	}
	config.Profiles = slices.Clone(config.Profiles)
	w.state.Config = config
	w.state.Revision++
	w.reset = w.reset || reset
	w.signal()
	return true
}

func (w *Worker) signal() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func (w *Worker) Close() { w.mu.Lock(); w.state.Closed = true; w.signal(); w.mu.Unlock() }

func (w *Worker) run() {
	defer func() {
		if w.store.lock != nil {
			w.store.lock.Close()
		}
		close(w.done)
	}()
	for {
		<-w.wake
		if !w.snapshot().Closed {
			timer := time.NewTimer(saveDelay)
			waiting := true
			for waiting {
				select {
				case <-timer.C:
					waiting = false
				case <-w.wake:
					if w.snapshot().Closed {
						waiting = false
					} else {
						timer.Reset(saveDelay)
					}
				}
			}
			timer.Stop()
		}
		w.mu.Lock()
		state, reset := w.state, w.reset
		w.mu.Unlock()
		if state.Revision != state.Processed {
			err := w.store.write(state.Config, reset)
			w.mu.Lock()
			w.state.Processed = state.Revision
			if err != nil {
				w.state.Error = err.Error()
			} else {
				w.state.Error = ""
				if reset {
					w.state.Notice = ""
				}
				if w.state.Revision == state.Revision {
					w.reset = false
				}
			}
			w.mu.Unlock()
			if w.notify != nil {
				w.notify()
			}
		}
		w.mu.Lock()
		done := w.state.Closed && w.state.Revision == w.state.Processed
		w.mu.Unlock()
		if done {
			return
		}
	}
}
