package reencode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"video-editor/internal/diagnostics"
	"video-editor/internal/domain"
	"video-editor/internal/exportfile"
	"video-editor/internal/ffmpeg"
)

func (p Profile) hardwareArguments() []string {
	args := []string{"-enc_time_base:v", "filter", "-c:v", p.VideoEncoder, "-pix_fmt", "nv12"}
	if p.Backend() == "NVIDIA NVENC" {
		preset := map[string]string{"speed": "p1", "balanced": "p4", "quality": "p7"}[p.Speed]
		args = append(args, "-preset:v", preset)
		if p.RateControl == ConstantQP {
			return append(args, "-rc:v", "constqp", "-qp:v", fmt.Sprint(p.Quantizer))
		}
		return append(args, "-rc:v", "vbr", "-b:v", fmt.Sprintf("%dk", p.VideoKbps))
	}
	args = append(args, "-quality:v", p.Speed)
	if p.RateControl == ConstantQP {
		args = append(args, "-rc:v", "cqp", "-qp_i:v", fmt.Sprint(p.Quantizer), "-qp_p:v", fmt.Sprint(p.Quantizer))
		if p.videoCodec() != "hevc" {
			args = append(args, "-qp_b:v", fmt.Sprint(p.Quantizer))
		}
		return args
	}
	return append(args, "-rc:v", "vbr_latency", "-b:v", fmt.Sprintf("%dk", p.VideoKbps))
}

func (p *ExportPlan) hardwareFilterArguments() ([]string, []string) {
	plan := p.plan
	plan.outputMaps = make([]string, len(p.plan.outputMaps))
	reference := make([]string, len(plan.outputMaps))
	var graph strings.Builder
	graph.WriteString(plan.filterGraph)
	for i, output := range p.plan.outputMaps {
		split := "split"
		if p.streams[i].Kind == "audio" {
			split = "asplit"
		}
		plan.outputMaps[i], reference[i] = fmt.Sprintf("[encode%d]", i), fmt.Sprintf("[reference%d]", i)
		fmt.Fprintf(&graph, ";%s%s=2%s%s", output, split, plan.outputMaps[i], reference[i])
	}
	plan.filterGraph = graph.String()
	return plan.filterArguments(p.resources.Threads), reference
}

func (p *ExportPlan) exportHardware(ctx context.Context, target exportfile.Target, sources []string, notify func(Update)) (result Result, err error) {
	ctx = diagnostics.WithAttempt(ctx, 1)
	workspace, err := ffmpeg.NewWorkspaceContext(ctx, filepath.Dir(target.Path))
	if err != nil {
		return result, err
	}
	defer func() { err = errors.Join(err, workspace.Close()) }()
	arguments, referenceMaps := p.hardwareFilterArguments()
	name := "encoded." + string(p.plan.Container())
	repairTiming := p.profile.Backend() == "AMD AMF" && p.plan.cadence == nil && p.plan.Container() == domain.MP4
	var durationFilter string
	if repairTiming {
		name = "amf-source.mp4"
		// AMF omits packet durations. A positive placeholder keeps the last
		// sample in the MP4 edit before we know its exact duration.
		durationFilter = "setts=duration=max(DURATION\\,1)"
		arguments = append(arguments, "-video_track_timescale", fmt.Sprint(ffmpegTimeScale))
	}
	arguments = append(arguments, p.outputOptions(p.profile, 0, "", durationFilter)...)
	arguments = append(arguments, name)
	for _, output := range referenceMaps {
		arguments = append(arguments, "-map", output)
	}
	arguments = append(arguments, timelineArguments(p.profile.PixelFormat)...)
	encoding := diagnostics.BeginExportStage(ctx, diagnostics.ExportEncode)
	reference, err := p.run(ctx, workspace, "Encoding "+p.profile.VideoEncoderLabel(), ffmpeg.Request{Executable: p.tools.FFmpeg, Arguments: arguments, OutputName: "source-timeline.crc"}, notify)
	encoding.End()
	if err != nil {
		return result, fmt.Errorf("%s export failed; check GPU support or choose a CPU encoder: %w", p.profile.Backend(), err)
	}
	output := filepath.Join(workspace.Directory(), name)
	if repairTiming {
		finalized, err := p.finalizeAMFSourceMP4(ctx, workspace, output, reference.OutputPath, notify)
		if err != nil {
			return Result{}, fmt.Errorf("finalize AMD AMF source timing: %w", err)
		}
		output = finalized.OutputPath
	}
	result, err = p.verifyOutput(ctx, workspace, output, reference.OutputPath, notify)
	if err != nil {
		return Result{}, err
	}
	if err = p.checkSource(); err != nil {
		return Result{}, err
	}
	info, err := os.Stat(output)
	if err != nil {
		return Result{}, err
	}
	path, err := publishExport(ctx, target, output, sources)
	if path == "" {
		return Result{}, err
	}
	result.Path, result.Bytes, result.Attempts = path, info.Size(), 1
	return result, err
}

func (p *ExportPlan) finalizeAMFSourceMP4(ctx context.Context, workspace *ffmpeg.Workspace, input, reference string, notify func(Update)) (ffmpeg.Result, error) {
	last, end, err := referenceVideoTiming(ctx, reference, len(p.streams))
	if err != nil {
		return ffmpeg.Result{}, err
	}
	base := ffmpegTimeBase()
	pts, err := domain.RescaleTicks(last.Ticks, last.TimeBase, base)
	if err != nil {
		return ffmpeg.Result{}, err
	}
	endPTS, err := domain.RescaleTicks(end.Ticks, end.TimeBase, base)
	if err != nil {
		return ffmpeg.Result{}, err
	}
	if endPTS <= pts {
		return ffmpeg.Result{}, errors.New("selected source has no terminal frame duration")
	}
	// Restore the duration using the same filtered frames used by the verifier.
	// Matching by PTS keeps the duration attached to the presentation frame.
	duration := fmt.Sprintf("setts=duration=if(eq(PTS\\,%d)\\,%d\\,DURATION)", pts, endPTS-pts)
	arguments := []string{"-copyts", "-protocol_whitelist", "file", "-i", input, "-map", "0", "-c", "copy",
		"-bsf:v", duration, "-avoid_negative_ts", "disabled", "-movie_timescale", fmt.Sprint(ffmpegTimeScale),
		"-video_track_timescale", fmt.Sprint(ffmpegTimeScale), "-f", "mp4"}
	return p.run(ctx, workspace, "Finalizing video timing", ffmpeg.Request{Executable: p.tools.FFmpeg, Arguments: arguments, OutputName: "encoded.mp4"}, notify)
}
