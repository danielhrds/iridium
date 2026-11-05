package exportqueue

import (
	"context"
	"errors"
	"fmt"

	"video-editor/internal/cut"
	"video-editor/internal/domain"
	"video-editor/internal/exportfile"
	"video-editor/internal/mediatools"
	"video-editor/internal/reencode"
)

type preparedCopy struct {
	trim *cut.TrimPlan
	join *cut.JoinPlan
}

type publishedOutputError struct {
	path  string
	cause error
}

func (e *publishedOutputError) Error() string {
	return fmt.Sprintf("Output saved to %q, but cleanup failed: %v", e.path, e.cause)
}
func (e *publishedOutputError) Unwrap() error { return e.cause }

func exportResultError(path string, err error) error {
	if path != "" && err != nil {
		return &publishedOutputError{path: path, cause: err}
	}
	return err
}

func CopyRequest(input Input) cut.Request {
	r := input.Request
	request := cut.Request{VideoStream: r.VideoStream, AudioStreams: r.AudioStreams, Settings: r.Settings, WholeSource: input.CopyWholeSource}
	for _, asset := range r.Project.Assets {
		if asset.ID == r.VideoSourceID() {
			request.Path = asset.Path
			break
		}
	}
	if !request.WholeSource {
		for _, clip := range r.Project.Clips {
			request.Ranges = append(request.Ranges, clip.Range)
		}
	}
	return request
}

func execute(ctx context.Context, tools mediatools.Paths, resources reencode.Resources, input Input, prepared *preparedCopy, progress func(reencode.Update)) error {
	if _, err := exportfile.ResolveDestination(input.Destination, "."+string(input.Request.Settings.Container)); err != nil {
		return err
	}
	if input.Request.Settings.Mode != domain.StreamCopy {
		progress(reencode.Update{Stage: "Preparing export"})
		plan, err := reencode.Prepare(ctx, tools, input.Request, input.Profile, resources)
		if err != nil {
			return err
		}
		result, err := reencode.Export(ctx, plan, input.Destination, progress)
		return exportResultError(result.Path, err)
	}
	progress(reencode.Update{Stage: "Preparing stream copy"})
	request := CopyRequest(input)
	if prepared == nil {
		prepared = &preparedCopy{}
		var err error
		if request.WholeSource || len(request.Ranges) == 1 {
			prepared.trim, err = cut.PrepareTrim(ctx, tools, request)
		} else {
			prepared.join, err = cut.PrepareJoin(ctx, tools, request)
		}
		if err != nil {
			return err
		}
	}
	var key string
	var adjusted bool
	var err error
	if prepared.trim != nil {
		key, err = prepared.trim.ReviewKey(request)
		adjusted = prepared.trim.Adjusted
	} else {
		key, err = prepared.join.ReviewKey(request)
		adjusted = prepared.join.Adjusted
	}
	if err != nil {
		return err
	}
	if input.CopyReview != "" && key != input.CopyReview {
		return errors.New("source or packet bounds changed since review; prepare this export again")
	}
	if adjusted && input.CopyReview == "" {
		return errors.New("review and accept the displayed packet bounds before adding this stream-copy job")
	}
	status := func(stage string) { progress(reencode.Update{Stage: stage}) }
	var result cut.TrimResult
	if prepared.trim != nil {
		result, err = cut.ExportTrim(ctx, tools, prepared.trim, input.Destination, adjusted, status)
	} else {
		result, err = cut.ExportJoin(ctx, tools, prepared.join, input.Destination, adjusted, status)
	}
	return exportResultError(result.Path, err)
}
