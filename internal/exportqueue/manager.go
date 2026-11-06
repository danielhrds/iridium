package exportqueue

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"video-editor/internal/cut"
	"video-editor/internal/exportfile"
	"video-editor/internal/ffmpeg"
	"video-editor/internal/mediatools"
	"video-editor/internal/reencode"
)

const MaxJobs = 64

type Options struct {
	Path      string
	Tools     mediatools.Paths
	Resources reencode.Resources
	Wake      func()
}

type Snapshot struct {
	Loaded, Enabled, Closed bool
	Count                   int
	RunningID, Revision     uint64
	Cancelling              bool
	Progress                reencode.Update
	StorageError            string
}

type Row struct {
	Status
	Destination string
}

type queueExecutor func(context.Context, Input, *preparedCopy, func(reencode.Update)) (string, error)

type Manager struct {
	mu                sync.Mutex
	state             Snapshot
	jobs              []*Job
	prepared          map[uint64]*preparedCopy
	nextID            uint64
	workspaceJournal  string
	options           Options
	ctx               context.Context
	cancel            context.CancelFunc
	runningCancel     context.CancelFunc
	runWake, saveWake chan struct{}
	runDone, done     chan struct{}
	execute           queueExecutor
}

func New(options Options) *Manager { return newManager(options, nil) }

func newManager(options Options, executor queueExecutor) *Manager {
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{
		options: options, ctx: ctx, cancel: cancel, nextID: 1,
		prepared: make(map[uint64]*preparedCopy),
		runWake:  make(chan struct{}, 1), saveWake: make(chan struct{}, 1),
		runDone: make(chan struct{}), done: make(chan struct{}),
	}
	if executor == nil {
		executor = func(ctx context.Context, input Input, prepared *preparedCopy, update func(reencode.Update)) (string, error) {
			return execute(ctx, options.Tools, options.Resources, input, prepared, update)
		}
	}
	m.execute = executor
	go m.run()
	go m.persist()
	return m
}

func signal(channel chan struct{}) {
	select {
	case channel <- struct{}{}:
	default:
	}
}
func (m *Manager) wake() {
	if m.options.Wake != nil {
		m.options.Wake()
	}
}
func (m *Manager) changed() {
	m.state.Revision++
	m.state.Count = len(m.jobs)
	signal(m.saveWake)
	signal(m.runWake)
}
func (m *Manager) Snapshot() Snapshot    { m.mu.Lock(); defer m.mu.Unlock(); return m.state }
func (m *Manager) Done() <-chan struct{} { return m.done }
func (m *Manager) Rows() []Row {
	m.mu.Lock()
	defer m.mu.Unlock()
	rows := make([]Row, len(m.jobs))
	for i, job := range m.jobs {
		rows[i] = Row{Status: job.Status(), Destination: job.input.Destination}
	}
	return rows
}
func (m *Manager) CopyInput(id uint64) (Input, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, job := range m.jobs {
		if job.Status().ID == id {
			return job.CopyInput(), true
		}
	}
	return Input{}, false
}

func (m *Manager) Add(input Input) (uint64, error) { return m.add(input, nil) }
func (m *Manager) AddPreparedCopy(input Input, trim *cut.TrimPlan, join *cut.JoinPlan) (uint64, error) {
	if (trim == nil) == (join == nil) {
		return 0, errors.New("one prepared stream-copy plan is required")
	}
	request := CopyRequest(input)
	var err error
	if trim != nil {
		input.CopyReview, err = trim.ReviewKey(request)
	} else {
		input.CopyReview, err = join.ReviewKey(request)
	}
	if err != nil {
		return 0, err
	}
	return m.add(input, &preparedCopy{trim: trim, join: join})
}

func (m *Manager) add(input Input, prepared *preparedCopy) (uint64, error) {
	defer m.wake()
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.state.Loaded || m.state.Closed {
		return 0, errors.New("export queue is unavailable")
	}
	if len(m.jobs) >= MaxJobs || m.nextID == math.MaxUint64 {
		return 0, errors.New("export queue is full; remove finished jobs")
	}
	job, err := NewJob(m.nextID, input)
	if err != nil {
		return 0, err
	}
	if input.Collision != exportfile.Rename && input.Collision != exportfile.Skip {
		for _, existing := range m.jobs {
			a, b := existing.input.Destination, job.input.Destination
			if a == b || runtime.GOOS == "windows" && strings.EqualFold(a, b) {
				return 0, errors.New("destination is already used by a queued job")
			}
		}
	}
	m.jobs = append(m.jobs, job)
	if prepared != nil {
		m.prepared[m.nextID] = prepared
	}
	id := m.nextID
	m.nextID++
	m.changed()
	return id, nil
}

func (m *Manager) Start() {
	defer m.wake()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state.Loaded && !m.state.Closed {
		m.state.Enabled = true
		signal(m.runWake)
	}
}
func (m *Manager) Pause() { m.mu.Lock(); m.state.Enabled = false; m.mu.Unlock(); m.wake() }

