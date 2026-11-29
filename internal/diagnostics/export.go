package diagnostics

import (
	"context"
	"time"
)

type ExportEvent struct {
	ID      uint64        `json:"id"`
	Origin  string        `json:"origin"`
	Encoder string        `json:"encoder"`
	Stage   string        `json:"stage"`
	Attempt int           `json:"attempt,omitempty"`
	Elapsed time.Duration `json:"elapsed_ns"`
}

type exportContext struct {
	recorder        *Recorder
	id              uint64
	origin, encoder string
	attempt         int
}

type exportKey struct{}

func WithExport(ctx context.Context, origin, encoder string) context.Context {
	r := Active()
	if r == nil || ctx.Value(exportKey{}) != nil {
		return ctx
	}
	return context.WithValue(ctx, exportKey{}, exportContext{recorder: r, id: r.exportID.Add(1), origin: origin, encoder: encoder})
}

func WithAttempt(ctx context.Context, attempt int) context.Context {
	if entry, ok := ctx.Value(exportKey{}).(exportContext); ok {
		entry.attempt = attempt
		return context.WithValue(ctx, exportKey{}, entry)
	}
	return ctx
}

type ExportStage struct {
	entry exportContext
	stage Stage
	start time.Time
}

func BeginExportStage(ctx context.Context, stage Stage) ExportStage {
	entry, _ := ctx.Value(exportKey{}).(exportContext)
	if entry.recorder == nil || entry.recorder.stopped.Load() {
		return ExportStage{}
	}
	return ExportStage{entry, stage, time.Now()}
}

func (s ExportStage) End() {
	r := s.entry.recorder
	if r == nil || r.stopped.Load() {
		return
	}
	d := time.Since(s.start)
	r.Observe(s.stage, d)
	// Export completions come from workers. This lock covers one fixed-size
	// record and is never held across callbacks, encoding or file I/O.
	r.exportMu.Lock()
	r.exports[r.exportWritten%ExportWindow] = ExportEvent{
		s.entry.id, s.entry.origin, s.entry.encoder, s.stage.String(), s.entry.attempt, d,
	}
	r.exportWritten++
	r.exportMu.Unlock()
}
