//go:build native_smoke

package desktop

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
)

func TestPlaySelection(t *testing.T) {
	h := selectionHarness(t)
	v, u := h.v, &h.v.selection
	u.set(selectionIn, 1250*time.Millisecond)
	u.set(selectionOut, 2*time.Second)
	h.move(v.Seek(5*time.Second), v.frames)
	id := v.PlaySelection()
	if id == 0 {
		t.Fatal("selection playback was rejected")
	}
	h.wait(func() bool {
		return v.state.CompletedMove >= id && !v.state.Paused && v.state.Position >= 1200*time.Millisecond && v.state.Position < 1600*time.Millisecond
	})
	h.wait(func() bool { return v.state.Paused && v.state.EOF && v.state.RangeEnd == 2*time.Second })
	if v.state.Position < 1900*time.Millisecond || v.state.Position >= 2*time.Second {
		t.Fatalf("range playback stopped outside [In, Out): %+v", v.state)
	}
	stopped := v.state.Position
	until := time.Now().Add(150 * time.Millisecond)
	for time.Now().Before(until) {
		h.step()
		if !v.state.Paused || v.state.Position != stopped {
			t.Fatal("selection playback continued past Out")
		}
	}
	v.TogglePlayback()
	h.wait(func() bool {
		return !v.state.Paused && v.state.RangeEnd == 0 && v.state.Position > 2200*time.Millisecond
	})
	v.player.SetPaused(true)
	h.wait(func() bool { return v.state.Paused })
	u.set(selectionIn, time.Second)
	u.set(selectionOut, 1500*time.Millisecond)
	id = v.PlaySelection()
	h.wait(func() bool { return v.state.CompletedMove >= id && !v.state.Paused })
	v.TogglePlayback()
	h.wait(func() bool { return v.state.Paused && v.state.RangeEnd == 0 })
	id = v.PlaySelection()
	v.player.SetPaused(true)
	h.wait(func() bool { return !v.player.Moving() && v.state.Paused && v.player.Paused() && v.state.RangeEnd == 0 })
	until = time.Now().Add(150 * time.Millisecond)
	for time.Now().Before(until) {
		h.step()
		if !v.player.Paused() {
			t.Fatal("late range completion resumed after manual pause")
		}
	}
	t.Logf("selection started at In from an outside cursor; stopped at %s before Out=2s; ordinary Play continued past Out; manual pause cancelled range mode", stopped)
}

func TestSelectionPlaybackFrameBoundaries(t *testing.T) {
	for _, name := range []string{"1080p60.mp4", "variable-fps.mp4", "long-gop-60.mp4"} {
		t.Run(name, func(t *testing.T) {
			video, err := filepath.Abs(filepath.Join("..", "..", ".cache", "media-fixtures", "fnd07-final", "first", name))
			if err != nil {
				t.Fatal(err)
			}
			times := fixtureFrameTimes(t, video)
			h := newTransportHarness(t, video)
			v := h.v
			h.wait(func() bool {
				return v.controlsAvailable() && v.state.Seekable && v.state.HasDuration && !v.state.Paused
			})
			v.player.SetPaused(true)
			h.wait(func() bool { return v.state.Paused })
			start, end := v.state.Duration/4, v.state.Duration/2
			if err := v.selection.rangeValue.set(start, end); err != nil {
				t.Fatal(err)
			}
			id := v.PlaySelection()
			h.wait(func() bool { return v.state.CompletedMove >= id && v.state.Paused && v.state.EOF })
			expected := time.Duration(-1)
			for _, stamp := range times {
				if stamp < end {
					expected = stamp
				}
			}
			if absTime(v.state.Position-expected) > 2*time.Millisecond {
				t.Fatalf("last frame before Out=%s: got %s, ffprobe=%s", end, v.state.Position, expected)
			}
			t.Logf("selected [%s, %s); final frame=%s matches ffprobe", start, end, v.state.Position)
		})
	}
}

func TestStepAfterSelection(t *testing.T) {
	h := selectionHarness(t)
	v := h.v
	if err := v.selection.rangeValue.set(time.Second, 1300*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	id := v.PlaySelection()
	h.wait(func() bool { return v.state.CompletedMove >= id && v.state.Paused && v.state.EOF })
	before := v.frames
	h.move(v.Step(1), before)
	if absTime(v.state.Position-1300*time.Millisecond) > 2*time.Millisecond || v.state.RangeEnd != 0 {
		t.Fatalf("frame step remained restricted by selection: %+v", v.state)
	}
}

func TestPlaySelectionButtonAndRangeEdits(t *testing.T) {
	h := selectionHarness(t)
	v, u := h.v, &h.v.selection
	u.set(selectionIn, time.Second)
	u.set(selectionOut, 4*time.Second)
	selectionField(h, selectionOut)
	for n := 0; n < 3; n++ {
		selectionKey(h, imgui.KeyTab)
	}
	selectionKey(h, imgui.KeyEnter)
	h.wait(func() bool { return !v.state.Paused && v.state.RangeEnd == 4*time.Second })
	selectionText(h, selectionOut, "00:00:03.000")
	h.wait(func() bool { return v.state.Paused && v.state.RangeEnd == 0 && v.player.RangeEnd() == 0 })
	if u.rangeValue.end() != 3*time.Second {
		t.Fatal("editing Out did not update selection")
	}
	selectionField(h, selectionOut)
	for n := 0; n < 3; n++ {
		selectionKey(h, imgui.KeyTab)
	}
	selectionKey(h, imgui.KeyEnter)
	h.wait(func() bool { return !v.state.Paused && v.state.RangeEnd == 3*time.Second })
	selectionKey(h, imgui.KeyTab)
	selectionKey(h, imgui.KeyEnter)
	h.wait(func() bool {
		return v.state.Paused && v.state.RangeEnd == 0 && u.rangeValue.start() == 0 && u.rangeValue.end() == v.state.Duration
	})
	t.Log("Play selection button starts bounded playback; editing boundaries or Reset cancels it")
}
