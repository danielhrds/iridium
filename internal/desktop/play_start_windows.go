package desktop

import (
	"math"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/preferences"
)

// playStart remembers the timeline position where Play/stop started playback, so stopping can
// return there. It moves when the user navigates during playback and is cleared by Pause here.
type playStart struct {
	at  time.Duration
	set bool
}

// playStop starts playback, or stops it and returns to where it started when the preference asks.
func (v *Preview) playStop() {
	if !v.controlsAvailable() {
		return
	}
	if !v.timelinePlaying() {
		v.beginPlayback()
		return
	}
	start := v.playStart
	v.playStart = playStart{}
	v.toggleEditorPlayback()
	if start.set && v.playback.StopReturnsToStart && !v.timelinePlaying() {
		v.seekResume = false
		v.seekTimelineAt(start.at, false)
	}
}

// pauseHere pauses at the current position, which becomes the next start point. When stopped it
// starts playback like Play/stop.
func (v *Preview) pauseHere() {
	if !v.controlsAvailable() {
		return
	}
	if !v.timelinePlaying() {
		v.beginPlayback()
		return
	}
	v.playStart = playStart{}
	v.toggleEditorPlayback()
}

func (v *Preview) beginPlayback() {
	at, ok := v.editorTimelinePosition()
	if v.sequence.ended || at >= v.timelineDuration() {
		// Playback restarts from the beginning once it has reached the end.
		at = 0
	}
	v.toggleEditorPlayback()
	v.playStart = playStart{}
	if ok && v.timelinePlaying() {
		v.playStart = playStart{at: at, set: true}
	}
}

// movePlayStart records a user navigation during playback as the new start point.
func (v *Preview) movePlayStart(at time.Duration) {
	if v.playStart.set {
		v.playStart.at = max(0, at)
	}
}

// movePlayStartToSource maps a source position chosen by the user onto the timeline.
func (v *Preview) movePlayStartToSource(source time.Duration) {
	if !v.playStart.set {
		return
	}
	if at, _, ok := v.timeline.index.TimelineTime(source); ok {
		v.movePlayStart(at)
	}
}

func (v *Preview) setPlayback(settings preferences.Playback) {
	if settings == v.playback {
		return
	}
	v.playback = settings
	if v.preferences != nil {
		config := v.preferences.Snapshot().Config
		config.Playback = settings
		v.preferences.Submit(config)
	}
}

// showPlayStart reports whether the start-point marker should be drawn.
func (v *Preview) showPlayStart() bool {
	return v.playStart.set && v.playback.StopReturnsToStart && v.timelinePlaying()
}

// drawPlayStartMarker draws a dashed vertical line and a hollow diamond at x, from top to bottom.
func drawPlayStartMarker(draw *imgui.DrawList, x, top, bottom float32) {
	s := uiScale()
	x = float32(math.Round(float64(x)))
	line := themeU32(0xECEEED, 0.6)
	dash, gap := 4*s, 3*s
	for y := top; y < bottom; y += dash + gap {
		draw.AddLine(imgui.Vec2{X: x, Y: y}, imgui.Vec2{X: x, Y: min(y+dash, bottom)}, line)
	}
	r := 3.5 * s
	cy := top + r + 1*s
	points := [...]imgui.Vec2{{X: x, Y: cy - r}, {X: x + r, Y: cy}, {X: x, Y: cy + r}, {X: x - r, Y: cy}}
	draw.AddQuadFilled(points[0], points[1], points[2], points[3], themeU32(themeColBg, 1))
	draw.AddQuad(points[0], points[1], points[2], points[3], themeU32(0xECEEED, 0.75))
}
