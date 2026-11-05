package exportqueue

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"video-editor/internal/domain"
	"video-editor/internal/exportfile"
	"video-editor/internal/reencode"
)

type State string

const (
	Pending   State = "pending"
	Running   State = "running"
	Completed State = "completed"
	Cancelled State = "cancelled"
	Failed    State = "failed"
	Skipped   State = "skipped"
)

var ErrInvalidTransition = errors.New("invalid export job transition")

type Input struct {
	Request         domain.ExportRequest
	Profile         reencode.Profile
	Destination     string
	CopyReview      string
	CopyWholeSource bool
	Collision       exportfile.CollisionPolicy `json:",omitempty"`
	Replacement     *exportfile.Replacement    `json:"-"`
}

type Status struct {
	ID         uint64
	State      State
	Error      string
	OutputPath string `json:",omitempty"`
}

type Job struct {
	input  Input
	mu     sync.Mutex
	status Status
}

func NewJob(id uint64, input Input) (*Job, error) {
	if id == 0 {
		return nil, errors.New("export job needs a nonzero ID")
	}
	if err := input.Request.Validate(); err != nil {
		return nil, fmt.Errorf("export request: %w", err)
	}
	if input.Request.Settings.Mode == domain.StreamCopy {
		if input.CopyWholeSource {
			clips := input.Request.Project.Clips
			if len(clips) != 1 || clips[0].Range.Start.Ticks != 0 {
				return nil, errors.New("whole-source copy requires the complete source range")
			}
			for _, asset := range input.Request.Project.Assets {
				if asset.ID == input.Request.VideoSourceID() {
					if asset.Duration == nil {
						return nil, errors.New("whole-source copy needs the source duration")
					}
					equal, err := clips[0].Range.End.Compare(*asset.Duration)
					if err != nil || equal != 0 {
						return nil, errors.New("whole-source copy requires the complete source range")
					}
				}
			}
		}
		if !input.Profile.Resolution.Source() {
			return nil, errors.New("stream copy requires Source resolution")
		}
		if input.CopyReview != "" {
			if key, err := hex.DecodeString(input.CopyReview); err != nil || len(key) != sha256.Size {
				return nil, errors.New("invalid packet-boundary review")
			}
		}
	} else if err := input.Profile.ValidateExport(input.Request.Settings, input.Request.AudioCount() > 0); err != nil {
		return nil, fmt.Errorf("export profile: %w", err)
	}
	if input.Request.Settings.Mode != domain.StreamCopy && (input.CopyReview != "" || input.CopyWholeSource) {
		return nil, errors.New("packet-boundary review requires stream copy")
	}
	var err error
	input.Destination, err = absolutePath(input.Destination)
	if err != nil {
		return nil, fmt.Errorf("export destination: %w", err)
	}
	if !strings.EqualFold(filepath.Ext(input.Destination), "."+string(input.Request.Settings.Container)) {
		return nil, fmt.Errorf("destination extension must be .%s", input.Request.Settings.Container)
	}
	if input.Collision != "" && !input.Collision.Valid() || input.Replacement != nil && input.Collision != exportfile.Overwrite {
		return nil, errors.New("invalid export collision policy or replacement approval")
	}
	input.Request = input.Request.Clone()
	paths := make(map[string]string)
	resolve := func(path string) (string, error) {
		if resolved, ok := paths[path]; ok {
			return resolved, nil
		}
		resolved, err := absolutePath(path)
		if err == nil {
			paths[path] = resolved
		}
		return resolved, err
	}
	for i := range input.Request.Project.Assets {
		asset := &input.Request.Project.Assets[i]
		asset.Path, err = resolve(asset.Path)
		if err != nil {
			return nil, fmt.Errorf("source asset %q: %w", asset.ID, err)
		}
	}
	for i := range input.Request.ExternalAudio {
		audio := &input.Request.ExternalAudio[i]
		audio.Path, err = resolve(audio.Path)
		if err != nil {
			return nil, fmt.Errorf("external audio: %w", err)
		}
	}
	return &Job{input: input, status: Status{ID: id, State: Pending}}, nil
}

func absolutePath(path string) (string, error) {
	if strings.TrimSpace(path) == "" || strings.ContainsRune(path, 0) {
		return "", errors.New("file path must not be empty or contain a null character")
	}
	resolved, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if !filepath.IsLocal(filepath.Base(resolved)) {
		return "", errors.New("file path must name an ordinary file")
	}
	return resolved, nil
}

func (j *Job) CopyInput() Input {
	input := j.input
	input.Request = input.Request.Clone()
	return input
}

func (j *Job) Status() Status {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.status
}

func (j *Job) Start() error    { return j.transition(Running, "", "") }
func (j *Job) Complete() error { return j.transition(Completed, "", "") }
func (j *Job) Cancel() error   { return j.transition(Cancelled, "", "") }

func (j *Job) Fail(cause error) error {
	return j.fail(cause, "")
}

func (j *Job) fail(cause error, outputPath string) error {
	if cause == nil {
		return errors.New("failed export job needs an error description")
	}
	diagnostic := cause.Error()
	if strings.TrimSpace(diagnostic) == "" {
		return errors.New("failed export job needs an error description")
	}
	return j.transition(Failed, diagnostic, outputPath)
}

func (j *Job) transition(next State, diagnostic, outputPath string) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	allowed := j.status.State == Pending && (next == Running || next == Cancelled) ||
		j.status.State == Running && (next == Completed || next == Cancelled || next == Failed || next == Skipped)
	if !allowed {
		return fmt.Errorf("%w: %s -> %s", ErrInvalidTransition, j.status.State, next)
	}
	j.status.State, j.status.Error, j.status.OutputPath = next, diagnostic, outputPath
	return nil
}
