//go:build native_smoke

package desktop

import (
	"image"
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
)

func TestCropCaptureLoss(t *testing.T) {
	path, err := filepath.Abs(filepath.Join("..", "..", ".cache", "media-fixtures", "fnd07-final", "first", "long-gop-60.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	h := newTransportHarness(t, path)
	v := h.v
	h.wait(func() bool { return v.controlsAvailable() && v.crop.sourceKnown && !v.state.Paused })
	v.player.SetPaused(true)
	h.wait(func() bool { return v.state.Paused })
	v.crop.enabled = true
	v.crop.area = cropRect{80, 50, 240, 130}
	h.step()
	point := imgui.Vec2{X: h.origin.X + h.size.X/2, Y: h.origin.Y + h.size.Y/2}
	send := func(position imgui.Vec2, down int) {
		h.input = func() { smokeMouse(int(position.X), int(position.Y), down) }
		h.step()
		h.input = nil
	}
	send(point, -1)
	send(point, 1)
	if v.crop.drag.edge == 0 || !smokeHasCapture() {
		t.Fatal("native mouse press did not acquire the crop and Windows capture")
	}
	if !smokeLoseCapture() || !windowFocused() {
		t.Fatal("test did not transfer mouse capture while retaining keyboard focus")
	}
	area := v.crop.area
	point.X += 35
	send(point, -1)
	if v.crop.drag.edge != 0 || v.crop.area != area || imgui.IsMouseDown(imgui.MouseButtonLeft) {
		t.Fatal("capture loss retained a pressed mouse button or moved the crop")
	}
	send(point, 1)
	if v.crop.drag.edge == 0 || !smokeHasCapture() {
		t.Fatal("the next native press could not acquire a new crop gesture")
	}
	point.X += 25
	send(point, -1)
	if v.crop.area == area {
		t.Fatal("new crop gesture did not move after capture loss")
	}
	send(point, 0)
	if smokeHasCapture() || imgui.IsMouseDown(imgui.MouseButtonLeft) {
		t.Fatal("normal release retained capture or the pressed button")
	}
}

func TestPreviewDPIScaling(t *testing.T) {
	path, err := filepath.Abs(filepath.Join("..", "..", ".cache", "media-fixtures", "fnd07-final", "first", "long-gop-60.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	h := newTransportHarness(t, path)
	h.editor = true
	v := h.v
	h.wait(func() bool { return v.controlsAvailable() && v.crop.sourceKnown && !v.state.Paused })
	v.player.SetPaused(true)
	h.wait(func() bool { return v.state.Paused })
	h.move(v.Seek(time.Second), v.frames)
	v.crop.enabled, v.crop.area = true, cropRect{80, 50, 240, 130}
	smokeWindow(0, 1600, 1000)
	h.step()
	device, texture, position := smokeDevice(), v.texture, v.state.Position
	monitors := smokeMonitors()
	if len(monitors) == 0 {
		t.Fatal("Windows did not enumerate any monitors")
	}
	for _, monitor := range monitors {
		bounds := image.Rect(0, 0, min(1600, monitor.Bounds.Dx()), min(1000, monitor.Bounds.Dy())).Add(monitor.Bounds.Min)
		if !smokePlaceWindow(bounds) {
			t.Fatalf("could not place the preview on monitor %+v", monitor)
		}
		h.step()
		h.step()
		if smokeDevice() != device || v.texture != texture || !v.state.Paused || v.state.Position != position || imgui.CurrentStyle().FontScaleDpi() != monitor.Scale {
			t.Fatalf("monitor transition lost the paused image, resources or scale: %+v", monitor)
		}
		t.Logf("native monitor transition: bounds=%v scale=%f", monitor.Bounds, monitor.Scale)
	}
	var baseFont float32
	var frameHeight, fontSize float32
	h.after = func() {
		imgui.Begin("Preview")
		frameHeight, fontSize = imgui.FrameHeight(), imgui.FontSize()
		imgui.End()
	}
	for _, dpi := range []int{96, 144, 192, 120, 96} {
		smokeDPI(dpi)
		h.step()
		h.step()
		scale := float32(dpi) / 96
		style := imgui.CurrentStyle()
		if style.FontScaleDpi() != scale || style.WindowPadding().X != float32(math.Trunc(float64(14*scale))) {
			t.Fatalf("DPI %d did not scale fonts and widget spacing: font=%f padding=%v", dpi, style.FontScaleDpi(), style.WindowPadding())
		}
		if smokeDevice() != device || v.texture != texture || !v.state.Paused || v.state.Position != position || v.crop.area != (cropRect{80, 50, 240, 130}) {
			t.Fatalf("DPI %d: device=%x->%x texture=%p->%p paused=%t position=%s->%s crop=%+v", dpi, device, smokeDevice(), texture, v.texture, v.state.Paused, position, v.state.Position, v.crop.area)
		}
		viewport, clip, ok := smokePreviewBounds()
		if !ok {
			t.Fatal("editor did not draw the video viewport")
		}
		projection, ok := v.previewProjection(viewport, clip)
		if !ok {
			t.Fatalf("DPI %d has no video projection", dpi)
		}
		if baseFont == 0 {
			baseFont = fontSize
		}
		if math.Abs(float64(fontSize-baseFont*scale)) > .5 {
			t.Fatalf("DPI %d did not scale the font: %f, base=%f", dpi, fontSize, baseFont)
		}
		point := projection.ToScreen(v.crop.area.handles()[7])
		var pixel uint32
		h.afterDraw = func() { pixel = smokePixel(int(point.X), int(point.Y)) }
		h.step()
		h.afterDraw = nil
		if want := imgui.ColorU32Col(imgui.ColPlotHistogram); pixel != want {
			t.Fatalf("DPI %d crop handle was not drawn at its source projection: %08x, want %08x", dpi, pixel, want)
		}
		x, y := int(point.X-float64(frameHeight)*.25), int(point.Y)
		send := func(down int) {
			h.input = func() { smokeMouse(x, y, down) }
			h.step()
			h.input = nil
		}
		send(-1)
		send(1)
		if v.crop.drag.edge != cropLeft {
			t.Fatalf("DPI %d scaled handle could not be acquired outside the crop: edge=%d", dpi, v.crop.drag.edge)
		}
		send(0)
		t.Logf("simulated DPI=%d frame height=%f font=%f compact=%t", dpi, frameHeight, fontSize, v.layout.compact)
	}
	for _, change := range []struct {
		name  string
		apply func()
	}{
		{"resize", func() { smokeWindow(0, 1200, 800) }},
		{"DPI", func() { smokeDPI(144) }},
	} {
		viewport, clip, ok := smokePreviewBounds()
		if !ok {
			t.Fatal("missing video viewport before gesture")
		}
		projection, ok := v.previewProjection(viewport, clip)
		if !ok {
			t.Fatal("missing video projection before gesture")
		}
		point := projection.ToScreen(v.crop.area.handles()[7])
		send := func(down int) {
			h.input = func() { smokeMouse(int(point.X), int(point.Y), down) }
			h.step()
			h.input = nil
		}
		send(-1)
		send(1)
		if v.crop.drag.edge != cropLeft {
			t.Fatalf("%s test did not start a crop gesture", change.name)
		}
		area := v.crop.area
		change.apply()
		h.wait(func() bool { return v.crop.drag.edge == 0 })
		point.X += 30
		send(-1)
		if v.crop.area != area {
			t.Fatalf("%s kept using the stale gesture projection: %+v -> %+v", change.name, area, v.crop.area)
		}
		send(0)
	}
}