func (m *Manager) Cancel(id uint64) bool {
	var cancel context.CancelFunc
	m.mu.Lock()
	if m.state.Closed {
		m.mu.Unlock()
		return false
	}
	for _, job := range m.jobs {
		status := job.Status()
		if status.ID != id {
			continue
		}
		switch status.State {
		case Pending:
			_ = job.Cancel()
			delete(m.prepared, id)
		case Running:
			if m.state.Cancelling || m.runningCancel == nil {
				m.mu.Unlock()
				return false
			}
			m.state.Cancelling = true
			m.state.Progress.Stage = "Cancelling export..."
			cancel = m.runningCancel
		default:
			m.mu.Unlock()
			return false
		}
		m.changed()
		m.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		m.wake()
		return true
	}
	m.mu.Unlock()
	return false
}

func (m *Manager) Retry(id uint64) (uint64, error) {
	return m.retry(id, nil)
}

func (m *Manager) RetryTo(id uint64, target exportfile.Target) (uint64, error) {
	return m.retry(id, &target)
}

func (m *Manager) retry(id uint64, target *exportfile.Target) (uint64, error) {
	defer m.wake()
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.state.Loaded || m.state.Closed {
		return 0, errors.New("export queue is unavailable")
	}
	if m.nextID == math.MaxUint64 {
		return 0, errors.New("export job IDs are exhausted")
	}
	for i, previous := range m.jobs {
		status := previous.Status()
		if status.ID != id {
			continue
		}
		if status.State != Failed && status.State != Cancelled {
			return 0, errors.New("only failed or cancelled jobs can be retried")
		}
		input := previous.input
		if target != nil {
			input.Destination, input.Collision, input.Replacement = target.Path, target.Policy, target.Replacement
		}
		next, err := NewJob(m.nextID, input)
		if err != nil {
			return 0, err
		}
		m.jobs = append(slices.Delete(m.jobs, i, i+1), next)
		delete(m.prepared, id)
		id = m.nextID
		m.nextID++
		m.changed()
		return id, nil
	}
	return 0, errors.New("export job no longer exists")
}

func (m *Manager) Move(id uint64, direction int) bool {
	defer m.wake()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state.Closed || direction != -1 && direction != 1 {
		return false
	}
	for i, job := range m.jobs {
		if status := job.Status(); status.ID == id && status.State == Pending {
			for j := i + direction; j >= 0 && j < len(m.jobs); j += direction {
				if m.jobs[j].Status().State == Pending {
					m.jobs[i], m.jobs[j] = m.jobs[j], m.jobs[i]
					m.changed()
					return true
				}
			}
		}
	}
	return false
}
func (m *Manager) Remove(id uint64) bool {
	defer m.wake()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state.Closed {
		return false
	}
	for i, job := range m.jobs {
		status := job.Status()
		if status.ID == id && status.State != Running {
			if status.State == Pending {
				_ = job.Cancel()
			}
			m.jobs = slices.Delete(m.jobs, i, i+1)
			delete(m.prepared, id)
			m.changed()
			return true
		}
	}
	return false
}
func (m *Manager) ClearFinished() {
	defer m.wake()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state.Closed {
		return
	}
	before := len(m.jobs)
	m.jobs = slices.DeleteFunc(m.jobs, func(job *Job) bool { state := job.Status().State; return state != Pending && state != Running })
	if len(m.jobs) != before {
		m.changed()
	}
}
func (m *Manager) Close() {
	m.mu.Lock()
	m.state.Closed = true
	m.state.Enabled = false
	m.mu.Unlock()
	m.cancel()
	signal(m.runWake)
}

func (m *Manager) run() {
	defer func() { close(m.runDone); signal(m.saveWake) }()
	for {
		m.mu.Lock()
		var next *Job
		if m.state.Enabled && m.state.Loaded && !m.state.Closed {
			for _, job := range m.jobs {
				if job.Status().State == Pending {
					next = job
					break
				}
			}
			if next == nil {
				m.state.Enabled = false
			}
		}
		if next == nil {
			closed := m.state.Closed
			m.mu.Unlock()
			m.wake()
			if closed {
				return
			}
			<-m.runWake
			continue
		}
		_ = next.Start()
		id := next.Status().ID
		m.state.RunningID = id
		ctx, cancel := context.WithCancel(m.ctx)
		m.runningCancel = cancel
		m.state.Progress = reencode.Update{Stage: "Preparing export"}
		prepared := m.prepared[id]
		journal := m.workspaceJournal
		m.changed()
		m.mu.Unlock()
		m.wake()
		path, err := ffmpeg.RunWithWorkspaceRecovery(ctx, journal, filepath.Dir(next.input.Destination), func(ctx context.Context) (string, error) {
			return m.execute(ctx, next.input, prepared, func(update reencode.Update) { m.updateProgress(id, update) })
		})
		m.mu.Lock()
		var recovery *exportfile.RecoveryError
		switch {
		case err == nil:
			_ = next.transition(Completed, "", path)
		case path != "":
			_ = next.fail(fmt.Errorf("Output saved to %q, but cleanup failed: %w", path, err), path)
		case errors.As(err, &recovery):
			_ = next.Fail(err)
		case ctx.Err() != nil || m.state.Cancelling || errors.Is(err, context.Canceled):
			_ = next.Cancel()
		case errors.Is(err, exportfile.ErrSkipped):
			_ = next.transition(Skipped, exportfile.ErrSkipped.Error(), "")
		default:
			_ = next.Fail(err)
		}
		delete(m.prepared, id)
		m.state.RunningID = 0
		m.runningCancel = nil
		m.state.Cancelling = false
		m.state.Progress = reencode.Update{}
		m.changed()
		m.mu.Unlock()
		cancel()
		m.wake()
	}
}

