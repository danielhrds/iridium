//go:build native_smoke

package desktop

import (
	"os"
	"sort"
	"testing"
	"time"
)

func TestOBSSeekLatency(t *testing.T) {
	video := os.Getenv("VIDEO_EDITOR_SMOKE_VIDEO")
	if video == "" {
		t.Skip("set VIDEO_EDITOR_SMOKE_VIDEO")
	}
	h := newTransportHarness(t, video)
	v := h.v
	h.wait(func() bool { return v.controlsAvailable() && v.state.Seekable && !v.state.Paused })
	v.player.SetPaused(true)
	h.wait(func() bool { return v.state.Paused })
	var samples, approximate, forward, backward []time.Duration
	positions := []int64{5150, 42350, 17450, 53200, 11250, 36750, 23550, 48450, 8250, 31550, 19750, 56150, 14350, 45550, 27250, 38750}
	for _, milliseconds := range positions {
		target := time.Duration(milliseconds) * time.Millisecond
		before := v.frames
		start := time.Now()
		h.move(v.Seek(target), before)
		elapsed := time.Since(start)
		if absTime(v.state.Position-target) > 50*time.Millisecond {
			t.Fatalf("seek missed target: got %s, want %s", v.state.Position, target)
		}
		samples = append(samples, elapsed)
		t.Logf("exact seek target=%s settled=%s", target, elapsed)
		before = v.frames
		start = time.Now()
		h.move(v.Step(1), before)
		forward = append(forward, time.Since(start))
		before = v.frames
		start = time.Now()
		h.move(v.Step(-1), before)
		backward = append(backward, time.Since(start))
	}
	for _, milliseconds := range positions {
		target := time.Duration(milliseconds) * time.Millisecond
		before := v.frames
		start := time.Now()
		h.move(v.player.SeekApproximate(target), before)
		approximate = append(approximate, time.Since(start))
	}
	for _, series := range []struct {
		name   string
		values []time.Duration
	}{{"exact seek", samples}, {"approximate seek", approximate}, {"forward frame", forward}, {"backward frame", backward}} {
		sort.Slice(series.values, func(i, j int) bool { return series.values[i] < series.values[j] })
		t.Logf("%s request to completed move and subsequent composition (not scanout): n=%d p50=%s p95=%s max=%s decoder=%s", series.name, len(series.values), series.values[len(series.values)/2-1], series.values[len(series.values)-1], series.values[len(series.values)-1], v.state.Decoder)
	}
}
