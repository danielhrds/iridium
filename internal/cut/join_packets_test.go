package cut

import (
	"context"
	"errors"
	"strings"
	"testing"

	"video-editor/internal/domain"
	"video-editor/internal/probe"
)

func TestJoinedPacketReport(t *testing.T) {
	base := domain.Rational{Numerator: 1, Denominator: 15360}
	streams := []probe.Stream{{TimeBase: &base}}
	digest := strings.Repeat("a1", 32)
	header := "#format: frame checksums\n#version: 2\n#hash: SHA256\n#tb 0: 1/15360\n"
	row := "0, -256, 0, 256, 100, " + digest + "\n"
	var packets []probe.Packet
	if err := readJoinedPacketHashes(context.Background(), strings.NewReader(header+row), streams, func(p probe.Packet) error { packets = append(packets, p); return nil }); err != nil {
		t.Fatal(err)
	}
	if len(packets) != 1 || *packets[0].DTS != -256 || *packets[0].PTS != 0 || *packets[0].Duration != 256 || packets[0].Hash != "SHA256:"+digest {
		t.Fatal(packets)
	}
	for name, text := range map[string]string{
		"empty": "", "missing hash": "#tb 0: 1/15360\n" + row,
		"wrong hash":        strings.Replace(header, "SHA256", "MD5", 1) + row,
		"wrong time base":   strings.Replace(header, "15360", "1000", 1) + row,
		"missing time base": "#hash: SHA256\n" + row,
		"unknown stream":    header + strings.Replace(row, "0, -256", "1, -256", 1),
		"bad timestamp":     header + strings.Replace(row, "-256", "N/A", 1),
		"zero duration":     header + strings.Replace(row, "0, 256, 100", "0, 0, 100", 1),
		"negative size":     header + strings.Replace(row, "100,", "-1,", 1),
		"short hash":        header + strings.Replace(row, digest, "a1", 1),
		"invalid hash":      header + strings.Replace(row, digest, strings.Repeat("z", 64), 1),
		"truncated row":     header + "0, 1\n",
		"excessive line":    header + strings.Repeat("x", 4097),
	} {
		t.Run(name, func(t *testing.T) {
			if err := readJoinedPacketHashes(context.Background(), strings.NewReader(text), streams, func(probe.Packet) error { return nil }); err == nil {
				t.Fatal("invalid packet report accepted")
			}
		})
	}
	want := errors.New("stop verification")
	if err := readJoinedPacketHashes(context.Background(), strings.NewReader(header+row), streams, func(probe.Packet) error { return want }); !errors.Is(err, want) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := readJoinedPacketHashes(ctx, strings.NewReader(header+row), streams, func(probe.Packet) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
