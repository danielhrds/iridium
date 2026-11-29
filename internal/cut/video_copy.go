package cut

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"video-editor/internal/diagnostics"
	"video-editor/internal/exportfile"
	"video-editor/internal/ffmpeg"
	"video-editor/internal/mediatools"
	"video-editor/internal/probe"
)

type CopyPlan struct {
	trim *TrimPlan
	join *JoinPlan
}

func PrepareVideo(ctx context.Context, tools mediatools.Paths, request Request) (*CopyPlan, error) {
	if len(request.AudioStreams) != 0 {
		return nil, errors.New("video copy planning requires video only")
	}
	p := &CopyPlan{}
	var err error
	if request.WholeSource || len(request.Ranges) == 1 {
		p.trim, err = PrepareTrim(ctx, tools, request)
	} else {
		p.join, err = PrepareJoin(ctx, tools, request)
	}
	if err != nil {
		return nil, err
	}
	if p.trim != nil && p.trim.Adjusted || p.join != nil && p.join.Adjusted {
		return nil, errors.New("video packet bounds or join spacing differ from the selection; adjust the ranges before hybrid export")
	}
	return p, nil
}

func (p *CopyPlan) Duration() time.Duration {
	if p == nil {
		return 0
	}
	if p.trim != nil {
		return p.trim.end - p.trim.start
	}
	if p.join != nil {
		return p.join.duration
	}
	return 0
}

func (p *CopyPlan) parts() []*TrimPlan {
	if p.trim != nil {
		return []*TrimPlan{p.trim}
	}
	return p.join.parts
}

type CopiedMedia struct {
	plan       *CopyPlan
	tools      mediatools.Paths
	workspace  *ffmpeg.Workspace
	references *packetReferences
	parts      []joinedPart
	path       string
}

func (p *CopyPlan) Write(ctx context.Context, tools mediatools.Paths, workspace *ffmpeg.Workspace, status func(string)) (copied *CopiedMedia, err error) {
	if p == nil || p.trim == nil && p.join == nil {
		return nil, errors.New("prepare video copy first")
	}
	if err := p.parts()[0].checkSource(); err != nil {
		return nil, err
	}
	encoder, err := mediatools.DiscoverFFmpeg(ctx, tools.FFmpeg)
	if err != nil {
		return nil, err
	}
	inspector, err := mediatools.DiscoverFFprobe(ctx, tools.FFprobe)
	if err != nil {
		return nil, err
	}
	c := &CopiedMedia{plan: p, tools: mediatools.Paths{FFmpeg: encoder.Path, FFprobe: inspector.Path}, workspace: workspace}
	c.references, err = buildPacketReferences(ctx, c.tools.FFprobe, workspace.Directory(), p.parts())
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, c.Close())
		}
	}()
	if p.trim != nil {
		if status != nil {
			status("Copying selected streams...")
		}
		container := p.trim.request.Settings.Container
		out, e := workspace.Run(ctx, ffmpeg.Request{Executable: c.tools.FFmpeg, Arguments: p.trim.arguments(container), OutputName: "trim." + string(container)})
		if e != nil {
			return nil, e
		}
		c.path = out.OutputPath
	} else if err = c.writeJoin(ctx, status); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *CopiedMedia) Path() string { return c.path }
func (c *CopiedMedia) Close() error { return c.references.Close() }
func (c *CopiedMedia) VideoStart() time.Duration {
	if c.plan.trim != nil {
		return c.plan.trim.streams[0].minPTS - c.plan.trim.start
	}
	return 0
}

func (c *CopiedMedia) verify(ctx context.Context, path string, metadata probe.Metadata, videoOnly bool) (TrimResult, error) {
	scanner := copiedPacketScanner{workspace: c.workspace, ffmpeg: c.tools.FFmpeg, ffprobe: c.tools.FFprobe, videoOnly: videoOnly}
	if c.plan.trim != nil {
		return c.plan.trim.verifyMetadata(ctx, scanner, path, metadata, c.references, 0)
	}
	return c.plan.join.verifyMetadata(ctx, scanner, path, metadata, c.parts, c.references)
}

func (c *CopiedMedia) VerifyVideo(ctx context.Context, path string) (TrimResult, error) {
	metadata, err := probe.Read(ctx, c.tools.FFprobe, path)
	if err != nil {
		return TrimResult{}, err
	}
	if len(c.plan.parts()[0].streams) != 1 || len(metadata.Streams) == 0 || metadata.Streams[0].Video == nil {
		return TrimResult{}, errors.New("expected one copied video stream first")
	}
	metadata.Streams = metadata.Streams[:1]
	result, err := c.verify(ctx, path, metadata, true)
	if err == nil && c.plan.trim != nil {
		for i := range result.Streams {
			result.Streams[i].Start -= c.plan.trim.start
			result.Streams[i].End -= c.plan.trim.start
		}
	}
	return result, err
}

func exportVideo(parent context.Context, tools mediatools.Paths, plan *CopyPlan, target exportfile.Target, status func(string)) (result TrimResult, err error) {
	parent = diagnostics.WithAttempt(diagnostics.WithExport(parent, "direct", "stream copy"), 1)
	defer diagnostics.BeginExportStage(parent, diagnostics.ExportTotal).End()
	first := plan.parts()[0]
	container := first.request.Settings.Container
	target, err = target.Check("."+string(container), first.request.Path)
	if err != nil {
		return result, err
	}
	ctx, cancel := context.WithTimeout(parent, 30*time.Minute)
	defer cancel()
	workspace, err := ffmpeg.NewWorkspaceContext(ctx, filepath.Dir(target.Path))
	if err != nil {
		return result, err
	}
	defer func() { err = errors.Join(err, workspace.Close()) }()
	copying := diagnostics.BeginExportStage(ctx, diagnostics.ExportEncode)
	copied, err := plan.Write(ctx, tools, workspace, status)
	copying.End()
	if err != nil {
		return result, err
	}
	defer func() { err = errors.Join(err, copied.Close()) }()
	if status != nil {
		stage := "Checking exported packets and playback..."
		if plan.join != nil {
			stage = "Checking joined packets and playback..."
		}
		status(stage)
	}
	verification := diagnostics.BeginExportStage(ctx, diagnostics.ExportVerify)
	metadata, err := probe.Read(ctx, copied.tools.FFprobe, copied.path)
	if err != nil {
		return result, err
	}
	result, err = copied.verify(ctx, copied.path, metadata, false)
	if err != nil {
		return TrimResult{}, err
	}
	_, err = workspace.Run(ctx, ffmpeg.Request{Executable: copied.tools.FFmpeg, Arguments: []string{"-v", "error", "-xerror", "-err_detect", "explode", "-threads", "2", "-protocol_whitelist", "file", "-i", copied.path, "-map", "0:v", "-map", "0:a?", "-f", "null"}, OutputName: "decode-check.null"})
	if err != nil {
		return TrimResult{}, fmt.Errorf("export decoding failed: %w", err)
	}
	if err = first.checkSource(); err != nil {
		return TrimResult{}, err
	}
	verification.End()
	publication := diagnostics.BeginExportStage(ctx, diagnostics.ExportPublish)
	path, err := target.Publish(ctx, copied.path, first.request.Path)
	publication.End()
	if path == "" {
		return TrimResult{}, err
	}
	result.Path = path
	return result, err
}
