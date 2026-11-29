//go:build native_smoke

package desktop

import (
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
)

func TestTimelineScrubRefinesAfterPauseAndPreemptsOnResume(t *testing.T) {
	h := newPreviewHarness(t, lifecycleVideo(t))
	smokeWindow(0, 1280, 720)
	smokeWindow(2, 1280, 720)
	smokeFocus(true)
	h.editor = true
	v := h.v
	h.wait(func() bool {
		return v.controlsAvailable() && v.state.Seekable && v.timeline.rulerMax.X > v.timeline.rulerMin.X
	})
	v.player.SetPaused(true)
	h.wait(func() bool { return v.state.Paused })
	h.move(v.Seek(500*time.Millisecond), v.frames)

	click, release := true, false
	mouse := func(target time.Duration, btn *bool) {
		u := &v.timeline
		io := imgui.CurrentIO()
		frac := float32(float64(target) / float64(v.timelineDuration()))
		io.AddMousePosEvent(u.rulerMin.X+(u.rulerMax.X-u.rulerMin.X)*frac, (u.rulerMin.Y+u.rulerMax.Y)/2)
		if btn != nil {
			io.AddMouseButtonEvent(0, *btn)
		}
	}

	// 1. Start dragging and move to a mid-clip target, then hold still for >100 ms.
	h.input = func() { mouse(500*time.Millisecond, &click) }
	h.wait(func() bool { return v.timeline.dragging })

	aimTarget := v.timelineDuration() / 2
	h.input = func() { mouse(aimTarget, nil) }
	h.wait(func() bool { return !v.timeline.scrubMovedAt.IsZero() && v.timeline.scrubTimer != nil })

	// Holding still triggers the one-shot exact refine seek and clears the timer.
	h.wait(func() bool { return v.timeline.scrubRefined })
	if v.timeline.scrubTimer != nil {
		t.Fatal("one-shot scrub refine timer remained active after refinement")
	}
	refinedID := v.seekFinish
	if refinedID == 0 {
		t.Fatal("refinement did not dispatch an exact seek")
	}

	// 2. Resuming drag clears the refined state and immediately accepts approximate seeks.
	resumeTarget := v.timelineDuration() * 3 / 4
	h.input = func() { mouse(resumeTarget, nil) }
	h.wait(func() bool { return !v.timeline.scrubRefined && v.seekFinish > refinedID })

	// Hold still again until the new target refines and completes before release.
	h.wait(func() bool { return v.timeline.scrubRefined && !v.player.Moving() && !v.state.Seeking })
	finalRefinedID := v.seekFinish
	if absTime(v.state.Position-v.timeline.scrubRefinedPos) > 60*time.Millisecond {
		t.Fatalf("refined position %s did not match target %s", v.state.Position, v.timeline.scrubRefinedPos)
	}

	// 3. Releasing at the already-refined position reuses it without dispatching a duplicate seek
	// and leaves no timer active while idle.
	h.input = func() { mouse(resumeTarget, &release) }
	h.wait(func() bool { return !v.timeline.dragging })
	h.input = nil
	if v.timeline.scrubTimer != nil {
		t.Fatal("scrub refine timer remained active after releasing the ruler")
	}
	if v.seekFinish > finalRefinedID {
		t.Fatalf("release dispatched duplicate seek %d after already-refined %d", v.seekFinish, finalRefinedID)
	}
}
