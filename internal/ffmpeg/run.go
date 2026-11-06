package ffmpeg

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

func mediaEnvironment() []string {
	// FFREPORT can name an arbitrary file; managed jobs keep diagnostics in memory.
	environment := os.Environ()
	filtered := environment[:0]
	for _, variable := range environment {
		name, _, _ := strings.Cut(variable, "=")
		if !strings.EqualFold(name, "FFREPORT") {
			filtered = append(filtered, variable)
		}
	}
	return filtered
}

var (
	ErrBusy     = errors.New("FFmpeg workspace is in use")
	ErrClosed   = errors.New("FFmpeg workspace is closed")
	ErrProgress = errors.New("invalid FFmpeg progress")
	ErrCleanup  = errors.New("FFmpeg temporary cleanup failed")
)

type Request struct {
	Executable string
	Arguments  []string
	OutputName string
}

type Result struct {
	OutputPath   string
	PID          int
	ExitCode     int
	Log          string
	LogTruncated bool
	Progress     Progress
}

type Workspace struct {
	directory string
	identity  os.FileInfo
	updates   chan Progress
	mu        sync.Mutex
	busy      bool
	closed    bool
	cleaned   bool
}

// NewWorkspaceContext uses the queue's recorded workspace when the export has one.
func NewWorkspaceContext(ctx context.Context, parent string) (*Workspace, error) {
	parent, err := workspaceParent(ctx, parent)
	if err != nil {
		return nil, err
	}
	return NewWorkspace(parent)
}

func NewWorkspace(parent string) (*Workspace, error) {
	if parent == "" {
		parent = os.TempDir()
	}
	parent, err := filepath.Abs(parent)
	if err != nil {
		return nil, fmt.Errorf("resolve temporary parent: %w", err)
	}
	directory, err := os.MkdirTemp(parent, "video-editor-")
	if err != nil {
		return nil, fmt.Errorf("create FFmpeg workspace: %w", err)
	}
	file, err := os.Open(directory)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("open new FFmpeg workspace: %w", err), os.Remove(directory))
	}
	// Handle-based Stat eagerly captures Windows file identity.
	identity, statErr := file.Stat()
	closeErr := file.Close()
	if statErr != nil || closeErr != nil {
		return nil, errors.Join(fmt.Errorf("inspect new FFmpeg workspace: %w", errors.Join(statErr, closeErr)), os.Remove(directory))
	}
	return &Workspace{directory: directory, identity: identity, updates: make(chan Progress, 1)}, nil
}

func (workspace *Workspace) Directory() string {
	return workspace.directory
}

func (workspace *Workspace) Updates() <-chan Progress {
	return workspace.updates
}

func (workspace *Workspace) Run(ctx context.Context, request Request) (Result, error) {
	if err := workspace.begin(); err != nil {
		return Result{ExitCode: -1}, err
	}
	defer workspace.release()

	outputPath, err := workspace.validate(request)
	if err != nil {
		return Result{ExitCode: -1}, err
	}
	result, err := workspace.execute(ctx, request, outputPath)
	if err != nil {
		return result, errors.Join(err, workspace.cleanup())
	}
	return result, nil
}

func (workspace *Workspace) Close() error {
	workspace.mu.Lock()
	if workspace.cleaned || workspace.directory == "" {
		workspace.mu.Unlock()
		return nil
	}
	if workspace.busy {
		workspace.mu.Unlock()
		return ErrBusy
	}
	workspace.busy = true
	workspace.mu.Unlock()
	defer workspace.release()
	return workspace.cleanup()
}

func (workspace *Workspace) begin() error {
	workspace.mu.Lock()
	defer workspace.mu.Unlock()
	if workspace.closed || workspace.directory == "" {
		return ErrClosed
	}
	if workspace.busy {
		return ErrBusy
	}
	workspace.busy = true
	return nil
}

func (workspace *Workspace) release() {
	workspace.mu.Lock()
	workspace.busy = false
	workspace.mu.Unlock()
}

