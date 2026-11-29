//go:build native_smoke

package desktop

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"

	"video-editor/internal/testmedia/require"
)

func TestMissingMpvDLL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing-libmpv-2.dll")
	if _, err := newSmokePlayer(path); err == nil || !strings.Contains(err.Error(), "open pinned libmpv DLL") {
		t.Fatalf("missing DLL should identify the required input: %v", err)
	}
}

func TestTextInputWaitFollowsCaret(t *testing.T) {
	closeHost, err := openSmokeHost()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := closeHost(); err != nil {
			t.Error(err)
		}
	}()
	smokeWindow(2, 0, 0)
	smokeEvents(0)
	smokeFocus(true)
	var text string
	var id imgui.ID
	draw := func() bool {
		if smokeFrame() != 1 {
			t.Fatal("host frame failed")
		}
		imgui.NewFrame()
		imgui.Begin("Caret")
		imgui.SetKeyboardFocusHere()
		imgui.InputTextWithHint("Text", "", &text, 0, nil)
		id = imgui.ItemID()
		active := imgui.IsItemActive()
		imgui.End()
		if err := smokePresent(); err != nil {
			t.Fatal(err)
		}
		return active
	}
	draw()
	if !draw() {
		t.Fatal("the field did not receive keyboard focus")
	}
	state := imgui.InternalInputTextState(id)
	for _, phase := range []struct {
		elapsed float32
		wait    uint32
	}{{-.30, 1100}, {.70, 100}, {1, 200}} {
		state.SetCursorAnim(phase.elapsed)
		if timeout := smokeWaitTimeout(); timeout < phase.wait-1 || timeout > phase.wait+1 {
			t.Fatalf("phase %.2f timeout = %d, want %d", phase.elapsed, timeout, phase.wait)
		}
	}
	imgui.CurrentIO().SetConfigInputTextCursorBlink(false)
	if timeout := smokeWaitTimeout(); timeout != ^uint32(0) {
		t.Fatalf("disabled blinking timeout = %d, want INFINITE", timeout)
	}
	imgui.CurrentIO().SetConfigInputTextCursorBlink(true)

	smokeWindow(1, 0, 0)
	smokeEvents(0)
	if smokeFrame() != 0 {
		t.Fatal("minimized window drew a frame")
	}
	if timeout := smokeWaitTimeout(); timeout != ^uint32(0) {
		t.Fatalf("minimized text input timeout = %d, want INFINITE", timeout)
	}

	smokeWindow(2, 0, 0)
	smokeEvents(0)
	draw()
	if !draw() || smokeWaitTimeout() == ^uint32(0) {
		t.Fatal("caret did not resume after restoring the window")
	}
	imgui.CurrentIO().AddInputCharactersUTF8("a")
	draw()
	if text != "a" {
		t.Fatalf("first text input was not drawn: %q", text)
	}
}

