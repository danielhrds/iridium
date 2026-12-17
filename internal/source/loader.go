package source

import (
	"context"
	"path/filepath"
	"sync"
	"time"

	"video-editor/internal/mediatools"
	"video-editor/internal/probe"
)

type State struct {
	Generation       uint64
	Path             string
	Loading          bool
	Metadata         probe.Metadata
	Identity         string
	KeyframeInterval time.Duration
	Error            string
}

// Loader inspects one source at a time and retains only the latest request.
// Published metadata is immutable; callers must not modify its slices or pointers.
type Loader struct {
	mu               sync.Mutex
	state            State
	cancel           context.CancelFunc
	closed           bool
	held             bool // Loading is published but the probe waits for Release
	wake             chan struct{}
	done             chan struct{}
	notify           func()
	read             func(context.Context, string) (probe.Metadata, error)
	identify         func(context.Context, string) (string, error)
	keyframeInterval func(context.Context, string) (time.Duration, error)
}

func New(ffprobe string, notify func(), identify func(context.Context, string) (string, error)) *Loader {
	var executable string
	l := newLoader(func(ctx context.Context, path string) (probe.Metadata, error) {
		if executable == "" {
			binary, err := mediatools.DiscoverFFprobe(ctx, ffprobe)
			if err != nil {
				return probe.Metadata{}, err
			}
			executable = binary.Path
		}
		return probe.Read(ctx, executable, path)
	}, notify, identify)
	l.keyframeInterval = func(ctx context.Context, path string) (time.Duration, error) {
		if executable == "" {
			return 0, nil
		}
		return probe.InitialKeyframeInterval(ctx, executable, path)
	}
	return l
}

func newLoader(read func(context.Context, string) (probe.Metadata, error), notify func(), identify func(context.Context, string) (string, error)) *Loader {
	l := &Loader{wake: make(chan struct{}, 1), done: make(chan struct{}), read: read, notify: notify, identify: identify}
	go l.worker()
	return l
}

func (l *Loader) Load(path string) {
	l.Hold(path)
	l.Release()
}

// Hold publishes path as loading without starting the probe yet, so the probe can wait for
// other startup work that reads the same disk. Release starts it.
func (l *Loader) Hold(path string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return
	}
	if l.cancel != nil {
		l.cancel()
	}
	l.state = State{Generation: l.state.Generation + 1, Path: path, Loading: true}
	l.held = true
}

// Release starts the probe of a held path.
func (l *Loader) Release() {
	l.mu.Lock()
	l.held = false
	l.mu.Unlock()
	l.signal()
}

func (l *Loader) Use(path string, metadata probe.Metadata, identity string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return
	}
	if l.cancel != nil {
		l.cancel()
	}
	l.state = State{Generation: l.state.Generation + 1, Path: path, Metadata: metadata, Identity: identity}
	l.held = false
}

func (l *Loader) Snapshot() State {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.state
}

func (l *Loader) Close() {
	l.mu.Lock()
	l.closed = true
	if l.cancel != nil {
		l.cancel()
	}
	l.mu.Unlock()
	l.signal()
}

func (l *Loader) Done() <-chan struct{} { return l.done }

func (l *Loader) signal() {
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

func (l *Loader) worker() {
	defer func() {
		close(l.done)
		if l.notify != nil {
			l.notify()
		}
	}()
	for range l.wake {
		l.mu.Lock()
		if l.closed {
			l.mu.Unlock()
			return
		}
		s := l.state
		if !s.Loading || l.held {
			l.mu.Unlock()
			continue
		}
		ctx, cancel := context.WithCancel(context.Background())
		l.cancel = cancel
		l.mu.Unlock()

		path, err := filepath.Abs(s.Path)
		if err == nil {
			s.Path = path
			s.Metadata, err = l.read(ctx, path)
			if err == nil && l.identify != nil {
				s.Identity, _ = l.identify(ctx, path)
			}
			if err == nil && l.keyframeInterval != nil {
				s.KeyframeInterval, _ = l.keyframeInterval(ctx, path)
			}
		}
		cancel()
		s.Loading = false
		if err != nil {
			s.Error = err.Error()
		}
		l.mu.Lock()
		current := !l.closed && l.state.Generation == s.Generation
		if current {
			l.state = s
		}
		l.mu.Unlock()
		if current && l.notify != nil {
			l.notify()
		}
	}
}
