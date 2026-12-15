package desktop

import (
	"strconv"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/preferences"
)

func (v *Preview) beginFrame() {
	if v.textScalePending {
		imgui.CurrentStyle().SetFontScaleMain(float32(v.appearance.TextSize) / 100)
		v.textScalePending = false
	}
	imgui.NewFrame()
}

func (v *Preview) preferredInspectorVisible() bool {
	return v.appearance.Properties == preferences.PropertiesShown ||
		v.appearance.Properties == preferences.PropertiesAuto && !v.layout.compact
}

func (v *Preview) rememberAppearance() {
	if v.preferences == nil {
		return
	}
	config := v.preferences.Snapshot().Config
	if config.Appearance != v.appearance {
		config.Appearance = v.appearance
		v.preferences.Submit(config)
	}
}

func (v *Preview) restoreDefaultAppearance() {
	defaults := preferences.DefaultAppearance()
	v.setTextSize(defaults.TextSize)
	v.appearance = defaults
	v.layout.showInspector, v.layout.rebuild = v.preferredInspectorVisible(), true
	v.queue.visible = v.appearance.ShowQueue
	if v.preferences != nil {
		v.preferences.ResetAppearance()
	}
}

func (v *Preview) setTextSize(percent int) {
	if v.appearance.TextSize != percent {
		v.appearance.TextSize = percent
		v.textScalePending = true
		requestRedraw()
	}
}

func (v *Preview) drawViewMenuItems() {
	if imgui.MenuItemBoolV("Viewer mode###view_viewer_mode", "", false, v.Source().Path != "") {
		v.enterViewerMode()
	}
	imgui.Separator()
	if imgui.MenuItemBoolV("Diagnostics###view_diagnostics", "Ctrl+Shift+D", v.diagnostic.open, true) {
		v.diagnostic.open = !v.diagnostic.open
	}
	if imgui.BeginMenu("Text size###view_text_size") {
		for _, percent := range preferences.TextSizes() {
			if imgui.MenuItemBoolV(strconv.Itoa(percent)+"%", "", v.appearance.TextSize == percent, true) {
				v.setTextSize(percent)
			}
		}
		imgui.EndMenu()
	}
	imgui.Separator()
	imgui.Checkbox("Viewer###view_viewer", &v.appearance.ShowPreview)
	imgui.Checkbox("Timeline###view_timeline", &v.appearance.ShowTimeline)
	if imgui.Checkbox("Inspector###view_inspector", &v.layout.showInspector) {
		v.appearance.Properties = preferences.PropertiesHidden
		if v.layout.showInspector {
			v.appearance.Properties = preferences.PropertiesShown
		}
	}
	if imgui.Checkbox("Export queue###view_queue", &v.queue.visible) {
		v.appearance.ShowQueue = v.queue.visible
	}
	imgui.Separator()
	if imgui.MenuItemBool("Restore default layout###view_reset") {
		v.restoreDefaultAppearance()
	}
}
