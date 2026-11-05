package reencode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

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

func (p *ExportPlan) exportHardware(ctx context.Context, destination string, notify func(Update)) (result Result, err error) {
	workspace, err := ffmpeg.NewWorkspace(filepath.Dir(destination))
	if err != nil {
		return result, err
	}
	defer func() { err = errors.Join(err, workspace.Close()) }()
	arguments, referenceMaps := p.hardwareFilterArguments()
	arguments = append(arguments, p.outputOptions(p.profile, 0, "")...)
	name := "encoded." + string(p.plan.Container())
	arguments = append(arguments, name)
	for _, output := range referenceMaps {
		arguments = append(arguments, "-map", output)
	}
	arguments = append(arguments, timelineArguments(p.profile.PixelFormat)...)
	reference, err := p.run(ctx, workspace, "Encoding "+p.profile.VideoName()+" via "+p.profile.Backend(), ffmpeg.Request{Executable: p.tools.FFmpeg, Arguments: arguments, OutputName: "source-timeline.crc"}, notify)
	if err != nil {
		return result, fmt.Errorf("%s export failed; check GPU support or choose a CPU encoder: %w", p.profile.Backend(), err)
	}
	output := filepath.Join(workspace.Directory(), name)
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
	if err = ctx.Err(); err != nil {
		return Result{}, err
	}
	if err = exportfile.Publish(output, destination); err != nil {
		return Result{}, err
	}
	result.Path, result.Bytes, result.Attempts = destination, info.Size(), 1
	return result, nil
}
