package cut

import (
	"bufio"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/probe"
)

func TestPacketTransformPreservesPacketAssociation(t *testing.T) {
	base := domain.Rational{Numerator: 1, Denominator: 1000}
	output := domain.Rational{Numerator: 1, Denominator: 1000000}
	transform := packetTransform{sourceBase: base, intermediateBase: base, outputBase: output, sourceShift: 10000, offset: 50}
	reference := packetRecord{pts: 10200, dts: 10150, duration: 30}
	pts, dts, duration := int64(250000), int64(200000), int64(30000)
	actual := probe.Packet{PTS: &pts, DTS: &dts, Duration: &duration, Hash: "SHA256:" + strings.Repeat("00", 32)}
	if err := transform.verify(reference, actual, true); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name   string
		change func()
	}{
		{"presentation", func() { pts++ }},
		{"decode", func() { dts++ }},
		{"payload", func() { actual.Hash = "SHA256:" + strings.Repeat("01", 32) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			pts, dts = 250000, 200000
			actual.Hash = "SHA256:" + strings.Repeat("00", 32)
			test.change()
			if err := transform.verify(reference, actual, true); err == nil {
				t.Fatal("packet mutation was accepted")
			}
		})
	}
}

func TestRescaleTicksRoundingAndOverflow(t *testing.T) {
	for _, test := range []struct{ ticks, numerator, denominator, want int64 }{
		{1, 1, 2, 1}, {-1, 1, 2, -1}, {1, 1, 3, 0}, {-1, 1, 3, 0}, {1024, 1000, 48000, 21}, {3003, 1000, 90000, 33},
	} {
		actual, err := domain.RescaleTicks(test.ticks, domain.Rational{Numerator: test.numerator, Denominator: test.denominator}, domain.Rational{Numerator: 1, Denominator: 1})
		if err != nil || actual != test.want {
			t.Fatalf("rescale %+v: got %d, %v", test, actual, err)
		}
	}
	if _, err := domain.RescaleTicks(math.MaxInt64, domain.Rational{Numerator: 2, Denominator: 1}, domain.Rational{Numerator: 1, Denominator: 1}); !errors.Is(err, domain.ErrTimeOverflow) {
		t.Fatalf("overflow: %v", err)
	}
	if _, err := domain.RescaleTicks(1, domain.Rational{}, domain.Rational{}); err == nil {
		t.Fatal("invalid matching time bases accepted")
	}
	if ticksWithin(math.MinInt64, math.MaxInt64, 1) {
		t.Fatal("tick comparison overflow")
	}
}

func TestPacketFingerprintIncludesTiming(t *testing.T) {
	pts, dts, duration := int64(0), int64(-2), int64(1)
	packet := probe.Packet{PTS: &pts, DTS: &dts, Duration: &duration, Hash: "SHA256:" + strings.Repeat("ab", 32)}
	original, err := packetFingerprint(packet)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []*int64{&pts, &dts, &duration} {
		*field++
		changed, err := packetFingerprint(packet)
		if err != nil || changed == original {
			t.Fatalf("timing change was not captured: %v", err)
		}
		*field--
	}
	for _, value := range []string{"", "SHA256:" + strings.Repeat("a", 65), "SHA256:" + strings.Repeat("z", 64)} {
		if _, err := decodePacketHash(value); err == nil {
			t.Fatal("invalid hash accepted")
		}
	}
}

func TestSourcePacketBoundsRejectOverflow(t *testing.T) {
	base := domain.Rational{Numerator: 1, Denominator: int64(time.Second)}
	pts, dts, duration := int64(math.MaxInt64-2), int64(0), int64(1)
	packet := probe.Packet{PTS: &pts, DTS: &dts, Duration: &duration}
	if _, _, err := sourcePacketBounds(packet, base, -5); !errors.Is(err, domain.ErrTimeOverflow) {
		t.Fatalf("origin subtraction overflow: %v", err)
	}
	pts = math.MaxInt64
	if _, _, err := sourcePacketBounds(packet, base, 0); err == nil {
		t.Fatal("packet-end overflow accepted")
	}
	transform := packetTransform{sourceBase: base, intermediateBase: base, outputBase: base, sourceShift: 1}
	if _, err := transform.project(math.MinInt64); !errors.Is(err, domain.ErrTimeOverflow) {
		t.Fatalf("source shift overflow: %v", err)
	}
}

