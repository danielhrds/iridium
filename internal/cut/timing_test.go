package cut

import (
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/probe"
)

func TestPacketTimingRescalingAndReordering(t *testing.T) {
	base := domain.Rational{Numerator: 1, Denominator: 60}
	outputBase := domain.Rational{Numerator: 1, Denominator: 1000}
	var expected, observed packetTiming
	for n, pts := range []int64{0, 3, 1, 2, 6, 4, 5} {
		dts, duration := int64(n)-2, int64(1)
		if err := expected.observe(probe.Packet{PTS: &pts, DTS: &dts, Duration: &duration}, base); err != nil {
			t.Fatal(err)
		}
		pts = (pts*1000+30)/60 + 3000
		dts = int64(math.Round(float64(dts)*1000/60)) + 3000
		duration = 17
		if err := observed.observe(probe.Packet{PTS: &pts, DTS: &dts, Duration: &duration}, outputBase); err != nil {
			t.Fatal(err)
		}
	}
	if err := observed.check(expected, time.Millisecond, false, true); err != nil {
		t.Fatal(err)
	}
	if expected.presentation.min >= 0 || !expected.offset.known {
		t.Fatal("fixture did not exercise B-frame presentation reordering")
	}
	for _, test := range []struct {
		name   string
		change func(*packetTiming)
		audio  bool
	}{{"presentation interval", func(t *packetTiming) { t.presentation.max += 10 * time.Millisecond }, false},
		{"decode interval", func(t *packetTiming) { t.interval.min -= 10 * time.Millisecond }, false},
		{"presentation offset", func(t *packetTiming) { t.offset.max += 10 * time.Millisecond }, false},
		{"audio packet duration", func(t *packetTiming) { t.duration.max += 10 * time.Millisecond }, true}} {
		t.Run(test.name, func(t *testing.T) {
			changed := observed
			test.change(&changed)
			if err := changed.check(expected, time.Millisecond, test.audio, true); err == nil || !strings.Contains(err.Error(), test.name) {
				t.Fatalf("unexpected timing accepted: %v", err)
			}
		})
	}
	// Reconstructed Matroska DTS can have a discontinuity across B-frame joins.
	observed.interval.max += time.Second
	observed.offset.max += time.Second
	if err := observed.check(expected, time.Millisecond, false, false); err != nil {
		t.Fatal(err)
	}
	observed.presentation.max += time.Second
	if err := observed.check(expected, time.Millisecond, false, false); err == nil {
		t.Fatal("stored Matroska PTS changes were ignored")
	}
}

func TestPacketTimingVFRMissingDTSAndOverflow(t *testing.T) {
	base := domain.Rational{Numerator: 1, Denominator: 1000}
	var timing packetTiming
	for n, pts := range []int64{0, 30, 80, 100} {
		duration := []int64{30, 50, 20, 40}[n]
		dts := pts
		packet := probe.Packet{PTS: &pts, DTS: &dts, Duration: &duration}
		if n == 2 {
			packet.DTS = nil
		}
		if err := timing.observe(packet, base); err != nil {
			t.Fatal(err)
		}
	}
	if timing.presentation.min != 20*time.Millisecond || timing.presentation.max != 50*time.Millisecond || timing.interval.min != 30*time.Millisecond || timing.interval.max != 30*time.Millisecond {
		t.Fatalf("VFR or missing DTS handled incorrectly: %+v", timing)
	}
	for _, values := range [][2]int64{{math.MaxInt64, math.MinInt64}, {math.MinInt64, math.MaxInt64}} {
		var timing packetTiming
		duration := int64(1)
		err := timing.observe(probe.Packet{PTS: &values[0], DTS: &values[1], Duration: &duration}, domain.Rational{Numerator: 1, Denominator: 1_000_000_000})
		if !errors.Is(err, domain.ErrTimeOverflow) {
			t.Fatalf("timestamp subtraction overflow was accepted: %v", err)
		}
	}
	want := timingRange{min: math.MinInt64, max: math.MinInt64, known: true}
	got := timingRange{min: math.MaxInt64, max: math.MaxInt64, known: true}
	if !got.outside(want, time.Millisecond) || !want.outside(got, time.Millisecond) {
		t.Fatal("timing-range comparison overflowed")
	}
}

func TestPresentedAudioCoverage(t *testing.T) {
	requested := timingRange{min: 2 * time.Second, max: 4 * time.Second, known: true}
	for _, test := range []struct {
		name     string
		observed timingRange
		want     bool
	}{{"packet overhang", timingRange{min: 1990 * time.Millisecond, max: 4010 * time.Millisecond, known: true}, true},
		{"padding trimmed after selection", timingRange{min: 2 * time.Second, max: 4010 * time.Millisecond, known: true}, true},
		{"requested start missing", timingRange{min: 2002 * time.Millisecond, max: 4 * time.Second, known: true}, false},
		{"requested end missing", timingRange{min: 2 * time.Second, max: 3998 * time.Millisecond, known: true}, false},
		{"within timestamp tolerance", timingRange{min: 2*time.Second + time.Nanosecond, max: 4*time.Second - time.Nanosecond, known: true}, true}} {
		t.Run(test.name, func(t *testing.T) {
			if got := test.observed.covers(requested, time.Millisecond); got != test.want {
				t.Fatalf("coverage=%t, want %t", got, test.want)
			}
		})
	}
	full := timingRange{min: math.MinInt64, max: math.MaxInt64, known: true}
	if !full.covers(requested, time.Millisecond) {
		t.Fatal("full signed range did not cover the requested interval")
	}
}

func BenchmarkPacketTiming(b *testing.B) {
	for _, fixture := range []struct {
		name     string
		base     domain.Rational
		duration int64
	}{{"video", domain.Rational{Numerator: 1, Denominator: 15360}, 256}, {"audio", domain.Rational{Numerator: 1, Denominator: 48000}, 1024}} {
		b.Run(fixture.name, func(b *testing.B) {
			var timing packetTiming
			b.ReportAllocs()
			for n := range b.N {
				dts := int64(n) * fixture.duration
				pts := dts + 2*fixture.duration
				if err := timing.observe(probe.Packet{PTS: &pts, DTS: &dts, Duration: &fixture.duration}, fixture.base); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
