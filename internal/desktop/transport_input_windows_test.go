//go:build native_smoke

package desktop

import (
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
)

func TestTransportKeyboardFocus(t *testing.T) {
	video, err := filepath.Abs(filepath.Join("..", "..", ".cache", "media-fixtures", "fnd07-final", "first", "long-gop-60.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(video); err != nil {
		t.Skip("media fixtures unavailable")
	}
	h := newTransportHarness(t, video)
	v := h.v
	h.wait(func() bool { return v.controlsAvailable() && !v.state.Paused })
	io := imgui.CurrentIO()
	key := func(key imgui.Key) {
		io.AddKeyEvent(key, true)
		h.step()
		io.AddKeyEvent(key, false)
		h.step()
	}
	key(imgui.KeySpace)
	h.wait(func() bool { return v.state.Paused && v.player.Paused() })
	before := v.state.Position
	key(imgui.KeyPeriod)
	h.wait(func() bool { return v.state.Position > before && !v.player.Moving() && v.state.Paused })
	if absTime(v.state.Position-before-time.Second/60) > 2*time.Millisecond {
		t.Fatalf("period did not advance one frame: %s -> %s", before, v.state.Position)
	}
	key(imgui.KeyComma)
	h.wait(func() bool { return absTime(v.state.Position-before) < 2*time.Millisecond && !v.player.Moving() })
	if !smokeFocus(false) {
		t.Fatal("could not transfer Win32 focus to the test window")
	}
	h.wait(func() bool { return !windowFocused() })
	key(imgui.KeySpace)
	for i := 0; i < 3; i++ {
		h.step()
	}
	if !v.player.Paused() {
		t.Fatal("Space activated while the app was unfocused")
	}
	completed := v.state.CompletedMove
	io.AddKeyEvent(imgui.KeyPeriod, true)
	for until := time.Now().Add(400 * time.Millisecond); time.Now().Before(until); {
		h.step()
	}
	io.AddKeyEvent(imgui.KeyPeriod, false)
	h.step()
	if v.state.CompletedMove != completed || v.player.Moving() {
		t.Fatal("held frame key repeated while the app was unfocused")
	}
	if !smokeFocus(true) {
		t.Fatal("could not restore Win32 focus")
	}
	h.wait(func() bool { return windowFocused() })
	key(imgui.KeySpace)
	h.wait(func() bool { return !v.state.Paused })
	var text string
	h.after = func() {
		imgui.Begin("Text input")
		imgui.SetKeyboardFocusHere()
		imgui.InputTextWithHint("Text", "", &text, 0, nil)
		imgui.End()
	}
	h.wait(func() bool { return io.WantTextInput() })
	key(imgui.KeySpace)
	for i := 0; i < 3; i++ {
		h.step()
	}
	if v.player.Paused() {
		t.Fatal("Space activated while editing text")
	}
	completed = v.state.CompletedMove
	io.AddKeyEvent(imgui.KeyPeriod, true)
	for until := time.Now().Add(400 * time.Millisecond); time.Now().Before(until); {
		h.step()
	}
	io.AddKeyEvent(imgui.KeyPeriod, false)
	h.step()
	if v.player.Paused() || v.state.CompletedMove != completed {
		t.Fatal("held frame key activated while editing text")
	}
	t.Log("Space and comma/period passed; app focus loss and active text input suppressed transport")
}

func TestTransportSliderScrub(t *testing.T) {
	video, err := filepath.Abs(filepath.Join("..", "..", ".cache", "media-fixtures", "fnd07-final", "first", "long-gop-60.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(video); err != nil {
		t.Skip("media fixtures unavailable")
	}
	for _, paused := range []bool{true, false} {
		name := "playing"
		if paused {
			name = "paused"
		}
		t.Run(name, func(t *testing.T) { testSliderScrub(t, video, paused) })
	}
	if obs := os.Getenv("VIDEO_EDITOR_SMOKE_VIDEO"); obs != "" {
		t.Run("OBS-playing", func(t *testing.T) { testSliderScrub(t, obs, false) })
	}
}

func testSliderScrub(t *testing.T, video string, paused bool) {
	h := newTransportHarness(t, video)
	v := h.v
	h.wait(func() bool { return v.controlsAvailable() && v.state.Seekable && !v.state.Paused })
	v.player.SetPaused(paused)
	h.wait(func() bool { return v.state.Paused == paused })
	origin, size := h.origin, h.size
	optimisticFrames := 0
	h.afterDraw = func() {
		if !v.scrubbing {
			return
		}
		target := time.Duration(float64(v.seekPosition) * float64(time.Second))
		radius := (h.rangeMax.Y - h.rangeMin.Y) / 2
		width := h.rangeMax.X - h.rangeMin.X - 2*radius
		x := int(math.Round(float64(h.rangeMin.X + radius + width*float32(float64(target)/float64(v.state.Duration)))))
		y := int((h.rangeMin.Y + h.rangeMax.Y) / 2)
		white := false
		for dx := -1; dx <= 1; dx++ {
			pixel := smokePixel(x+dx, y)
			white = white || (pixel&255 > 200 && pixel>>8&255 > 200 && pixel>>16&255 > 200)
		}
		if !white {
			t.Fatalf("drawn playhead did not follow the slider target %s before decoder completion", target)
		}
		if absTime(v.state.Position-target) > 20*time.Millisecond {
			optimisticFrames++
		}
	}
	h.after = func() {
		if h.origin != origin || h.size != size {
			t.Fatalf("seeking changed video rectangle: origin %v -> %v, size %v -> %v", origin, h.origin, size, h.size)
		}
	}
	io := imgui.CurrentIO()
	mouse := imgui.Vec2{X: h.sliderMin.X + (h.sliderMax.X-h.sliderMin.X)*0.2, Y: (h.sliderMin.Y + h.sliderMax.Y) / 2}
	down := true
	h.input = func() {
		io.AddMousePosEvent(mouse.X, mouse.Y)
		io.AddMouseButtonEvent(0, down)
	}
	t.Cleanup(func() { io.AddMouseButtonEvent(0, false) })
	before := v.frames
	// Targets between this fixture's keyframes must resolve precisely before release.
	h.wait(func() bool {
		target := time.Duration(float64(v.seekPosition) * float64(time.Second))
		return v.scrubbing && v.seekFinish != 0 && v.state.CompletedMove >= v.seekFinish && v.frames > before && !v.player.Moving() && v.state.Paused && absTime(v.state.Position-target) < 20*time.Millisecond
	})
	before = v.frames
	mouse.X = h.sliderMin.X + (h.sliderMax.X-h.sliderMin.X)*0.64
	h.wait(func() bool {
		target := time.Duration(float64(v.seekPosition) * float64(time.Second))
		return v.scrubbing && v.seekFinish != 0 && v.state.CompletedMove >= v.seekFinish && v.frames > before && !v.player.Moving() && v.state.Paused && absTime(v.state.Position-target) < 20*time.Millisecond
	})
	target := time.Duration(float64(v.seekPosition) * float64(time.Second))
	held := v.state.Position
	until := time.Now().Add(150 * time.Millisecond)
	for time.Now().Before(until) {
		h.step()
		if !v.state.Paused || v.state.Position != held {
			t.Fatalf("stationary held pointer advanced playback: %s -> %s, paused=%t", held, v.state.Position, v.state.Paused)
		}
	}
	completed := v.state.CompletedMove
	down = false
	h.wait(func() bool {
		return !v.scrubbing && !v.player.Moving() && !v.state.Seeking && v.seekFinish == 0 && v.state.Paused == paused && v.player.Paused() == paused
	})
	if v.state.CompletedMove != completed || absTime(v.state.Position-held) > 100*time.Millisecond {
		t.Fatalf("release sought again or jumped away: held=%s released=%s completed=%d->%d", held, v.state.Position, completed, v.state.CompletedMove)
	}
	// Start another gesture and release immediately after a newer target is queued.
	mouse.X = h.sliderMin.X + (h.sliderMax.X-h.sliderMin.X)*0.3
	down = true
	h.wait(func() bool { return v.scrubbing && v.seekFinish > completed })
	firstRequest := v.seekFinish
	mouse.X = h.sliderMin.X + (h.sliderMax.X-h.sliderMin.X)*0.75
	h.wait(func() bool { return v.seekFinish > firstRequest })
	lastRequest := v.seekFinish
	lastTarget := time.Duration(float64(v.seekPosition) * float64(time.Second))
	down = false
	h.wait(func() bool {
		if !v.scrubbing && v.state.CompletedMove < lastRequest && !v.player.Paused() {
			t.Fatal("playback resumed before the latest seek completed")
		}
		return !v.scrubbing && !v.player.Moving() && !v.state.Seeking && v.seekFinish == 0 && v.state.CompletedMove >= lastRequest && v.state.Paused == paused && v.player.Paused() == paused
	})
	if absTime(v.state.Position-lastTarget) > 100*time.Millisecond {
		t.Fatalf("release lost latest target: want=%s got=%s", lastTarget, v.state.Position)
	}
	h.input = nil
	if optimisticFrames == 0 {
		t.Fatal("test never observed the requested cursor ahead of player confirmation")
	}
	io.AddKeyEvent(imgui.KeySpace, true)
	h.step()
	io.AddKeyEvent(imgui.KeySpace, false)
	h.step()
	h.wait(func() bool { return v.state.Paused != paused && v.player.Paused() != paused })
	t.Logf("exact preview target=%s held=%s; stationary pointer stayed paused; release restored paused=%t without another seek; video rectangle stayed %v %v", target, held, paused, origin, size)
}
