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
		return v.controlsAvailable() && v.state.Seekable && v.timeline.rulerMax.X > v.timeline.rulerMin.X && v.timelineDuration() > 0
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
	h.wait(func() bool { return !v.scrub.movedAt.IsZero() && v.scrub.timer != nil })

	// Holding still triggers the one-shot exact refine seek and clears the timer.
	h.wait(func() bool { return v.scrub.refined })
	if v.scrub.timer != nil {
		t.Fatal("one-shot scrub refine timer remained active after refinement")
	}
	refinedID := v.seekFinish
	if refinedID == 0 {
		t.Fatal("refinement did not dispatch an exact seek")
	}

	// 2. Resuming drag clears the refined state and the playhead follows the pointer at once.
	resumeTarget := v.timelineDuration() * 3 / 4
	h.input = func() { mouse(resumeTarget, nil) }
	h.wait(func() bool {
		return !v.scrub.refined && !v.scrub.movedAt.IsZero() && v.cursorPosition() != v.scrub.refinedAt
	})

	// Hold still again until the new target refines and completes before release.
	h.wait(func() bool { return v.scrub.refined && !v.player.Moving() && !v.state.Seeking })
	finalRefinedID := v.seekFinish
	if absTime(v.state.Position-v.scrub.refinedAt) > 60*time.Millisecond {
		t.Fatalf("refined position %s did not match target %s", v.state.Position, v.scrub.refinedAt)
	}

	// 3. Releasing at the already-refined position reuses it without dispatching a duplicate seek
	// and leaves no timer active while idle.
	h.input = func() { mouse(resumeTarget, &release) }
	h.wait(func() bool { return !v.timeline.dragging })
	h.input = nil
	if v.scrub.timer != nil {
		t.Fatal("scrub refine timer remained active after releasing the ruler")
	}
	if v.seekFinish > finalRefinedID {
		t.Fatalf("release dispatched duplicate seek %d after already-refined %d", v.seekFinish, finalRefinedID)
	}
}

// TestScrubLandsOnNearestKeyframe drags the ruler without resting: a small move keeps the frame on
// screen instead of jumping back to a keyframe, and a longer one shows the keyframe nearest the
// pointer rather than the one before it.
func TestScrubLandsOnNearestKeyframe(t *testing.T) {
	h := newPreviewHarness(t, lifecycleVideo(t))
	smokeWindow(0, 1280, 720)
	smokeWindow(2, 1280, 720)
	smokeFocus(true)
	h.editor = true
	v := h.v
	h.wait(func() bool {
		return v.controlsAvailable() && v.state.Seekable && v.timeline.rulerMax.X > v.timeline.rulerMin.X && v.Source().KeyframeInterval > 0 && v.timelineDuration() > 0
	})
	gop := v.scrubKeyframeInterval()
	if gop <= 0 || v.timelineDuration() <= gop {
		t.Fatalf("fixture needs a known GOP shorter than its duration: gop=%v duration=%v", gop, v.timelineDuration())
	}
	v.player.SetPaused(true)
	h.wait(func() bool { return v.state.Paused })
	start := gop / 20
	h.move(v.Seek(start), v.frames)

	click := true
	mouse := func(target time.Duration, btn *bool) {
		u := &v.timeline
		frac := float32(float64(target) / float64(v.timelineDuration()))
		imgui.CurrentIO().AddMousePosEvent(u.rulerMin.X+(u.rulerMax.X-u.rulerMin.X)*frac, (u.rulerMin.Y+u.rulerMax.Y)/2)
		if btn != nil {
			imgui.CurrentIO().AddMouseButtonEvent(0, *btn)
		}
	}
	h.input = func() { mouse(start, &click) }
	h.wait(func() bool { return v.timeline.dragging })

	// A move shorter than half a GOP: the playhead follows, the image does not jump.
	before := v.seekFinish
	near := start + gop*2/5
	h.input = func() { mouse(near, nil) }
	h.wait(func() bool { return absTime(v.cursorPosition()-near) < gop/20 && !v.scrub.movedAt.IsZero() })
	if v.seekFinish != before || absTime(v.state.Position-start) > 20*time.Millisecond {
		t.Fatalf("small drag moved the image: seek %d→%d, shown %v, started at %v", before, v.seekFinish, v.state.Position, start)
	}

	// A longer move lands within half a GOP of the pointer.
	far := gop * 4 / 5 // nearest keyframe is the one at gop, ahead; the one before is at 0
	h.input = func() { mouse(far, nil) }
	h.wait(func() bool {
		return v.seekFinish != before && !v.player.Moving() && !v.state.Seeking && !v.scrub.refined
	})
	target := v.seekTarget
	if v.scrub.refined || absTime(v.state.Position-target) > gop/2+20*time.Millisecond {
		t.Fatalf("keyframe seek for %v showed %v; want within %v", target, v.state.Position, gop/2)
	}
	release := false
	h.input = func() { mouse(far, &release) }
	h.wait(func() bool { return !v.timeline.dragging })
	h.input = nil
}
