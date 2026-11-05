package desktop

import (
	"fmt"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/reencode"
	"video-editor/internal/videogeometry"
)

func (v *Preview) drawOutputSettings() {
	e := &v.encoding
	e.initialize()
	changed := false
	resName := "Source"
	if !e.profile.Resolution.Source() {
		resName = fmt.Sprintf("%d x %d", e.profile.Resolution.Width, e.profile.Resolution.Height)
	}
	if e.customResolution {
		resName = "Custom"
	}
	if selected, ok := choice("Resolution", resName, []string{"Source", "1280 x 720", "1920 x 1080", "2560 x 1440", "Custom"}); ok {
		e.customResolution = selected == "Custom"
		switch selected {
		case "Source":
			e.profile.Resolution = reencode.Resolution{}
		case "1280 x 720":
			e.profile.Resolution = reencode.Resolution{Width: 1280, Height: 720}
		case "1920 x 1080":
			e.profile.Resolution = reencode.Resolution{Width: 1920, Height: 1080}
		case "2560 x 1440":
			e.profile.Resolution = reencode.Resolution{Width: 2560, Height: 1440}
		case "Custom":
			e.profile.Resolution = reencode.Resolution{Width: int(e.customSize[0]), Height: int(e.customSize[1])}
		}
		changed = true
	}
	if e.customResolution {
		imgui.TextUnformatted("Width / height")
		imgui.SetNextItemWidth(-1)
		if imgui.InputInt2("##Width / height", &e.customSize) {
			e.profile.Resolution = reencode.Resolution{Width: int(e.customSize[0]), Height: int(e.customSize[1])}
			changed = true
		}
	}
	names := []string{"Fit", "Fill", "Stretch"}
	mode := "Fit"
	if int(e.profile.ScaleMode) < len(names) {
		mode = names[e.profile.ScaleMode]
	}
	imgui.BeginDisabledV(e.profile.Resolution.Source())
	if selected, ok := choice("Framing", mode, names); ok {
		for index, name := range names {
			if selected == name {
				e.profile.ScaleMode = videogeometry.ScaleMode(index)
				changed = true
			}
		}
	}
	imgui.EndDisabled()
	if e.profile.Resolution.Source() {
		imgui.TextWrapped("Source keeps the edited image dimensions and pixel aspect.")
	} else {
		switch e.profile.ScaleMode {
		case videogeometry.Fit:
			imgui.TextWrapped("Fit keeps the whole image and adds bars when needed.")
		case videogeometry.Fill:
			imgui.TextWrapped("Fill fills the output frame and crops the excess.")
		case videogeometry.Stretch:
			imgui.TextWrapped("Stretch fills the output frame and can distort proportions.")
		}
		if err := e.profile.Resolution.Validate(); err != nil {
			imgui.TextWrapped(err.Error())
		}
	}
	if changed {
		v.crop.drag = cropGesture{}
		v.visualChanged()
		v.rememberExportPreferences()
	}
}
