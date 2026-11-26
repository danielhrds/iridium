package frame

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/exportfile"
	"video-editor/internal/ffmpeg"
	"video-editor/internal/mediatools"
	"video-editor/internal/probe"
	"video-editor/internal/videofilter"
)

type Request struct {
	Source    probe.Metadata
	Stream    int
	Position  time.Duration
	Transform domain.VideoTransform
	Output    videofilter.Output
}

type Result struct {
	Path      string
	Size      image.Point
	Timestamp domain.Timestamp
}

func Export(ctx context.Context, tools mediatools.Paths, request Request, destination string) (result Result, err error) {
	destination, err = exportfile.ResolveDestination(destination, ".png")
	if err != nil {
		return result, err
	}
	encoder, err := mediatools.DiscoverFFmpeg(ctx, tools.FFmpeg)
	if err != nil {
		return result, err
	}
	inspector, err := mediatools.DiscoverFFprobe(ctx, tools.FFprobe)
	if err != nil {
		return result, err
	}
	tools = mediatools.Paths{FFmpeg: encoder.Path, FFprobe: inspector.Path}
	var stream *probe.Stream
	for i := range request.Source.Streams {
		if request.Source.Streams[i].Index == request.Stream {
			stream = &request.Source.Streams[i]
			break
		}
	}
	if stream == nil || stream.Video == nil || stream.Video.AttachedPicture || stream.TimeBase == nil {
		return result, errors.New("select a playable source video stream")
	}
	identity, err := os.Stat(request.Source.Path)
	if err != nil {
		return result, err
	}
	if !identity.Mode().IsRegular() {
		return result, errors.New("frame input must be a regular local file")
	}
	plan, err := videofilter.Build(*stream.Video, request.Transform, request.Output)
	if err != nil {
		return result, err
	}
	timestamp, err := probe.FrameAt(ctx, tools.FFprobe, request.Source, *stream, request.Position)
	if err != nil {
		return result, err
	}
	workspace, err := ffmpeg.NewWorkspace(filepath.Dir(destination))
	if err != nil {
		return result, err
	}
	defer func() { err = errors.Join(err, workspace.Close()) }()
	origin := time.Duration(0)
	if request.Source.StartTime != nil {
		origin = *request.Source.StartTime
	}
	seconds := float64(timestamp.Ticks)*float64(timestamp.TimeBase.Numerator)/float64(timestamp.TimeBase.Denominator) - origin.Seconds()
	filter := fmt.Sprintf("settb=%d/%d,trim=start_pts=%d,", timestamp.TimeBase.Numerator, timestamp.TimeBase.Denominator, timestamp.Ticks) + plan.Filter
	if inputFilter := videofilter.RGBInputFilter(*stream.Video); inputFilter != "" {
		filter = inputFilter + "," + filter
	}
	args := []string{"-copyts", "-ss", fmt.Sprintf("%.9f", max(0, seconds)), "-noaccurate_seek", "-noautorotate", "-display_rotation", "0", "-threads", "2", "-protocol_whitelist", "file", "-i", request.Source.Path,
		"-map", fmt.Sprintf("0:%d", stream.Index), "-an", "-sn", "-dn", "-frames:v", "1", "-fps_mode", "passthrough", "-filter_threads", "1", "-vf", filter,
		"-c:v", "png", "-pix_fmt", "rgb48be", "-threads", "1", "-compression_level", "3", "-f", "image2", "-update", "1"}
	encoded, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: args, OutputName: "frame.png"})
	if err != nil {
		return result, err
	}
	file, err := os.Open(encoded.OutputPath)
	if err != nil {
		return result, err
	}
	config, readErr := png.DecodeConfig(file)
	closeErr := file.Close()
	if readErr != nil || closeErr != nil {
		return result, errors.Join(readErr, closeErr)
	}
	if config.Width != plan.Size.X || config.Height != plan.Size.Y {
		return result, errors.New("PNG dimensions differ from the requested frame")
	}
	current, err := os.Stat(request.Source.Path)
	if err != nil {
		return result, err
	}
	if !os.SameFile(identity, current) || identity.Size() != current.Size() || !identity.ModTime().Equal(current.ModTime()) {
		return result, errors.New("source changed during PNG extraction")
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if err := exportfile.Publish(encoded.OutputPath, destination); err != nil {
		return result, err
	}
	return Result{Path: destination, Size: plan.Size, Timestamp: timestamp}, nil
}