func (m *Manager) updateProgress(id uint64, update reencode.Update) {
	m.mu.Lock()
	if m.state.RunningID != id || m.state.Cancelling || m.state.Closed {
		m.mu.Unlock()
		return
	}
	m.state.Progress = update
	m.mu.Unlock()
	m.wake()
}

func restore(saved document) ([]*Job, error) {
	jobs := make([]*Job, 0, len(saved.Jobs))
	seen := make(map[uint64]bool)
	for _, record := range saved.Jobs {
		s := record.Status
		if seen[s.ID] || s.ID >= saved.NextID || !filepath.IsAbs(record.Input.Destination) {
			return nil, errors.New("saved queue has invalid job identities or paths")
		}
		for _, asset := range record.Input.Request.Project.Assets {
			if !filepath.IsAbs(asset.Path) {
				return nil, errors.New("saved queue has a relative media path")
			}
		}
		for _, audio := range record.Input.Request.ExternalAudio {
			if !filepath.IsAbs(audio.Path) {
				return nil, errors.New("saved queue has a relative audio path")
			}
		}
		job, err := NewJob(s.ID, record.Input)
		if err != nil {
			return nil, fmt.Errorf("saved job %d: %w", s.ID, err)
		}
		if s.OutputPath != "" && ((s.State != Completed && s.State != Failed) || !filepath.IsAbs(s.OutputPath) ||
			!strings.EqualFold(filepath.Ext(s.OutputPath), filepath.Ext(job.input.Destination))) {
			return nil, errors.New("saved queue has an invalid output path")
		}
		switch s.State {
		case Pending, Completed, Cancelled:
			if s.Error != "" {
				return nil, errors.New("saved queue has an unexpected diagnostic")
			}
		case Failed, Skipped:
			if strings.TrimSpace(s.Error) == "" {
				return nil, errors.New("saved queue has a missing diagnostic")
			}
		case Running:
			s.State, s.Error = Failed, "Interrupted before completion; output was not confirmed."
		default:
			return nil, errors.New("saved queue has an invalid job state")
		}
		job.status = s
		jobs = append(jobs, job)
		seen[s.ID] = true
	}
	return jobs, nil
}

func (m *Manager) persist() {
	defer close(m.done)
	storage, saved, err := openStore(m.options.Path)
	var jobs []*Job
	if err == nil {
		jobs, err = restore(saved)
	}
	if err != nil {
		if storage != nil && storage.lock != nil {
			storage.lock.Close()
		}
		storage = &store{}
		saved.NextID = 1
	}
	defer func() {
		if storage.lock != nil {
			storage.lock.Close()
		}
	}()
	var journal, recoveryError string
	if err == nil && storage.lock != nil {
		journal = storage.path + ".workspaces"
		if cleanupErr := ffmpeg.RecoverWorkspaces(journal); cleanupErr != nil {
			recoveryError = "Cannot clean interrupted export files: " + cleanupErr.Error()
		}
	}
	m.mu.Lock()
	m.jobs = jobs
	m.nextID = saved.NextID
	m.workspaceJournal = journal
	m.state.Loaded = true
	m.state.StorageError = recoveryError
	if err != nil {
		m.state.StorageError = "Queue persistence unavailable: " + err.Error()
	}
	m.changed()
	m.mu.Unlock()
	m.wake()
	for {
		<-m.saveWake
		m.mu.Lock()
		doc := document{Version: storeVersion, NextID: m.nextID, Jobs: make([]record, len(m.jobs))}
		revision := m.state.Revision
		for i, job := range m.jobs {
			doc.Jobs[i] = record{Input: job.input, Status: job.Status()}
		}
		m.mu.Unlock()
		writeErr := storage.write(doc)
		m.mu.Lock()
		previous := m.state.StorageError
		if writeErr != nil {
			m.state.StorageError = "Cannot save export queue: " + writeErr.Error()
		} else if err == nil {
			m.state.StorageError = recoveryError
		}
		changed := previous != m.state.StorageError
		m.mu.Unlock()
		if changed {
			m.wake()
		}
		select {
		case <-m.runDone:
			m.mu.Lock()
			current := m.state.Revision
			m.mu.Unlock()
			if current == revision {
				return
			}
			signal(m.saveWake)
		default:
		}
	}
}