func TestWakeHandleInteger(t *testing.T) {
	signal := smokeSignal()
	if signal == 0 {
		t.Fatal("CreateEventW failed")
	}
	defer smokeCloseSignal(signal)
	t.Logf("native HANDLE stored as uintptr: 0x%x", signal)
	done := make(chan uint32, 1)
	go func() { done <- smokeWait(signal, 2000) }()
	if !smokeSet(signal) {
		t.Fatal("SetEvent failed")
	}
	select {
	case result := <-done:
		if result != 0 {
			t.Fatalf("WaitForSingleObject: 0x%x", result)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("native wake blocked")
	}
	if smokeWait(signal, 0) != 258 {
		t.Fatal("auto-reset event did not reset")
	}
	if smokeWait(uintptr(1), 0) != ^uint32(0) {
		t.Fatal("invalid low HANDLE was not rejected")
	}
}

func TestNativeCompositionAndLifecycle(t *testing.T) {
	for cycle := 0; cycle < 3; cycle++ {
		closeHost, err := openSmokeHost()
		if err != nil {
			t.Fatal(err)
		}
		func() {
			defer func() {
				if err := closeHost(); err != nil {
					t.Error(err)
				}
			}()
			pixels := make([]byte, 64*64*4)
			colors := [][4]byte{{255, 0, 0, 255}, {0, 255, 0, 255}, {0, 0, 255, 255}, {255, 255, 0, 255}}
			for y := 0; y < 64; y++ {
				for x := 0; x < 64; x++ {
					index := 0
					if x >= 32 {
						index++
					}
					if y >= 32 {
						index += 2
					}
					copy(pixels[(y*64+x)*4:], colors[index][:])
				}
			}
			texture, err := smokeTexture(64, 64, pixels)
			if err != nil {
				t.Fatal(err)
			}
			defer texture.Destroy()
			if _, err := smokeTexture(-1, 64, nil); err == nil {
				t.Fatal("invalid texture accepted")
			}
			text := ""
			var origin imgui.Vec2
			draw := func() {
				if smokeFrame() != 1 {
					t.Fatal("host frame failed")
				}
				imgui.NewFrame()
				imgui.SetNextWindowPos(imgui.Vec2{X: 20, Y: 20})
				imgui.SetNextWindowSize(imgui.Vec2{X: 500, Y: 450})
				imgui.BeginV("Composition", nil, imgui.WindowFlagsNoDecoration)
				if text == "" {
					imgui.SetKeyboardFocusHere()
				}
				imgui.InputTextWithHint("Text", "", &text, 0, nil)
				origin = imgui.CursorScreenPos()
				imgui.Image(*texture, imgui.Vec2{X: 256, Y: 256})
				imgui.End()
				smokeDraw()
			}
			draw()
			if err := smokePresentDrawn(); err != nil {
				t.Fatal(err)
			}
			draw()
			if err := smokePresentDrawn(); err != nil {
				t.Fatal(err)
			}
			imgui.CurrentIO().AddInputCharactersUTF8("Native input")
			draw()
			if text != "Native input" {
				t.Fatalf("text input: %q", text)
			}
			expected := []uint32{0xff0000ff, 0xff00ff00, 0xffff0000, 0xff00ffff}
			for index, color := range expected {
				x, y := int(origin.X)+64+(index%2)*128, int(origin.Y)+64+(index/2)*128
				if got := smokePixel(x, y); got != color {
					t.Fatalf("composed quadrant %d: %08x, want %08x", index, got, color)
				}
			}
			if err := smokePresentDrawn(); err != nil {
				t.Fatal(err)
			}
			modal := 0
			resizeFrame = func() {
				modal++
				draw()
				if err := smokePresentDrawn(); err != nil {
					t.Error(err)
				}
			}
			defer func() { resizeFrame = nil }()
			smokeWindow(4, 0, 0)
			smokeWindow(0, 800+cycle*40, 600)
			until := time.Now().Add(150 * time.Millisecond)
			for time.Now().Before(until) {
				smokeEvents(30)
			}
			smokeWindow(5, 0, 0)
			if modal == 0 {
				t.Fatal("modal resize callback did not render")
			}
			smokeWindow(1, 0, 0)
			smokeEvents(0)
			if smokeFrame() != 0 {
				t.Fatal("minimized window still renders")
			}
			smokeWindow(2, 0, 0)
			smokeEvents(0)
			draw()
			if err := smokePresentDrawn(); err != nil {
				t.Fatal(err)
			}
			smokeReleaseTexture()
		}()
	}
}

func TestMpvD3D11Smoke(t *testing.T) {
	dll, video := require.MPV(t), require.SmokeVideo(t)
	closeHost, err := openSmokeHost()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := closeHost(); err != nil {
			t.Error(err)
		}
	}()
	p, err := newSmokePlayer(dll)
	if err != nil {
		t.Fatal(err)
	}
	defer p.close()
	if err := p.attach(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := p.request("stop", ""); err != nil {
			t.Error(err)
		}
		deadline := time.Now().Add(3 * time.Second)
		for (!p.snapshot().Idle || p.snapshot().Video) && time.Now().Before(deadline) {
			smokeEvents(20)
			if _, err := smokeRender(true); err != nil {
				t.Error(err)
				break
			}
			smokeSwap()
		}
		if !p.snapshot().Idle || p.snapshot().Video {
			t.Error("player did not unload before renderer teardown")
		}
		smokeDetach()
	}()
	var texture *imgui.TextureRef
	defer func() {
		if texture != nil {
			texture.Destroy()
		}
	}()
	renders := 0
	frame := func(discard bool) {
		events := smokeEvents(50)
		state := p.snapshot()
		if state.Width > 0 && state.Height > 0 && texture == nil {
			texture, err = smokeTexture(state.Width, state.Height, nil)
			if err != nil {
				t.Fatal(err)
			}
		}
		rendered, renderErr := smokeRender(discard || texture == nil)
		if renderErr != nil {
			t.Fatal(renderErr)
		}
		if rendered && !discard && texture != nil {
			renders++
		}
		if events == 0 && !rendered {
			return
		}
		if smokeFrame() == 1 {
			imgui.NewFrame()
			imgui.Begin("Video texture smoke")
			if texture != nil {
				imgui.Image(*texture, imgui.Vec2{X: 640, Y: 360})
			}
			imgui.End()
			if err := smokePresent(); err != nil {
				t.Fatal(err)
			}
			if rendered {
				smokeSwap()
			}
		}
	}
	phase := func(name string, duration time.Duration) {
		fmt.Printf("SMOKE_PHASE %s %s\n", time.Now().UTC().Format(time.RFC3339Nano), name)
		deadline := time.Now().Add(duration)
		for time.Now().Before(deadline) {
			frame(false)
		}
	}
	baseline := os.Getenv("VIDEO_EDITOR_SMOKE_BASELINE") == "1"
	if baseline {
		phase("idle", 3*time.Second)
	}
	wait := func(label string, predicate func(smokePlayerState) bool, allowError bool) {
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			frame(false)
			s := p.snapshot()
			if s.Error != "" && !allowError {
				t.Fatalf("%s: %s", label, s.Error)
			}
			if predicate(s) {
				return
			}
		}
		t.Fatalf("timeout %s: %+v", label, p.snapshot())
	}
	malformed := filepath.Join(t.TempDir(), "invalid media.mp4")
	if err := os.WriteFile(malformed, []byte("invalid local media"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := p.request("load", malformed); err != nil {
		t.Fatal(err)
	}
	wait("invalid media", func(s smokePlayerState) bool { return s.Error != "" }, true)
	if err := p.request("stop", ""); err != nil {
		t.Fatal(err)
	}
	wait("invalid media cleanup", func(s smokePlayerState) bool { return s.Idle && !s.Video && s.Error == "" }, true)
	for cycle := 0; cycle < 3; cycle++ {
		if err := p.request("load", video); err != nil {
			t.Fatal(err)
		}
		wait("load", func(s smokePlayerState) bool { return s.Video && s.Width > 0 && s.Paused }, false)
		if err := p.request("pause", "no"); err != nil {
			t.Fatal(err)
		}
		wait("play", func(s smokePlayerState) bool { return !s.Paused && s.Decoder != "" }, false)
		start := time.Now()
		fmt.Printf("SMOKE_PHASE %s playing-%d\n", start.UTC().Format(time.RFC3339Nano), cycle)
		previous := p.snapshot()
		for time.Since(start) < 3*time.Second {
			frame(false)
			s := p.snapshot()
			if s.Drops != previous.Drops || s.DecoderDrops != previous.DecoderDrops {
				t.Logf("cycle=%d elapsed=%s drop change video=%d->%d decoder=%d->%d (decrease denotes reset)", cycle, time.Since(start), previous.Drops, s.Drops, previous.DecoderDrops, s.DecoderDrops)
				previous = s
			}
		}
		t.Logf("cycle=%d state=%+v renders=%d", cycle, p.snapshot(), renders)
		if p.snapshot().Decoder != "d3d11va" {
			t.Errorf("direct decoding was not selected: %s", p.snapshot().Decoder)
		}
		if err := p.request("pause", "yes"); err != nil {
			t.Fatal(err)
		}
		wait("pause", func(s smokePlayerState) bool { return s.Paused }, false)
		if baseline && cycle == 0 {
			phase("paused", 3*time.Second)
		}
		if err := p.request("stop", ""); err != nil {
			t.Fatal(err)
		}
		wait("unload", func(s smokePlayerState) bool { return s.Idle && !s.Video }, false)
		smokeDetach()
		if texture != nil {
			texture.Destroy()
			texture = nil
		}
		smokeReleaseTexture()
		if baseline && cycle == 0 {
			phase("unloaded-device-alive", 3*time.Second)
		}
		if cycle < 2 {
			if err := p.attach(); err != nil {
				t.Fatal(err)
			}
		}
	}
	if renders < 2 {
		t.Fatal("no video frames composed")
	}
	t.Log(fmt.Sprintf("libmpv D3D11 smoke completed: %d frames", renders))
}
