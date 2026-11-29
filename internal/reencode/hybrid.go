package reencode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"video-editor/internal/cut"
	"video-editor/internal/diagnostics"
	"video-editor/internal/domain"
	"video-editor/internal/exportfile"
	"video-editor/internal/ffmpeg"
	"video-editor/internal/probe"
)

func (p *ExportPlan) prepareCopiedVideo(ctx context.Context, request domain.ExportRequest, duration time.Duration) error {
	r := cut.Request{Path: p.plan.inputPath, VideoStream: request.VideoStream, Settings: domain.ExportSettings{Mode: domain.StreamCopy, Container: request.Settings.Container}}
	for _, clip := range request.Project.Clips {
		r.Ranges = append(r.Ranges, clip.Range)
	}
	if len(r.Ranges) == 1 && r.Ranges[0].Start.Ticks == 0 {
		end, err := domain.RescaleTicks(r.Ranges[0].End.Ticks, r.Ranges[0].End.TimeBase, domain.Rational{Numerator: 1, Denominator: int64(time.Second)})
		if err != nil {
			return err
		}
		if time.Duration(end) == duration {
			r.WholeSource, r.Ranges = true, nil
		}
	}
	copy, err := cut.PrepareVideo(ctx, p.tools, r)
	if err != nil {
		return fmt.Errorf("hybrid video copy: %w; use Lossless analysis to choose verified video boundaries, or use Precise / Re-encode", err)
	}
	target, err := domain.RescaleTicks(p.plan.targetDuration.Ticks, p.plan.targetDuration.TimeBase, domain.Rational{Numerator: 1, Denominator: int64(time.Second)})
	if err != nil {
		return err
	}
	tick, err := domain.RescaleTicks(1, p.videoTimeBase, domain.Rational{Numerator: 1, Denominator: int64(time.Second)})
	if err != nil {
		return err
	}
	if !nearTicks(int64(copy.Duration()), target, max(tick, int64(time.Microsecond))+int64(time.Microsecond)) {
		return fmt.Errorf("copied video ends at %s but the timeline ends at %s; use Precise / Re-encode to change video duration", copy.Duration(), time.Duration(target))
	}
	p.copyVideo = copy
	return nil
}

func (p *ExportPlan) exportHybrid(ctx context.Context, target exportfile.Target, sources []string, notify func(Update)) (result Result, err error) {
	ctx = diagnostics.WithAttempt(ctx, 1)
	w, err := ffmpeg.NewWorkspaceContext(ctx, filepath.Dir(target.Path))
	if err != nil {
		return result, err
	}
	defer func() { err = errors.Join(err, w.Close()) }()
	status := func(stage string) {
		if notify != nil {
			notify(Update{Stage: stage})
		}
	}
	sourceRead := diagnostics.BeginExportStage(ctx, diagnostics.ExportReference)
	copied, err := p.copyVideo.Write(ctx, p.tools, w, status)
	sourceRead.End()
	if err != nil {
		return result, err
	}
	defer func() { err = errors.Join(err, copied.Close()) }()
	reference := ""
	if len(p.streams) > 1 {
		args := append(p.plan.filterArguments(p.resources.Threads), "-c:a", "pcm_s32le", "-f", "framecrc")
		audioReference := diagnostics.BeginExportStage(ctx, diagnostics.ExportReference)
		ref, e := p.run(ctx, w, "Reading edited audio timeline", ffmpeg.Request{Executable: p.tools.FFmpeg, Arguments: args, OutputName: "audio-reference.crc"}, notify)
		audioReference.End()
		if e != nil {
			return result, e
		}
		reference = ref.OutputPath
	}
	args := p.hybridArguments(copied.Path(), copied.VideoStart())
	encoding := diagnostics.BeginExportStage(ctx, diagnostics.ExportEncode)
	out, err := p.run(ctx, w, "Copying video / encoding audio", ffmpeg.Request{Executable: p.tools.FFmpeg, Arguments: args, OutputName: "hybrid." + string(p.plan.container)}, notify)
	encoding.End()
	if err != nil {
		return result, err
	}
	status("Checking copied video packets")
	verification := diagnostics.BeginExportStage(ctx, diagnostics.ExportVerify)
	video, err := copied.VerifyVideo(ctx, out.OutputPath)
	if err != nil {
		return result, err
	}
	decode := []string{"-v", "error", "-xerror", "-err_detect", "explode", "-copyts", "-threads", fmt.Sprint(p.resources.Threads), "-protocol_whitelist", "file", "-i", out.OutputPath, "-map", "0:v", "-map", "0:a?"}
	decode = append(decode, timelineArguments(p.video.PixelFormat)...)
	decoded, err := p.run(ctx, w, "Checking hybrid timeline", ffmpeg.Request{Executable: p.tools.FFmpeg, Arguments: decode, OutputName: "hybrid-timeline.crc"}, notify)
	if err != nil {
		return result, err
	}
	metadata, err := probe.Read(ctx, p.tools.FFprobe, out.OutputPath)
	if err != nil {
		return result, err
	}
	result, err = p.verifyHybrid(ctx, reference, decoded.OutputPath, metadata, video)
	verification.End()
	if err != nil {
		return Result{}, err
	}
	if err = p.checkSource(); err != nil {
		return Result{}, err
	}
	info, err := os.Stat(out.OutputPath)
	if err != nil {
		return Result{}, err
	}
	path, err := publishExport(ctx, target, out.OutputPath, sources)
	if path == "" {
		return Result{}, err
	}
	result.Path, result.Bytes, result.Attempts = path, info.Size(), 1
	return result, err
}

func (p *ExportPlan) hybridArguments(video string, start time.Duration) []string {
	args := p.plan.inputOptions(p.resources.Threads)
	if start != 0 {
		args = append(args, "-itsoffset", fmt.Sprintf("%.9f", start.Seconds()))
	}
	args = append(args, "-protocol_whitelist", "file", "-i", video)
	if p.plan.filterGraph != "" {
		args = append(args, "-filter_complex_threads", fmt.Sprint(p.resources.Threads), "-filter_complex", p.plan.filterGraph)
	}
	args = append(args, "-map", fmt.Sprintf("%d:v:0", p.plan.inputCount()))
	for _, m := range p.plan.outputMaps {
		args = append(args, "-map", m)
	}
	args = append(args, "-c:v", "copy", "-fps_mode:v", "passthrough")
	args = append(args, p.profile.audioArguments()...)
	return p.muxArguments(args)
}
