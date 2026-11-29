package reencode

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"video-editor/internal/probe"
)

const maxEncodingAttempts = 2

var errAverageVideoBitrate = errors.New("encoded video bitrate is far from the requested average")

func videoPayloadBytes(ctx context.Context, executable, path string) (int64, error) {
	var bytes int64
	err := probe.ScanPackets(ctx, executable, path, func(packet probe.Packet) error { return countVideoPacketBytes(&bytes, packet) })
	return bytes, err
}

func countVideoPacketBytes(bytes *int64, packet probe.Packet) error {
	if packet.Stream != 0 {
		return nil
	}
	if packet.Size == nil || *packet.Size < 0 || *bytes > math.MaxInt64-*packet.Size {
		return errors.New("encoded video has invalid packet sizes")
	}
	*bytes += *packet.Size
	return nil
}

func verifyAverageVideoBitrate(bytes int64, duration time.Duration, targetKbps int) error {
	if duration <= 0 {
		return errors.New("encoded video has no valid duration for bitrate verification")
	}
	actual := float64(bytes) * 8 / duration.Seconds() / 1000
	target := float64(targetKbps)
	// VBR varies by content. Reject only order-of-magnitude deviations.
	const tolerance = 10
	if actual < target/tolerance || actual > target*tolerance {
		return fmt.Errorf("%w: got %.1f kbit/s for a target of %d kbit/s; adjust the bitrate or choose a different encoder", errAverageVideoBitrate, actual, targetKbps)
	}
	return nil
}
