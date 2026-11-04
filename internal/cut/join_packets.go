package cut

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"video-editor/internal/ffmpeg"
	"video-editor/internal/probe"
)

type copiedPacketScanner struct {
	workspace       *ffmpeg.Workspace
	ffmpeg, ffprobe string
	videoOnly       bool
}

func (s copiedPacketScanner) scan(ctx context.Context, path string, metadata probe.Metadata, visit func(probe.Packet) error) error {
	args := []string{"-v", "error", "-copyts", "-protocol_whitelist", "file"}
	if !strings.Contains(metadata.Format, "matroska") {
		// Read MP4 sample timing without filling in codec-derived durations.
		args = append(args, "-fflags", "+noparse+nofillin")
	}
	args = append(args, "-i", path, "-map", "0:v:0", "-c", "copy", "-avoid_negative_ts", "disabled", "-f", "framehash", "-hash", "sha256")
	report, err := s.workspace.Run(ctx, ffmpeg.Request{Executable: s.ffmpeg, Arguments: args, OutputName: filepath.Base(path) + ".sha256"})
	if err != nil {
		return fmt.Errorf("copied video packet inspection failed: %w", err)
	}
	if err := scanFramehashPackets(ctx, report.OutputPath, metadata.Streams[:1], visit); err != nil {
		return err
	}
	if len(metadata.Streams) > 1 {
		// The audio inspection retains edit-list and skip/discard side data.
		return probe.ScanAudioPacketHashes(ctx, s.ffprobe, path, visit)
	}
	return nil
}

func scanFramehashPackets(ctx context.Context, path string, streams []probe.Stream, visit func(probe.Packet) error) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	return readFramehashPackets(ctx, file, streams, visit)
}

// Read stream-copy framehash output from the same FFmpeg that muxed the file.
// Older ffprobe versions can report clipped MP4 sample durations differently.
func readFramehashPackets(ctx context.Context, input io.Reader, streams []probe.Stream, visit func(probe.Packet) error) error {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), 4096)
	bases := make([]bool, len(streams))
	hashKnown, count := false, 0
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#hash:") {
			if strings.TrimSpace(strings.TrimPrefix(line, "#hash:")) != "SHA256" {
				return errors.New("framehash packet report must use SHA256")
			}
			hashKnown = true
			continue
		}
		if strings.HasPrefix(line, "#tb ") {
			var stream int
			var numerator, denominator int64
			if n, err := fmt.Sscanf(line, "#tb %d: %d/%d", &stream, &numerator, &denominator); n != 3 || err != nil || stream < 0 || stream >= len(streams) {
				return errors.New("invalid joined packet time base")
			}
			base := streams[stream].TimeBase
			if base == nil || numerator != base.Numerator || denominator != base.Denominator {
				return errors.New("framehash packet report changed a stream time base")
			}
			bases[stream] = true
			continue
		}
		if strings.HasPrefix(line, "#") {
			continue
		}
		count++
		if count > 2_000_000 {
			return errors.New("framehash packet report exceeds the 2,000,000-packet limit")
		}
		fields := strings.Split(line, ",")
		if len(fields) < 6 || !hashKnown {
			return errors.New("invalid framehash packet report")
		}
		var values [5]int64
		for n := range values {
			value, err := strconv.ParseInt(strings.TrimSpace(fields[n]), 10, 64)
			if err != nil {
				return errors.New("framehash packet report has invalid numeric fields")
			}
			values[n] = value
		}
		stream, dts, pts, duration, size := values[0], values[1], values[2], values[3], values[4]
		if stream < 0 || stream >= int64(len(streams)) || !bases[stream] || duration <= 0 || size < 0 {
			return errors.New("framehash packet report has invalid stream or timing")
		}
		digest := strings.TrimSpace(fields[5])
		if len(digest) != 64 {
			return errors.New("framehash packet report has invalid SHA256")
		}
		for _, c := range digest {
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
				return errors.New("framehash packet report has invalid SHA256")
			}
		}
		if err := visit(probe.Packet{Stream: int(stream), PTS: &pts, DTS: &dts, Duration: &duration, Hash: "SHA256:" + strings.ToLower(digest)}); err != nil {
			return err
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if !hashKnown || count == 0 {
		return errors.New("framehash packet report is empty or incomplete")
	}
	return nil
}
