package desktop

import (
	"fmt"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/domain"
	"video-editor/internal/source"
	"video-editor/internal/videogeometry"
)

func (v *Preview) videoTransform() domain.VideoTransform {
	u := &v.crop
	return domain.VideoTransform{Crop: domain.VideoCrop{Left: u.area.Left, Top: u.area.Top, Right: u.area.Right, Bottom: u.area.Bottom}, ApplyCrop: u.applied, QuarterTurns: u.turns, FlipH: u.flipH, FlipV: u.flipV}
}

func (v *Preview) visualChanged() {
	v.invalidateVisualSettings()
	requestRedraw()
}

func (v *Preview) invalidateVisualSettings() {
	v.resetCutAnalysis()
	v.resetTrim()
	v.encodeSettingsChanged()
}

func (v *Preview) imageEditsActive() bool {
	return v.videoTransform().Active() || !v.encoding.profile.Resolution.Source()
}

func (v *Preview) previewProjection(viewport, clip videogeometry.Rect) (videogeometry.Projection, bool) {
	source := v.previewSource()
	if v.layout.viewerOriginal {
		return videogeometry.Project(source, videogeometry.Transform{}, viewport, clip)
	}
	transform := v.videoTransform().Geometry()
	if v.crop.enabled {
		transform.Crop = videogeometry.Rect{}
		return videogeometry.Project(source, transform, viewport, clip)
	}
	if v.encoding.profile.Resolution.Source() {
		return videogeometry.Project(source, transform, viewport, clip)
	}
	frame, err := v.encoding.profile.FrameLayout(source, transform)
	if err != nil {
		return videogeometry.Projection{}, false
	}
	return frame.Project(source, transform, viewport, clip)
}

func (v *Preview) syncVideoSource(s source.State) {
	u := &v.crop
	if !u.sourceKnown {
		aspect := 1.0
		if v.state.Width > 0 && v.state.Height > 0 && v.state.Aspect > 0 {
			aspect = v.state.Aspect * float64(v.state.Height) / float64(v.state.Width)
		}
		u.source = videogeometry.Source{Width: v.state.Width, Height: v.state.Height, PixelAspect: aspect, RotationCW: v.state.Rotation}
		if !s.Loading && s.Error == "" && u.sourceError == "" {
			for _, stream := range s.Metadata.Streams {
				if stream.Video == nil || stream.Video.AttachedPicture {
					continue
				}
				geometry, err := stream.Video.Geometry()
				if err != nil {
					u.sourceError = err.Error()
				} else {
					u.source, u.sourceKnown = geometry, true
				}
				break
			}
		}
	}
}

func (v *Preview) previewSource() videogeometry.Source {
	if v.crop.source.Width == v.width && v.crop.source.Height == v.height {
		return v.crop.source
	}
	aspect := 1.0
	if v.width > 0 && v.height > 0 && v.state.Aspect > 0 {
		aspect = v.state.Aspect * float64(v.height) / float64(v.width)
	}
	return videogeometry.Source{Width: v.width, Height: v.height, PixelAspect: aspect, RotationCW: v.state.Rotation}
}

func (v *Preview) drawVideoTransforms() {
	v.syncCrop()
	u := &v.crop
	imgui.BeginDisabledV(!v.controlsAvailable() || !u.sourceKnown || v.exportBusy() || !windowFocused() || v.picker != nil || v.wantDialog)
	defer imgui.EndDisabled()
	v.drawOutputSettings()
	imgui.Separator()
	changed := false
	if imgui.Button("Rotate left") {
		u.turns, changed = (u.turns+3)%4, true
	}
	sameLineIfFits("Rotate right")
	if imgui.Button("Rotate right") {
		u.turns, changed = (u.turns+1)%4, true
	}
	imgui.TextUnformatted(fmt.Sprintf("User rotation: %d° clockwise", u.turns*90))
	if imgui.Checkbox("Flip horizontal", &u.flipH) {
		changed = true
	}
	if imgui.Checkbox("Flip vertical", &u.flipV) {
		changed = true
	}
	imgui.TextWrapped("Flips use original video axes, before rotation.")
	imgui.Separator()
	if imgui.Checkbox("Crop area in Preview", &u.enabled) {
		u.drag = cropGesture{}
	}
	if imgui.Checkbox("Apply crop", &u.applied) {
		changed = true
	}
	imgui.TextWrapped("Crop area shows the full image while editing the selection.")
	for _, field := range []struct {
		label string
		value *int
		edge  cropHandle
	}{
		{"Crop left", &u.area.Left, cropLeft},
		{"Crop top", &u.area.Top, cropTop},
		{"Crop right", &u.area.Right, cropRight},
		{"Crop bottom", &u.area.Bottom, cropBottom},
	} {
		value := *field.value
		if integerField(field.label, &value) {
			delta := videogeometry.Point{}
			if field.edge == cropLeft || field.edge == cropRight {
				delta.X = float64(value - *field.value)
			} else {
				delta.Y = float64(value - *field.value)
			}
			u.area = dragCrop(u.area, delta, field.edge, u.width, u.height)
			if u.applied {
				changed = true
			}
			u.drag = cropGesture{}
		}
	}
	if imgui.Button("Reset image") {
		u.area, u.applied, u.enabled = fullCrop(u.width, u.height), false, false
		u.turns, u.flipH, u.flipV, changed = 0, false, false, true
	}
	if changed {
		u.drag = cropGesture{}
		v.visualChanged()
	}
	if u.sourceError != "" {
		imgui.TextWrapped(u.sourceError)
	}
}