func (workspace *Workspace) cleanup() error {
	workspace.mu.Lock()
	if !workspace.closed {
		workspace.closed = true
		close(workspace.updates)
	}
	workspace.mu.Unlock()

	info, err := os.Lstat(workspace.directory)
	if err == nil {
		if !os.SameFile(workspace.identity, info) {
			return fmt.Errorf("%w: directory %q was replaced; refusing to delete it", ErrCleanup, workspace.directory)
		}
		err = os.RemoveAll(workspace.directory)
	}
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("%w at %q: %w", ErrCleanup, workspace.directory, err)
	}
	workspace.mu.Lock()
	workspace.cleaned = true
	workspace.mu.Unlock()
	return nil
}

func (workspace *Workspace) validate(request Request) (string, error) {
	if !filepath.IsAbs(request.Executable) {
		return "", errors.New("FFmpeg executable must be an absolute path resolved by media tool discovery")
	}
	if !filepath.IsLocal(request.OutputName) || filepath.Base(request.OutputName) != request.OutputName || request.OutputName == "." {
		return "", errors.New("FFmpeg output must be a local filename inside its workspace")
	}
	for _, argument := range request.Arguments {
		option, _, _ := strings.Cut(argument, "=")
		switch option {
		case "-y", "-n", "-progress", "-stdin", "-nostdin", "-stats", "-nostats", "-stats_period", "-report":
			return "", fmt.Errorf("FFmpeg option %q is managed by the executor", option)
		}
	}
	outputPath := filepath.Join(workspace.directory, request.OutputName)
	if _, err := os.Lstat(outputPath); err == nil {
		return "", fmt.Errorf("FFmpeg output %q already exists; choose another temporary filename", outputPath)
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("inspect FFmpeg output %q: %w", outputPath, err)
	}
	return outputPath, nil
}

func (workspace *Workspace) execute(parent context.Context, request Request, outputPath string) (Result, error) {
	result := Result{OutputPath: outputPath, ExitCode: -1}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	workspace.publish(Progress{})

	arguments := []string{"-hide_banner", "-nostdin", "-nostats", "-n", "-progress", "pipe:1", "-stats_period", "0.5"}
	arguments = append(arguments, request.Arguments...)
	arguments = append(arguments, outputPath)
	command := exec.CommandContext(ctx, request.Executable, arguments...)
	command.Dir = workspace.directory
	command.WaitDelay = time.Second
	command.Env = mediaEnvironment()
	progress := progressWriter{publish: workspace.publish, cancel: cancel}
	log := newLogTail()
	command.Stdout, command.Stderr = &progress, log
	configureCommand(command)
	if err := startExportCommand(ctx, command); err != nil {
		if parent.Err() != nil {
			err = parent.Err()
		}
		return result, fmt.Errorf("start FFmpeg at %q: %w", request.Executable, err)
	}
	result.PID = command.Process.Pid
	waitErr := command.Wait()
	if command.ProcessState != nil {
		result.ExitCode = command.ProcessState.ExitCode()
	}
	result.Log, result.LogTruncated = log.text(), log.truncated
	result.Progress = progress.last
	if parent.Err() != nil {
		return result, fmt.Errorf("FFmpeg interrupted: %w", parent.Err())
	}
	if progress.err != nil {
		return result, progress.err
	}
	if waitErr != nil {
		return result, fmt.Errorf("FFmpeg execution failed: %w; %s", waitErr, strings.TrimSpace(result.Log))
	}
	if len(progress.pending) != 0 || !progress.last.Done {
		return result, fmt.Errorf("%w: missing complete progress=end record", ErrProgress)
	}
	return result, nil
}

func (workspace *Workspace) publish(progress Progress) {
	select {
	case workspace.updates <- progress:
		return
	default:
	}
	select {
	case <-workspace.updates:
	default:
	}
	select {
	case workspace.updates <- progress:
	default:
	}
}
