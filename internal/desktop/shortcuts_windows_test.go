//go:build native_smoke

package desktop

import (
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/shortcuts"
)

func TestShortcutKeyMapping(t *testing.T) {
	seen := map[imgui.Key]bool{}
	for _, name := range shortcuts.Keys() {
		key := shortcutKeys[name]
		if key == imgui.KeyNone || seen[key] {
			t.Fatalf("unsupported or ambiguous native key %q", name)
		}
		seen[key] = true
	}
}

func shortcutTap(h *transportHarness, key imgui.Key, ctrl, shift, alt bool) {
	h.t.Helper()
	io := imgui.CurrentIO()
	io.AddKeyEvent(imgui.ModCtrl, ctrl)
	io.AddKeyEvent(imgui.ModShift, shift)
	io.AddKeyEvent(imgui.ModAlt, alt)
	selectionKey(h, key)
	io.AddKeyEvent(imgui.ModCtrl, false)
	io.AddKeyEvent(imgui.ModShift, false)
	io.AddKeyEvent(imgui.ModAlt, false)
	processSelectionInput(h)
	h.step()
}

func TestCustomShortcutActionsAndFocus(t *testing.T) {
	h := selectionHarness(t)
	h.editor = true
	for range 3 {
		h.step()
	}
	v := h.v
	b := shortcuts.Defaults()
	b.Split.Primary = shortcuts.Chord{Key: "K", Ctrl: true, Shift: true}
	b.Delete = shortcuts.Binding{Primary: shortcuts.Chord{Key: "D", Ctrl: true}}
	b.Undo.Primary, b.Redo.Primary = shortcuts.Chord{Key: "U", Ctrl: true}, shortcuts.Chord{Key: "R", Ctrl: true}
	b.PlayPause.Primary = shortcuts.Chord{Key: "P", Ctrl: true}
	b.PreviousFrame = shortcuts.Binding{Primary: shortcuts.Chord{Key: "Left", Ctrl: true}}
	b.NextFrame = shortcuts.Binding{Primary: shortcuts.Chord{Key: "Right", Ctrl: true}}
	// Ctrl+Left/Right default to previous/next video and K to pause here; free them, since this
	// test rebinds frame steps to Ctrl+arrows and taps K to check partial modifier matches.
	b.PreviousVideo, b.NextVideo, b.PauseHere = shortcuts.Binding{}, shortcuts.Binding{}, shortcuts.Binding{}
	if err := v.setShortcuts(b, false); err != nil {
		t.Fatal(err)
	}
	mouse := newTimelineTestMouse(h)
	u := &v.timeline
	mouse.position = imgui.Vec2{X: (u.rulerMin.X + u.rulerMax.X) / 2, Y: (u.rulerMin.Y + u.rulerMax.Y) / 2}
	h.step()
	mouse.down = true
	h.step()
	mouse.down = false
	h.wait(func() bool {
		return u.focused && !v.scrubbing && !v.player.Moving() && v.cursorPosition() > time.Second
	})
	shortcutTap(h, imgui.KeyK, false, false, false)
	shortcutTap(h, imgui.KeyK, true, false, false)
	if !v.segments.list.WholeSource() {
		t.Fatal("partial modifier match split the source")
	}
	shortcutTap(h, imgui.KeyK, true, true, false)
	if v.segments.list.Len() != 2 {
		t.Fatal("custom split did not edit the focused timeline")
	}
	h.wait(func() bool { return !v.player.Moving() && !v.state.Seeking })
	completed := v.state.CompletedMove
	for _, key := range []imgui.Key{imgui.KeyS, imgui.KeyBackspace, imgui.KeyDelete, imgui.KeySpace, imgui.KeyLeftArrow, imgui.KeyRightArrow, imgui.KeyComma, imgui.KeyPeriod} {
		selectionKey(h, key)
	}
	shortcutTap(h, imgui.KeyZ, true, false, false)
	shortcutTap(h, imgui.KeyY, true, false, false)
	if v.segments.list.Len() != 2 || !v.player.Paused() || v.state.CompletedMove != completed {
		t.Fatal("rebound actions still responded to their default keys")
	}
	shortcutTap(h, imgui.KeyU, true, false, false)
	if !v.segments.list.WholeSource() {
		t.Fatal("custom undo did not restore the source")
	}
	shortcutTap(h, imgui.KeyR, true, false, false)
	if v.segments.list.Len() != 2 {
		t.Fatal("custom redo did not restore the split")
	}
	u.mark = timelineMark{time.Second, 2 * time.Second}
	before := v.segments.list.Duration()
	shortcutTap(h, imgui.KeyD, true, false, false)
	if v.segments.list.Duration() != before-time.Second {
		t.Fatal("custom delete did not remove the marked interval")
	}
	shortcutTap(h, imgui.KeyU, true, false, false)
	h.wait(func() bool { return !v.player.Moving() && !v.state.Seeking })
	before = v.cursorPosition()
	shortcutTap(h, imgui.KeyRightArrow, true, false, false)
	h.wait(func() bool { return v.cursorPosition() > before && !v.player.Moving() && !v.state.Seeking })
	forward := v.cursorPosition()
	shortcutTap(h, imgui.KeyLeftArrow, true, false, false)
	h.wait(func() bool { return v.cursorPosition() < forward && !v.player.Moving() && !v.state.Seeking })
	shortcutTap(h, imgui.KeyP, true, false, false)
	h.wait(func() bool { return !v.player.Paused() })
	shortcutTap(h, imgui.KeyP, true, false, false)
	h.wait(func() bool { return v.player.Paused() && v.state.Paused })

	checkBlocked := func(context string) {
		t.Helper()
		revision := v.segments.list.Revision()
		completed := v.state.CompletedMove
		shortcutTap(h, imgui.KeyK, true, true, false)
		shortcutTap(h, imgui.KeyD, true, false, false)
		shortcutTap(h, imgui.KeyU, true, false, false)
		shortcutTap(h, imgui.KeyP, true, false, false)
		shortcutTap(h, imgui.KeyRightArrow, true, false, false)
		if v.segments.list.Revision() != revision || !v.player.Paused() || v.state.CompletedMove != completed {
			t.Fatalf("editor shortcuts activated during %s", context)
		}
	}
	if !smokeFocus(false) {
		t.Fatal("cannot transfer focus")
	}
	h.wait(func() bool { return !windowFocused() })
	checkBlocked("native focus loss")
	smokeFocus(true)
	h.wait(func() bool { return windowFocused() })
	v.wantDialog = true
	checkBlocked("pending file dialog")
	v.wantDialog = false
	var text string
	h.before = func() {
		imgui.Begin("Shortcut text input")
		imgui.SetKeyboardFocusHere()
		imgui.InputTextWithHint("Text", "", &text, 0, nil)
		imgui.End()
	}
	h.wait(func() bool { return imgui.CurrentIO().WantTextInput() })
	checkBlocked("text input")
	h.before = nil
	v.shortcuts.requested = true
	h.step()
	checkBlocked("shortcut dialog")
}
