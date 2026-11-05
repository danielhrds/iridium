//go:build native_smoke

package desktop

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/reencode"
	"video-editor/internal/videogeometry"
)

type transitionFrames struct {
	size image.Point
	data []byte
}

func (f transitionFrames) rgb(frame, x, y int) [3]uint32 {
	i := ((frame*f.size.Y+y)*f.size.X + x) * 3
	return [3]uint32{uint32(f.data[i]), uint32(f.data[i+1]), uint32(f.data[i+2])}
}

func TestPreviewTransformTransitions(t *testing.T) {
	ffmpeg := os.Getenv("VIDEO_EDITOR_FFMPEG_PATH")
	if ffmpeg == "" {
		t.Skip("set VIDEO_EDITOR_FFMPEG_PATH")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	invoke := func(args ...string) []byte {
		t.Helper()
		command := exec.CommandContext(ctx, ffmpeg, append([]string{"-v", "error", "-nostdin"}, args...)...)
		var diagnostic bytes.Buffer
		command.Stderr = &diagnostic
		data, err := command.Output()
		if err != nil {
			t.Fatalf("FFmpeg transition fixture/reference: %v; %s", err, diagnostic.String())
		}
		return data
	}
	base, video := filepath.Join(t.TempDir(), "base.mp4"), filepath.Join(t.TempDir(), "rotated.mp4")
	pattern := "nullsrc=s=160x96:r=30,geq=lum='40+20*mod(N,8)':cb=128:cr=128,drawbox=x=11:y=8:w=35:h=23:c=red:t=fill,drawbox=x=65:y=9:w=49:h=31:c=lime:t=fill,drawbox=x=13:y=51:w=52:h=23:c=yellow:t=fill,drawbox=x=100:y=51:w=33:h=33:c=magenta:t=fill,setsar=3/2"
	invoke("-f", "lavfi", "-i", pattern, "-t", "30", "-c:v", "libx264", "-crf", "0", "-threads", "2", base)
	invoke("-display_rotation", "90", "-i", base, "-c", "copy", video)
	read := func(size image.Point, filters []string) transitionFrames {
		t.Helper()
		args := []string{"-noautorotate", "-display_rotation", "0", "-i", video}
		if len(filters) > 0 {
			args = append(args, "-vf", strings.Join(filters, ","))
		}
		data := invoke(append(args, "-frames:v", "8", "-threads", "1", "-pix_fmt", "rgb24", "-f", "rawvideo", "pipe:1")...)
		if len(data) != size.X*size.Y*3*8 {
			t.Fatalf("unexpected reference byte count: %d for %v", len(data), size)
		}
		return transitionFrames{size, data}
	}
	source := read(image.Pt(160, 96), nil)
	type setting struct {
		turns, flips     int
		area             cropRect
		editing, applied bool
		mode             videogeometry.ScaleMode
		reference        transitionFrames
		samples          []image.Point
	}
	var settings []setting
	for turns := range 4 {
		for flips := range 4 {
			area := cropRect{5, 7, 119, 73}
			if flips&2 != 0 {
				area = cropRect{17, 13, 139, 87}
			}
			entry := setting{turns: turns, flips: flips, area: area, applied: (turns+flips)%3 != 0, mode: videogeometry.ScaleMode((turns + flips) % 3)}
			var filters []string
			if entry.applied {
				filters = append(filters, fmt.Sprintf("crop=%d:%d:%d:%d:exact=1", area.Right-area.Left, area.Bottom-area.Top, area.Left, area.Top))
			}
			if flips&1 != 0 {
				filters = append(filters, "hflip")
			}
			if flips&2 != 0 {
				filters = append(filters, "vflip")
			}
			for range (3 + turns) % 4 {
				filters = append(filters, "transpose=clock")
			}
			switch entry.mode {
			case videogeometry.Fit:
				filters = append(filters, "scale=128:96:force_original_aspect_ratio=decrease:force_divisible_by=2:reset_sar=1,format=yuv420p,pad=128:96:(ow-iw)/2:(oh-ih)/2")
			case videogeometry.Fill:
				filters = append(filters, "scale=128:96:force_original_aspect_ratio=increase:force_divisible_by=2:reset_sar=1,format=yuv420p,crop=128:96:(iw-ow)/2:(ih-oh)/2")
			case videogeometry.Stretch:
				filters = append(filters, "scale=128:96")
			}
			entry.reference = read(image.Pt(128, 96), filters)
			first := image.NewNRGBA(image.Rect(0, 0, 128, 96))
			for y := range 96 {
				for x := range 128 {
					rgb := entry.reference.rgb(0, x, y)
					i := first.PixOffset(x, y)
					first.Pix[i], first.Pix[i+1], first.Pix[i+2], first.Pix[i+3] = byte(rgb[0]), byte(rgb[1]), byte(rgb[2]), 255
				}
			}
			for y := 8; y < 88; y += 8 {
				for x := 8; x < 120; x += 8 {
					if visualStablePixel(first, x, y, 6) {
						entry.samples = append(entry.samples, image.Pt(x, y))
					}
				}
			}
			if len(entry.samples) < 16 {
				t.Fatalf("too few stable reference samples: turns=%d flips=%d count=%d", turns, flips, len(entry.samples))
			}
			animated := false
			for _, sample := range entry.samples {
				first, last := entry.reference.rgb(0, sample.X, sample.Y), entry.reference.rgb(7, sample.X, sample.Y)
				for channel := range first {
					animated = animated || math.Abs(float64(first[channel])-float64(last[channel])) > 24
				}
			}
			if !animated {
				t.Fatalf("reference samples could not detect a stale frame: turns=%d flips=%d", turns, flips)
			}
			settings = append(settings, entry)
			entry.editing, entry.reference, entry.samples = true, transitionFrames{}, nil
			settings = append(settings, entry)
		}
	}
	h := newPreviewHarness(t, video)
	h.editor = true
	v := h.v
	smokeWindow(0, 1600, 1000)
	h.wait(func() bool { return v.controlsAvailable() && v.crop.sourceKnown && !v.state.Paused })
	v.encoding.initialize()
	v.encoding.profile.Resolution = reencode.Resolution{Width: 128, Height: 96}
	h.step()
	layout := func() [6]imgui.Vec2 {
		var bounds [6]imgui.Vec2
		for i, name := range []string{"Preview", "Timeline", "Properties"} {
			window := imgui.InternalFindWindowByName(name)
			if window == nil || window.CData == nil {
				t.Fatalf("missing editor panel %s", name)
			}
			bounds[i*2], bounds[i*2+1] = window.Pos(), window.Size()
		}
		return bounds
	}
	panels := layout()
	device, texture, renderer := smokeDevice(), v.texture.GetTexID(), v.renderer
	var current setting
	var phases [8]bool
	rgb := func(pixel uint32) [3]uint32 { return [3]uint32{pixel & 255, pixel >> 8 & 255, pixel >> 16 & 255} }
	closeColor := func(actual, expected [3]uint32, tolerance float64) bool {
		for c := range actual {
			if math.Abs(float64(actual[c])-float64(expected[c])) > tolerance {
				return false
			}
		}
		return true
	}
	compare := func() {
		phasePixel, err := smokePixels(true, []image.Point{image.Pt(2, 2)})
		if err != nil {
			t.Fatal(err)
		}
		phase := -1
		for candidate := range 8 {
			if closeColor(rgb(phasePixel[0]), source.rgb(candidate, 2, 2), 3) {
				phase = candidate
				break
			}
		}
		if phase < 0 {
			t.Fatalf("decoded texture lost its source frame phase: %v", rgb(phasePixel[0]))
		}
		phases[phase] = true
		viewport, clip, ok := smokePreviewBounds()
		if !ok {
			t.Fatal("missing native preview viewport")
		}
		var positions []image.Point
		var expected [][3]uint32
		if current.editing {
			projection, ok := v.previewProjection(viewport, clip)
			if !ok {
				t.Fatal("missing crop projection")
			}
			for _, point := range []image.Point{{32, 24}, {72, 24}, {104, 32}, {32, 56}, {72, 56}, {104, 64}, {144, 80}, {8, 88}, {145, 8}} {
				p := videogeometry.Point{X: float64(point.X), Y: float64(point.Y)}
				screen := projection.ToScreen(p)
				want := source.rgb(phase, point.X, point.Y)
				if !current.area.bounds().Contains(p) {
					for c := range want {
						want[c] = want[c] * 102 / 255
					}
				}
				positions = append(positions, image.Pt(int(screen.X), int(screen.Y)))
				expected = append(expected, want)
			}
			for _, handle := range current.area.handles() {
				screen := projection.ToScreen(handle)
				positions = append(positions, image.Pt(int(screen.X), int(screen.Y)))
				expected = append(expected, rgb(imgui.ColorU32Col(imgui.ColPlotHistogram)))
			}
		} else {
			width, height := viewport.Width(), viewport.Width()*96/128
			if height > viewport.Height() {
				height, width = viewport.Height(), viewport.Height()*128/96
			}
			left, top := viewport.Left+(viewport.Width()-width)/2, viewport.Top+(viewport.Height()-height)/2
			for _, sample := range current.samples {
				positions = append(positions, image.Pt(int(left+(float64(sample.X)+.5)*width/128), int(top+(float64(sample.Y)+.5)*height/96)))
				expected = append(expected, current.reference.rgb(phase, sample.X, sample.Y))
			}
		}
		actual, err := smokePixels(false, positions)
		if err != nil {
			t.Fatal(err)
		}
		for i, pixel := range actual {
			if !closeColor(rgb(pixel), expected[i], 12) {
				t.Fatalf("same-frame composition: turns=%d flips=%d edit=%t apply=%t mode=%d phase=%d sample=%v actual=%v expected=%v", current.turns, current.flips, current.editing, current.applied, current.mode, phase, positions[i], rgb(pixel), expected[i])
			}
		}
		if smokeDevice() != device || v.texture.GetTexID() != texture || v.renderer != renderer || v.width != 160 || v.height != 96 || v.state.Rotation != 270 {
			t.Fatal("image edits reconfigured or replaced the raw video renderer")
		}
		if layout() != panels {
			t.Fatal("image edits changed the docked panel bounds")
		}
	}
	for _, paused := range []bool{true, false} {
		h.afterDraw = nil
		v.player.SetPaused(true)
		h.wait(func() bool { return v.state.Paused })
		h.move(v.Seek(2*time.Second), v.frames)
		v.player.SetPaused(paused)
		h.wait(func() bool { return v.state.Paused == paused })
		start := v.state.Position
		phases = [8]bool{}
		h.afterDraw = compare
		for cycle := range 2 {
			for _, entry := range settings {
				current = entry
				h.before = func() {
					v.crop.area, v.crop.enabled, v.crop.applied = current.area, current.editing, current.applied
					v.crop.turns, v.crop.flipH, v.crop.flipV = current.turns, current.flips&1 != 0, current.flips&2 != 0
					v.encoding.profile.ScaleMode = current.mode
					v.visualChanged()
				}
				h.step()
				if v.state.Paused != paused || paused && v.state.Position != start {
					t.Fatalf("image edit changed transport state: cycle=%d paused=%t position=%s->%s", cycle, paused, start, v.state.Position)
				}
			}
		}
		h.before = nil
		seen := 0
		for _, visible := range phases {
			if visible {
				seen++
			}
		}
		if !paused && (seen < 3 || v.state.Position <= start) {
			t.Fatalf("playing image remained stale: phases=%d position=%s->%s", seen, start, v.state.Position)
		}
		t.Logf("64 consecutive transform submissions passed; paused=%t visible phases=%d position=%s->%s", paused, seen, start, v.state.Position)
	}
}
