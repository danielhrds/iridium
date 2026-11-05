//go:build native_smoke

package desktop

import (
	"math"
	"path/filepath"
	"testing"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/preferences"
	"video-editor/internal/shortcuts"
)

func TestAppearanceNativeRelaunchAndDPI(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	want := preferences.Defaults()
	want.Appearance = preferences.Appearance{TextSize: 150, ShowQueue: true, Properties: preferences.PropertiesHidden}
	want.Export.FPS = 60
	want.Shortcuts.Split.Primary = shortcuts.Chord{Key: "K", Ctrl: true}
	if !t.Run("save settings", func(t *testing.T) {
		if !nativePreferences(t, path).Submit(want) {
			t.Fatal("could not save appearance")
		}
	}) {
		return
	}
	w := nativePreferences(t, path)
	h := newPreviewHarnessOptions(t, VideoOptions{preferences: w})
	h.editor = true
	v := h.v
	var fontSize float32
	var exportButton imgui.Vec2
	h.after = func() {
		fontSize = imgui.FontSize()
		toolbar := imgui.InternalFindWindowByName("##editor toolbar")
		if toolbar != nil && toolbar.CData != nil {
			padding := imgui.CurrentStyle().WindowPadding()
			exportButton = imgui.Vec2{
				X: toolbar.Pos().X + toolbar.Size().X - padding.X - imgui.CalcTextSize("Export").X/2,
				Y: toolbar.Pos().Y + toolbar.Size().Y/2,
			}
		}
	}
	visible := func(name string) bool {
		window := imgui.InternalFindWindowByName(name)
		return window != nil && window.CData != nil && window.Active()
	}
	smokeDPI(96)
	smokeWindow(0, 1200, 800)
	h.wait(func() bool { return h.draws >= 3 && !v.layout.compact })
	if v.appearance != want.Appearance || visible("Preview") || visible("Timeline") || visible("Properties") || !visible("Export queue") {
		t.Fatal("startup did not apply saved panel visibility")
	}
	if imgui.CurrentStyle().FontScaleMain() != 1.5 || fontSize <= 0 {
		t.Fatalf("startup did not apply saved text scale: font=%f", fontSize)
	}
	fontBase := imgui.CurrentStyle().FontSizeBase()
	for _, dpi := range []int{144, 192, 96} {
		smokeDPI(dpi)
		h.step()
		style := imgui.CurrentStyle()
		scale := float32(dpi) / 96
		if style.FontScaleDpi() != scale || style.FontScaleMain() != 1.5 || math.Abs(float64(fontSize-fontBase*1.5*scale)) > .5 {
			t.Fatalf("DPI %d did not compose with the 150%% text size: font=%f, base=%f", dpi, fontSize, fontBase)
		}
	}
	smokeWindow(0, 640, 440)
	h.wait(func() bool { return v.layout.compact })
	queue := imgui.InternalFindWindowByName("Export queue")
	viewport := imgui.MainViewport()
	origin, work := viewport.WorkPos(), viewport.WorkSize()
	position, size := queue.Pos(), queue.Size()
	if position.X < origin.X || position.Y < origin.Y || position.X+size.X > origin.X+work.X || position.Y+size.Y > origin.Y+work.Y {
		t.Fatalf("queue exceeded the compact workspace: queue=%v %v, workspace=%v %v", position, size, origin, work)
	}
	if visible("Properties") || !w.Snapshot().Config.Equal(want) || w.Snapshot().Revision != 0 {
		t.Fatal("resize or DPI change altered the saved appearance")
	}
	// Use the actual toolbar with the queue hidden for this session.
	v.queue.visible = false
	mouse := newTimelineTestMouse(h)
	mouse.position = exportButton
	h.step()
	mouse.down = true
	h.step()
	mouse.down = false
	h.step()
	if !visible("Properties") || !w.Snapshot().Config.Equal(want) {
		t.Fatal("Export could not open hidden Properties without changing startup visibility")
	}
	v.restoreDefaultAppearance()
	h.step()
	want.Appearance = preferences.DefaultAppearance()
	if !w.Snapshot().Config.Equal(want) || !visible("Preview") || !visible("Timeline") || visible("Properties") || visible("Export queue") {
		t.Fatal("appearance reset did not restore defaults independently")
	}
	if imgui.CurrentStyle().FontScaleMain() != 1 || math.Abs(float64(fontSize-fontBase)) > .5 {
		t.Fatalf("appearance reset did not restore text size: %f", fontSize)
	}
	smokeWindow(0, 1200, 800)
	h.wait(func() bool { return !v.layout.compact && visible("Properties") })
}