func TestAudioDiscardCannotRemoveSelectedSamples(t *testing.T) {
	base := domain.Rational{Numerator: 1, Denominator: 48000}
	rate := int64(48000)
	plan := &TrimPlan{end: 2 * time.Second, streams: []trimStream{{metadata: probe.Stream{Audio: &probe.Audio{SampleRate: &rate}}}}}
	transform := packetTransform{sourceBase: base, intermediateBase: base, outputBase: base}
	for _, test := range []struct {
		name               string
		pts, skip, discard int64
		wantError          bool
	}{
		{"trim preroll", -768, 768, 0, false},
		{"remove first selected sample", -768, 769, 0, true},
		{"trim tail padding", 95800, 0, 824, false},
		{"remove last selected sample", 95800, 0, 825, true},
		{"discard interior content", 24000, 1, 0, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			pts, dts, duration := test.pts, test.pts, int64(1024)
			packet := probe.Packet{PTS: &pts, DTS: &dts, Duration: &duration, SideData: []probe.PacketSideData{{Type: "Skip Samples", SkipSamples: test.skip, DiscardPadding: test.discard}}}
			err := verifyAudioPresentation(plan, 0, transform, packetRecord{pts: pts, dts: dts, duration: duration}, packet)
			if (err != nil) != test.wantError {
				t.Fatalf("discard validation: %v", err)
			}
		})
	}
}

func TestJoinPresentationBoundaries(t *testing.T) {
	base := domain.Rational{Numerator: 1, Denominator: 1000}
	stream := probe.Stream{Index: 1, Audio: &probe.Audio{}, TimeBase: &base}
	plans := []*TrimPlan{
		{request: Request{Settings: domain.ExportSettings{Container: domain.MP4}}, end: 2 * time.Second, streams: []trimStream{{metadata: stream}}},
		{request: Request{Settings: domain.ExportSettings{Container: domain.MP4}}, start: 4 * time.Second, end: 6 * time.Second, streams: []trimStream{{metadata: stream, shift: 4000}}},
	}
	parts := []joinedPart{{metadata: probe.Metadata{Streams: []probe.Stream{stream}}}, {metadata: probe.Metadata{Streams: []probe.Stream{stream}}, offset: 2030 * time.Millisecond}}
	file, err := os.Create(filepath.Join(t.TempDir(), "references.bin"))
	if err != nil {
		t.Fatal(err)
	}
	for _, pts := range []int64{1980, 4000} {
		dts, duration := pts, int64(40)
		data, err := packetFingerprint(probe.Packet{PTS: &pts, DTS: &dts, Duration: &duration, Hash: "SHA256:" + strings.Repeat("00", 32)})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write(data[:]); err != nil {
			t.Fatal(err)
		}
	}
	references := &packetReferences{files: []*os.File{file}, cursors: []packetCursor{{reader: bufio.NewReader(file), next: -1}}, spans: [][]packetSpan{{{count: 1, maxPTS: 1980}}, {{offset: 1, count: 1, maxPTS: 4000}}}}
	t.Cleanup(func() {
		if err := references.Close(); err != nil {
			t.Error(err)
		}
	})
	plan := JoinPlan{parts: plans}
	for _, test := range []struct {
		name      string
		duration  int64
		wantError bool
	}{
		{"source duration", 40, false}, {"trim outside selection", 20, false}, {"hold exactly to next segment", 50, false}, {"trim selected samples", 15, true}, {"excessive extension", 540, true}, {"incorrect join spacing", 51, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			pts, dts, duration := int64(1980), int64(1980), test.duration
			_, err := plan.verifyPacket(references, parts, 0, 0, 0, probe.Packet{PTS: &pts, DTS: &dts, Duration: &duration, Hash: "SHA256:" + strings.Repeat("00", 32)}, base)
			if (err != nil) != test.wantError {
				t.Fatalf("duration=%d error=%v", duration, err)
			}
		})
	}
}

func BenchmarkPacketTransform(b *testing.B) {
	base := domain.Rational{Numerator: 1, Denominator: 48000}
	transform := packetTransform{sourceBase: base, intermediateBase: base, outputBase: base}
	reference := packetRecord{duration: 1024}
	pts, dts, duration := int64(0), int64(0), int64(1024)
	packet := probe.Packet{PTS: &pts, DTS: &dts, Duration: &duration, Hash: "SHA256:" + strings.Repeat("00", 32)}
	b.ReportAllocs()
	for range b.N {
		if err := transform.verify(reference, packet, true); err != nil {
			b.Fatal(err)
		}
	}
}
