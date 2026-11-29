package exportqueue

import (
	"context"
	"errors"

	"video-editor/internal/cut"
	"video-editor/internal/diagnostics"
	"video-editor/internal/domain"
	"video-editor/internal/exportfile"
	"video-editor/internal/mediatools"
	"video-editor/internal/reencode"
)

type preparedCopy struct {
	trim *cut.TrimPlan
	join *cut.JoinPlan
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

func execute(ctx context.Context, tools mediatools.Paths, resources reencode.Resources, input Input, prepared *preparedCopy, progress func(reencode.Update)) (string, error) {
	target := exportfile.Target{Path: input.Destination, Policy: input.Collision, Replacement: input.Replacement}
	if _, err := target.Check("." + string(input.Request.Settings.Container)); err != nil {
		return "", err
	}
	if input.Request.Settings.Mode != domain.StreamCopy {
		ctx = diagnostics.WithExport(ctx, "queue", input.Profile.VideoEncoder)
		progress(reencode.Update{Stage: "Preparing export"})
		plan, err := reencode.Prepare(ctx, tools, input.Request, input.Profile, resources)
		if err != nil {
			return "", err
		}
		result, err := reencode.ExportTo(ctx, plan, target, progress)
		return result.Path, err
	}
	ctx = diagnostics.WithExport(ctx, "queue", "stream copy")
	progress(reencode.Update{Stage: "Preparing stream copy"})
	request := CopyRequest(input)
	preparation := diagnostics.BeginExportStage(ctx, diagnostics.ExportPrepare)
	if prepared == nil {
		prepared = &preparedCopy{}
		var err error
		if request.WholeSource || len(request.Ranges) == 1 {
			prepared.trim, err = cut.PrepareTrim(ctx, tools, request)
		} else {
			prepared.join, err = cut.PrepareJoin(ctx, tools, request)
		}
		if err != nil {
			return "", err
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
		return "", err
	}
	if input.CopyReview != "" && key != input.CopyReview {
		return "", errors.New("source or packet bounds changed since review; prepare this export again")
	}
	if adjusted && input.CopyReview == "" {
		return "", errors.New("review and accept the displayed packet bounds before adding this stream-copy job")
	}
	preparation.End()
	status := func(stage string) { progress(reencode.Update{Stage: stage}) }
	var result cut.TrimResult
	if prepared.trim != nil {
		result, err = cut.ExportTrimTo(ctx, tools, prepared.trim, target, adjusted, status)
	} else {
		result, err = cut.ExportJoinTo(ctx, tools, prepared.join, target, adjusted, status)
	}
	return result.Path, err
}
