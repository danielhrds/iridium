//go:build native_smoke

package desktop

import (
	"encoding/json"
	"os"
	"testing"
	"time"
)

func TestFrameStepResourceProfile(t *testing.T) {
	output, video := os.Getenv("VIDEO_EDITOR_STEP_PROFILE"), os.Getenv("VIDEO_EDITOR_SMOKE_VIDEO")
	if output == "" || video == "" {
		t.Skip("set VIDEO_EDITOR_STEP_PROFILE and VIDEO_EDITOR_SMOKE_VIDEO for sampled frame-step diagnostics")
	}
	h := newTransportHarness(t, video)
	v := h.v
	h.wait(func() bool { return v.controlsAvailable() && v.state.Seekable && !v.state.Paused })
	if v.state.Duration < 45*time.Second {
		t.Fatal("frame-step profiling requires a video of at least 45 seconds")
	}
	v.player.SetPaused(true)
	h.wait(func() bool { return v.state.Paused })
	type phase struct {
		Direction                       int
		Start, End                      time.Time
		LatenciesMS                     []float64
		NativeUnpaused, LogicalUnpaused int
		Position                        time.Duration
		Decoder                         string
	}
	report := struct {
		PID    int
		Phases []phase
	}{PID: os.Getpid()}
	for _, direction := range []int{1, -1, 1, -1} {
		h.move(v.Seek(40*time.Second), v.frames)
		p := phase{Direction: direction, Start: time.Now().UTC()}
		deadline := time.Now().Add(6 * time.Second)
		var request, before uint64
		var issued, last time.Time
		observe := func() {
			if !v.state.Paused {
				p.NativeUnpaused++
			}
			if !v.player.Paused() {
				p.LogicalUnpaused++
			}
			if request != 0 && v.state.CompletedMove >= request && !v.player.Moving() && !v.state.Seeking && v.frames > before {
				p.LatenciesMS = append(p.LatenciesMS, float64(time.Since(issued))/float64(time.Millisecond))
				request = 0
			}
		}
		for time.Now().Before(deadline) {
			h.step()
			observe()
			if request == 0 && time.Since(last) >= 50*time.Millisecond {
				before, issued = v.frames, time.Now()
				request = v.Step(direction)
				last = issued
			}
		}
		h.wait(func() bool { observe(); return request == 0 && !v.state.Moving && v.state.Paused })
		p.End, p.Position, p.Decoder = time.Now().UTC(), v.state.Position, v.state.Decoder
		if len(p.LatenciesMS) < 3 {
			t.Fatalf("too few completed steps: %+v", p)
		}
		report.Phases = append(report.Phases, p)
	}
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, writeErr := file.Write(data)
	closeErr := file.Close()
	if writeErr != nil {
		t.Fatal(writeErr)
	}
	if closeErr != nil {
		t.Fatal(closeErr)
	}
}
