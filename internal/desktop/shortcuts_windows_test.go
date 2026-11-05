//go:build native_smoke

package desktop

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"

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
	b.PreviousFrame.Primary, b.NextFrame.Primary = shortcuts.Chord{Key: "Left", Ctrl: true}, shortcuts.Chord{Key: "Right", Ctrl: true}
	if err := v.setShortcuts(b, false); err != nil {
		t.Fatal(err)
	}
	mouse := newTimelineTestMouse(h)
	u := &v.timeline
	mouse.position = imgui.Vec2{X: (u.rulerMin.X + u.rulerMax.X) / 2, Y: u.rulerMax.Y + imgui.FrameHeight()/2}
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
	for _, key := range []imgui.Key{imgui.KeyS, imgui.KeyBackspace, imgui.KeyDelete, imgui.KeySpace, imgui.KeyComma, imgui.KeyPeriod} {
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

func activateShortcutButton(h *transportHarness, label string) {
	h.t.Helper()
	window := imgui.InternalFindWindowByName("Keyboard shortcuts")
	if window == nil {
		h.t.Fatal("shortcut dialog is missing")
	}
	activateShortcutControl(h, window.InternalIDStr(label), label)
}

func activateShortcutBinding(h *transportHarness, action shortcuts.Action, slot int) {
	h.t.Helper()
	window := imgui.InternalFindWindowByName("Keyboard shortcuts")
	if window == nil {
		h.t.Fatal("shortcut dialog is missing")
	}
	table := window.InternalIDStr("##bindings")
	scope := int32(action)*2 + int32(slot)
	seed := imgui.InternalImHashDataV(uintptr(unsafe.Pointer(&scope)), uint64(unsafe.Sizeof(scope)), table)
	runtime.KeepAlive(&scope)
	target := imgui.InternalImHashStrV("###binding", 0, seed)
	activateShortcutControl(h, target, action.String())
}

func activateShortcutControl(h *transportHarness, target imgui.ID, label string) {
	h.t.Helper()
	imgui.SetNavCursorVisible(true)
	for n := 0; n < 40 && imgui.CurrentContext().NavId() != target; n++ {
		selectionKey(h, imgui.KeyTab)
	}
	if imgui.CurrentContext().NavId() != target {
		h.t.Fatalf("shortcut control %q not focused: target=%d nav=%d window=%s active=%t open=%t capture=%t", label, target, imgui.CurrentContext().NavId(), imgui.CurrentContext().NavWindow().Name(), imgui.InternalFindWindowByName("Keyboard shortcuts").Active(), h.v.shortcuts.open, h.v.shortcuts.capturing)
	}
	selectionKey(h, imgui.KeyEnter)
}

func TestShortcutDialogRequiresKeyRelease(t *testing.T) {
	h := selectionHarness(t)
	h.editor = true
	for range 3 {
		h.step()
	}
	v := h.v
	v.shortcuts.requested = true
	h.step()
	io := imgui.CurrentIO()
	io.AddKeyEvent(imgui.KeyPeriod, true)
	h.step()
	activateShortcutButton(h, "Cancel")
	completed := v.state.CompletedMove
	for until := time.Now().Add(400 * time.Millisecond); time.Now().Before(until); {
		h.step()
		if v.repeatingTransportKey() || v.state.CompletedMove != completed {
			t.Fatal("a key held across dialog close activated frame stepping")
		}
	}
	io.AddKeyEvent(imgui.KeyPeriod, false)
	h.step()
	h.step()
	selectionKey(h, imgui.KeyPeriod)
	h.wait(func() bool { return v.state.CompletedMove > completed && !v.player.Moving() })
}

func TestShortcutDialogCaptureAndRelaunch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	want := shortcuts.Defaults()
	want.Split.Primary = shortcuts.Chord{Key: "K", Ctrl: true, Shift: true}
	t.Run("capture conflict and apply", func(t *testing.T) {
		w := nativePreferences(t, path)
		h := newPreviewHarnessOptions(t, VideoOptions{preferences: w})
		h.editor = true
		v := h.v
		v.encoding.initialize()
		v.encoding.fps = 60
		v.rememberExportPreferences()
		for range 3 {
			h.step()
		}
		v.shortcuts.requested = true
		h.step()
		h.step()
		if size := imgui.InternalFindWindowByName("Keyboard shortcuts").Size(); size.X < imgui.FontSize()*30 {
			t.Fatalf("shortcut controls collapsed: %v", size)
		}
		activateShortcutBinding(h, shortcuts.Split, 0)
		u := &v.shortcuts
		if !u.capturing || u.action != shortcuts.Split || u.slot != 0 {
			t.Fatalf("first binding did not enter capture: %+v", u)
		}
		selectionKey(h, imgui.KeyEscape)
		if u.capturing || !u.open || u.draft != shortcuts.Defaults() {
			t.Fatal("Escape did not cancel only the capture")
		}
		activateShortcutBinding(h, shortcuts.Split, 0)
		if !u.capturing || u.action != shortcuts.Split || u.slot != 0 {
			t.Fatal("could not refocus the split binding after Escape")
		}
		h.step()
		selectionKey(h, imgui.KeySpace)
		if u.capturing || !strings.Contains(u.errorText, "conflicts") || u.bindings != shortcuts.Defaults() {
			t.Fatalf("conflicting draft was not isolated: %+v", u)
		}
		activateShortcutBinding(h, shortcuts.Split, 0)
		h.step()
		shortcutTap(h, imgui.KeyK, true, true, false)
		if u.capturing || u.errorText != "" || u.draft != want {
			t.Fatalf("custom chord capture failed: %+v", u)
		}
		activateShortcutButton(h, "Apply")
		if u.open || u.bindings != want || w.Snapshot().Config.Shortcuts != want || w.Snapshot().Config.Export.FPS != 60 {
			t.Fatal("Apply failed or overwrote export options")
		}
	})
	if t.Failed() {
		return
	}
	t.Run("reopen independent resets and cancel", func(t *testing.T) {
		w := nativePreferences(t, path)
		h := newPreviewHarnessOptions(t, VideoOptions{preferences: w})
		h.editor = true
		v := h.v
		h.step()
		if v.shortcuts.bindings != want || v.exportPreferences().FPS != 60 {
			t.Fatal("reopening lost bindings or export settings")
		}
		v.restoreDefaultPreferences()
		if v.shortcuts.bindings != want || w.Snapshot().Config.Shortcuts != want {
			t.Fatal("export reset erased shortcuts")
		}
		v.encoding.fps = 30
		v.rememberExportPreferences()
		v.shortcuts.requested = true
		h.step()
		activateShortcutButton(h, "Restore default shortcuts")
		activateShortcutButton(h, "Cancel")
		if v.shortcuts.bindings != want || w.Snapshot().Config.Shortcuts != want {
			t.Fatal("Cancel applied the draft")
		}
		v.shortcuts.requested = true
		h.step()
		activateShortcutButton(h, "Restore default shortcuts")
		activateShortcutButton(h, "Apply")
		if v.shortcuts.bindings != shortcuts.Defaults() || w.Snapshot().Config.Export.FPS != 30 {
			t.Fatal("shortcut reset changed export options")
		}
	})
}
