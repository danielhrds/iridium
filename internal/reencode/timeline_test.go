package reencode

import (
	"testing"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/probe"
)

func TestDeclaredVideoPresentationWindow(t *testing.T) {
	decoded := decodedBounds{seen: true, lastPTS: 990 * time.Millisecond, end: 1090 * time.Millisecond}
	stream := probe.Stream{TimeBase: new(domain.Rational{Numerator: 1, Denominator: 1_000_000}), StartPTS: new(int64(18000)), DurationTS: new(int64(1006000))}
	end, err := videoPresentationEnd(decoded, stream, 1023*time.Millisecond, 1001*time.Microsecond)
	if err != nil || end != 1024*time.Millisecond {
		t.Fatalf("declared window was replaced by the decoder's terminal-frame estimate: %s %v", end, err)
	}
	for _, duration := range []int64{0, 900000, 1200000} {
		stream.DurationTS = new(duration)
		if _, err := videoPresentationEnd(decoded, stream, 1023*time.Millisecond, 1001*time.Microsecond); err == nil {
			t.Fatalf("accepted changed presentation duration %d", duration)
		}
	}
	stream.StartPTS, stream.DurationTS = nil, new(int64(1006000))
	decoded.first = 18 * time.Millisecond
	if end, err := videoPresentationEnd(decoded, stream, 1023*time.Millisecond, 1001*time.Microsecond); err != nil || end != 1024*time.Millisecond {
		t.Fatalf("declared duration lost its decoded start when start_pts was absent: %s %v", end, err)
	}
	for _, duration := range []int64{0, 900000, 1200000} {
		stream.DurationTS = new(duration)
		if _, err := videoPresentationEnd(decoded, stream, 1023*time.Millisecond, 1001*time.Microsecond); err == nil {
			t.Fatalf("missing start_pts bypassed duration validation: %d", duration)
		}
	}
	stream.DurationTS = nil
	if end, err := videoPresentationEnd(decoded, stream, 1023*time.Millisecond, 1001*time.Microsecond); err != nil || end != decoded.end {
		t.Fatal("an unknown presentation window was invented")
	}
}
