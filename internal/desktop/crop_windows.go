package desktop

import (
	"fmt"
	"math"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/videogeometry"
)

type cropGesture struct {
	edge       cropHandle
	start      cropRect
	origin     videogeometry.Point
	projection videogeometry.Projection
}

type cropControls struct {
	enabled       bool
	area          cropRect
	width, height int
	drag          cropGesture
	applied       bool
	turns         int
	flipH, flipV  bool
	source        videogeometry.Source
	sourceKnown   bool
	sourceError   string
}

func (v *Preview) syncCrop() {
	if !v.ready || !v.state.Loaded || v.retiring || v.pendingPath != "" {
		return
	}
	if v.width > 0 && v.height > 0 && (v.crop.width != v.width || v.crop.height != v.height) {
		v.crop.area = fullCrop(v.width, v.height)
		v.crop.width, v.crop.height = v.width, v.height
		v.crop.drag = cropGesture{}
		v.crop.applied = false
	}
}

func (v *Preview) drawCropControls() {
	v.syncCrop()
	u := &v.crop
	imgui.BeginDisabledV(!v.controlsAvailable() || v.inAudioTail() || v.exportBusy())
	if imgui.Checkbox("Crop area", &u.enabled) {
		u.drag = cropGesture{}
	}
	if imgui.BeginItemTooltip() {
		imgui.TextUnformatted("Drag a corner, edge or the inside of the area. Escape cancels a drag.")
		imgui.TextUnformatted("Enable Apply crop to use this area in preview and export.")
		imgui.EndTooltip()
	}
	if u.enabled {
		imgui.SameLine()
		if imgui.Button("Reset crop") {
			u.area, u.drag = fullCrop(u.width, u.height), cropGesture{}
			if u.applied {
				u.applied = false
				v.visualChanged()
			}
		}
		imgui.SameLine()
		imgui.BeginDisabledV(!u.sourceKnown)
		if imgui.Checkbox("Apply crop", &u.applied) {
			v.visualChanged()
		}
		imgui.EndDisabled()
		imgui.SameLine()
		imgui.TextUnformatted(fmt.Sprintf("%d × %d at %d, %d", u.area.Right-u.area.Left, u.area.Bottom-u.area.Top, u.area.Left, u.area.Top))
	}
	imgui.EndDisabled()
}

func (v *Preview) drawCropOverlay(draw *imgui.DrawList, projection videogeometry.Projection, size imgui.Vec2) {
	v.syncCrop()
	u := &v.crop
	previous := u.area
	imgui.InvisibleButton("##crop surface", size)
	mouse := imgui.MousePos()
	point := videogeometry.Point{X: float64(mouse.X), Y: float64(mouse.Y)}
	radius := float64(imgui.FrameHeight()) * .35
	hit := cropHandle(0)
	interactive := v.controlsAvailable() && windowFocused() && v.picker == nil && !v.wantDialog && !v.exportBusy()
	if interactive && imgui.IsItemHovered() {
		hit = hitCrop(point, u.area, projection, radius)
	}
	if interactive && imgui.IsItemActivated() && hit != 0 {
		u.drag = cropGesture{edge: hit, start: u.area, origin: projection.ToSource(point), projection: projection}
	}
	if u.drag.edge != 0 && imgui.IsKeyPressedBoolV(imgui.KeyEscape, false) {
		u.area, u.drag = u.drag.start, cropGesture{}
	}
	if !interactive || !imgui.IsItemActive() || u.drag.projection != projection {
		u.drag = cropGesture{}
	}
	if u.drag.edge != 0 && imgui.IsMouseDown(imgui.MouseButtonLeft) {
		now := projection.ToSource(point)
		delta := videogeometry.Point{X: now.X - u.drag.origin.X, Y: now.Y - u.drag.origin.Y}
		u.area = dragCrop(u.drag.start, delta, u.drag.edge, u.width, u.height)
		hit = u.drag.edge
	}
	if u.applied && u.area != previous {
		v.invalidateVisualSettings()
		// The crop controls above the preview read the new bounds on the next frame.
		v.redrawNextFrame = true
	}
	if hit != 0 {
		imgui.SetMouseCursor(cropMouseCursor(hit, projection))
	}
	quad := func(r cropRect) [4]imgui.Vec2 {
		var points [4]imgui.Vec2
		for i, p := range projection.Corners(r.bounds()) {
			points[i] = imgui.Vec2{X: float32(p.X), Y: float32(p.Y)}
		}
		return points
	}
	r := u.area
	for _, mask := range [4]cropRect{{Right: u.width, Bottom: r.Top}, {Top: r.Bottom, Right: u.width, Bottom: u.height}, {Top: r.Top, Right: r.Left, Bottom: r.Bottom}, {Left: r.Right, Top: r.Top, Right: u.width, Bottom: r.Bottom}} {
		if mask.Right > mask.Left && mask.Bottom > mask.Top {
			p := quad(mask)
			draw.AddQuadFilled(p[0], p[1], p[2], p[3], 0x99000000)
		}
	}
	p := quad(r)
	color := imgui.ColorU32Col(imgui.ColPlotHistogram)
	draw.AddQuadV(p[0], p[1], p[2], p[3], 0xff000000, 3)
	draw.AddQuadV(p[0], p[1], p[2], p[3], color, 1)
	half := float32(radius / 2)
	for _, handle := range r.handles() {
		p := projection.ToScreen(handle)
		low := imgui.Vec2{X: float32(p.X) - half, Y: float32(p.Y) - half}
		high := imgui.Vec2{X: float32(p.X) + half, Y: float32(p.Y) + half}
		draw.AddRectFilled(low, high, color)
		draw.AddRect(low, high, 0xff000000)
	}
}

func cropMouseCursor(edge cropHandle, projection videogeometry.Projection) imgui.MouseCursor {
	if edge == cropMove {
		return imgui.MouseCursorResizeAll
	}
	direction := videogeometry.Point{}
	if edge&cropLeft != 0 {
		direction.X = -1
	} else if edge&cropRight != 0 {
		direction.X = 1
	}
	if edge&cropTop != 0 {
		direction.Y = -1
	} else if edge&cropBottom != 0 {
		direction.Y = 1
	}
	delta := projection.ScreenVector(direction)
	dx, dy := delta.X, delta.Y
	if direction.X != 0 && direction.Y != 0 {
		if dx*dy > 0 {
			return imgui.MouseCursorResizeNWSE
		}
		return imgui.MouseCursorResizeNESW
	}
	if math.Abs(dx) > math.Abs(dy) {
		return imgui.MouseCursorResizeEW
	}
	return imgui.MouseCursorResizeNS
}
