//go:build native_smoke

package desktop

import (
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
