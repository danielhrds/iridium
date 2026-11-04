package cut

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
	"video-editor/internal/domain"
	"video-editor/internal/ffmpeg"
	"video-editor/internal/probe"
)

func (c *CopiedMedia) writeJoin(ctx context.Context, status func(string)) error {
	plan, workspace := c.plan.join, c.workspace
	container := plan.parts[0].request.Settings.Container
	scanner := copiedPacketScanner{workspace: workspace, ffmpeg: c.tools.FFmpeg, ffprobe: c.tools.FFprobe}
	var manifest strings.Builder
	manifest.WriteString("ffconcat version 1.0\n")
	parts := make([]joinedPart, 0, len(plan.parts))
	var offset time.Duration
	for n, part := range plan.parts {
		if status != nil {
			status(fmt.Sprintf("Copying source span %d of %d...", n+1, len(plan.parts)))
		}
		name := fmt.Sprintf("range-%03d.mp4", n)
		// MP4 temporaries retain AAC packet timing that intermediate Matroska
		// muxing can replace with codec-derived durations.
		// Keep source-relative packet times; concat shifts the complete span,
		// including audio preceding the first video frame, via its inpoint.
		args := part.arguments(domain.MP4)
		copied, err := workspace.Run(ctx, ffmpeg.Request{Executable: c.tools.FFmpeg, Arguments: args, OutputName: name})
		if err != nil {
			return err
		}
		metadata, err := probe.Read(ctx, c.tools.FFprobe, copied.OutputPath)
		if err != nil {
			return err
		}
		if n > 0 && !compatibleJoinStreams(parts[0].metadata.Streams, metadata.Streams, true) {
			return fmt.Errorf("source span #%d has incompatible streams, time bases or codec headers; export ranges separately", n+1)
		}
		verified, err := part.verifyMetadata(ctx, scanner, copied.OutputPath, metadata, c.references, n)
		if err != nil {
			return fmt.Errorf("range #%d: %w", n+1, err)
		}
		origin := time.Duration(math.MaxInt64)
		var end time.Duration
		for _, b := range verified.Streams {
			origin = min(origin, b.Start-part.start)
			end = max(end, b.End-part.start)
		}
		if origin < 0 && origin%time.Microsecond != 0 {
			adjustment := time.Microsecond + origin%time.Microsecond
			if origin < time.Duration(math.MinInt64)+adjustment {
				return domain.ErrTimeOverflow
			}
			origin -= adjustment
		} else {
			origin = origin / time.Microsecond * time.Microsecond
		}
		duration, err := ceilMicroseconds(end - origin)
		if err != nil || offset > time.Duration(math.MaxInt64)-duration {
			return domain.ErrTimeOverflow
		}
		parts = append(parts, joinedPart{metadata: metadata, result: verified, offset: offset, origin: origin})
		fmt.Fprintf(&manifest, "file %s\ninpoint %s\nduration %s\n", name, microsecondsText(origin), microsecondsText(duration))
		offset += duration
	}
	manifestPath := filepath.Join(workspace.Directory(), "ranges.ffconcat")
	if err := os.WriteFile(manifestPath, []byte(manifest.String()), 0600); err != nil {
		return err
	}
	if status != nil {
		status("Joining kept ranges without re-encoding...")
	}
	format := "mp4"
	if container == domain.MKV {
		format = "matroska"
	}
	args := []string{"-v", "warning", "-copyts", "-protocol_whitelist", "file", "-f", "concat", "-safe", "1", "-auto_convert", "0", "-i", manifestPath, "-map", "0", "-map_metadata", "0", "-map_chapters", "-1", "-c", "copy", "-avoid_negative_ts", "disabled", "-f", format}
	joined, err := workspace.Run(ctx, ffmpeg.Request{Executable: c.tools.FFmpeg, Arguments: args, OutputName: "joined." + string(container)})
	if err != nil {
		return err
	}
	if joined.LogTruncated || strings.Contains(strings.ToLower(joined.Log), "non-monoton") {
		return errors.New("the join required unsafe timestamp corrections and was rejected; export ranges separately")
	}

	c.parts, c.path = parts, joined.OutputPath
	return nil
}
