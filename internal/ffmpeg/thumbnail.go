package ffmpeg

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"time"
)

const (
	ThumbnailWidth  = 160
	ThumbnailHeight = 90
)

// ReadThumbnail decodes one frame into a fixed-size RGBA canvas.
func ReadThumbnail(ctx context.Context, executable, path string, stream int, inputFilter string, at time.Duration) ([]byte, error) {
	filter := fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease:force_divisible_by=2:reset_sar=1,pad=%d:%d:(ow-iw)/2:(oh-ih)/2",
		ThumbnailWidth, ThumbnailHeight, ThumbnailWidth, ThumbnailHeight)
	if inputFilter != "" {
		filter = inputFilter + "," + filter
	}
	command := exec.CommandContext(ctx, executable, "-hide_banner", "-nostdin", "-v", "error",
		"-protocol_whitelist", "file", "-threads", "1", "-ss", fmt.Sprintf("%.9f", at.Seconds()), "-i", path,
		"-map", "0:"+strconv.Itoa(stream), "-frames:v", "1", "-filter_threads", "1", "-vf", filter,
		"-threads", "1", "-pix_fmt", "rgba", "-f", "rawvideo", "pipe:1")
	configureCommand(command)
	command.Env = mediaEnvironment()
	command.WaitDelay = time.Second
	frame := thumbnailBuffer{pixels: make([]byte, ThumbnailWidth*ThumbnailHeight*4)}
	log := newLogTail()
	command.Stdout, command.Stderr = &frame, log
	if err := command.Run(); err != nil {
		return nil, fmt.Errorf("decode thumbnail: %w: %s", err, log.text())
	}
	if frame.written != len(frame.pixels) {
		return nil, io.ErrUnexpectedEOF
	}
	return frame.pixels, nil
}

type thumbnailBuffer struct {
	pixels  []byte
	written int
}

func (b *thumbnailBuffer) Write(data []byte) (int, error) {
	n := copy(b.pixels[b.written:], data)
	b.written += n
	if n != len(data) {
		return n, io.ErrShortWrite
	}
	return n, nil
}
