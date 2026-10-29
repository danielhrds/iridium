package reencode

import (
	"context"
	"errors"
	"math"

	"video-editor/internal/probe"
)

const maxEncodingAttempts = 2

func videoPayloadBytes(ctx context.Context, executable, path string) (int64, error) {
	var bytes int64
	err := probe.ScanPackets(ctx, executable, path, func(packet probe.Packet) error {
		if packet.Stream != 0 {
			return nil
		}
		if packet.Size == nil || *packet.Size < 0 || bytes > math.MaxInt64-*packet.Size {
			return errors.New("encoded video has invalid packet sizes")
		}
		bytes += *packet.Size
		return nil
	})
	return bytes, err
}
