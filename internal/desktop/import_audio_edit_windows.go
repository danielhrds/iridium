package desktop

import (
	"errors"
	"math"
	"strings"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/domain"
)

type importedAudioGesture struct {
	active            bool
	edge              selectionEdge
	anchor            time.Duration
	original, preview domain.ImportedAudio
}

type importedAudioMenu struct {
	id, revision      uint64
	position, in, out string
	gain              int32
	muted             bool
}

func signedTimecode(position time.Duration) string {
	if position < 0 {
		return "-" + boundaryTimecode(-position)
	}
	return boundaryTimecode(position)
}

func parseAudioPosition(text string) (time.Duration, error) {
	text = strings.TrimSpace(text)
	at, err := parseTimecode(strings.TrimPrefix(text, "-"))
	if strings.HasPrefix(text, "-") {
		at = -at
	}
	return at, err
}

func (v *Preview) updateImportedClip(clip domain.ImportedAudio) bool {
	if v.exportBusy() {
		return false
	}
	changed, err := v.segments.list.UpdateImportedAudio(clip)
	v.importedAudio.errorText = ""
	if err != nil {
		v.importedAudio.errorText = err.Error()
	}
	if changed {
		v.syncTimeline()
	}
	return changed
}

func (v *Preview) splitImportedClip() {
	at, onTimeline := v.editorTimelinePosition()
	if !onTimeline || v.exportBusy() {
		return
	}
	right, err := v.segments.list.SplitImportedAudio(v.importedAudio.selected, at)
	v.importedAudio.errorText = ""
	if err != nil {
		v.importedAudio.errorText = err.Error()
		return
	}
	v.syncTimeline()
	v.importedAudio.selected = right
}

func (v *Preview) removeImportedClip() {
	if !v.exportBusy() && v.segments.list.RemoveImportedAudio(v.importedAudio.selected) {
		v.syncTimeline()
	}
}

func (v *Preview) selectImportedClip(id uint64) {
	v.importedAudio.selected = id
	v.segments.selected = -1
	v.timeline.wholeSelected = false
	v.timeline.mark = timelineMark{}
}

func (v *Preview) openImportedAudioMenu(clip domain.ImportedAudio) {
	a := &v.importedAudio
	v.selectImportedClip(clip.ID)
	a.menu = importedAudioMenu{id: clip.ID, revision: a.revision, position: signedTimecode(clip.Offset), in: boundaryTimecode(clip.SourceStart), out: boundaryTimecode(clip.Out()), gain: int32(clip.GainDB), muted: clip.Muted}
	a.errorText = ""
	imgui.OpenPopupStr("##imported audio settings")
}

func (v *Preview) handleImportedAudio(importedTop, rowHeight, rowGap float32, mouse imgui.Vec2, left, scale float32, position time.Duration, hovered, activated, interactive bool, project func(time.Duration) float32) {
	a := &v.importedAudio
	stride := max(1, rowHeight+rowGap)
	row := -1
	if mouse.Y >= importedTop {
		row = int((mouse.Y - importedTop) / stride)
	}
	if hovered && interactive && row >= 0 && row < len(a.tracks) {
		if mouse.X < left {
			// Click on M button in imported track header toggles mute on the track.
			y := importedTop + float32(row)*stride
			btnW, btnH := 14*scale, 18*scale
			btnY := y + (rowHeight-btnH)*0.5
			muteX := left - 8*scale - btnW
			if activated && mouse.X >= muteX && mouse.X <= muteX+btnW && mouse.Y >= btnY && mouse.Y <= btnY+btnH && len(a.tracks[row].clips) > 0 {
				nextMute := !a.tracks[row].clips[0].Muted
				for _, c := range a.tracks[row].clips {
					c.Muted = nextMute
					v.updateImportedClip(c)
				}
			}
		} else {
			for _, clip := range a.tracks[row].clips {
				if position < max(0, clip.Offset) || position > clip.End() {
					continue
				}
				x1, x2 := project(clip.Offset), project(clip.End())
				edge := timelineEdgeAt(mouse.X, x1, x2, min(8*scale, (x2-x1)/3))
				if edge != selectionNone {
					imgui.SetMouseCursor(imgui.MouseCursorResizeEW)
				}
				if activated {
					v.selectImportedClip(clip.ID)
					a.gesture = importedAudioGesture{active: true, edge: edge, anchor: position, original: clip, preview: clip}
				}
				if imgui.IsMouseClickedBoolV(imgui.MouseButtonRight, false) {
					v.openImportedAudioMenu(clip)
				}
				imgui.SetTooltip("Drag to move. Drag an edge to trim. S splits the selected audio. Right-click for clip settings.")
				break
			}
		}
	}
	if g := &a.gesture; g.active {
		held := imgui.IsMouseDown(imgui.MouseButtonLeft)
		if !interactive || held && !imgui.IsItemActive() || imgui.IsKeyPressedBoolV(imgui.KeyEscape, false) {
			a.gesture = importedAudioGesture{}
			v.timeline.escapeHandled = true
		} else {
			clip := g.original
			delta := position - g.anchor
			switch g.edge {
			case selectionIn:
				clip.SourceStart = offsetTimelinePosition(clip.SourceStart, delta, 0, clip.Out()-1)
				clip.Offset += clip.SourceStart - g.original.SourceStart
			case selectionOut:
				clip.SourceEnd = offsetTimelinePosition(clip.Out(), delta, clip.SourceStart+1, clip.Duration)
			default:
				if delta > 0 && clip.Offset > math.MaxInt64-clip.Length()-delta {
					delta = math.MaxInt64 - clip.Length() - clip.Offset
				}
				clip.Offset += delta
			}
			g.preview = clip
			if !held {
				a.gesture = importedAudioGesture{}
				v.updateImportedClip(clip)
			}
		}
	}
	v.drawImportedAudioMenu()
}

func (v *Preview) drawImportedAudioMenu() {
	if !imgui.BeginPopup("##imported audio settings") {
		return
	}
	defer imgui.EndPopup()
	a := &v.importedAudio
	menu := &a.menu
	clip, found := v.segments.list.ImportedClip(menu.id)
	if !found || menu.revision != a.revision {
		imgui.CloseCurrentPopup()
		return
	}
	imgui.BeginDisabledV(v.exportBusy())
	defer imgui.EndDisabled()
	label := "Imported audio clip"
	if clip.Detached {
		label = "Detached source audio"
	}
	imgui.TextUnformatted(label)
	imgui.SetNextItemWidth(imgui.FrameHeight() * 13)
	imgui.InputTextWithHint("Timeline start", "[-]HH:MM:SS.mmm", &menu.position, 0, nil)
	imgui.SetNextItemWidth(imgui.FrameHeight() * 13)
	imgui.InputTextWithHint("Source In", "HH:MM:SS.mmm", &menu.in, 0, nil)
	imgui.SetNextItemWidth(imgui.FrameHeight() * 13)
	imgui.InputTextWithHint("Source Out", "HH:MM:SS.mmm", &menu.out, 0, nil)
	imgui.Checkbox("Mute", &menu.muted)
	imgui.SetNextItemWidth(imgui.FrameHeight() * 13)
	imgui.SliderIntV("Gain", &menu.gain, domain.MinCombinedAudioGainDB, domain.MaxCombinedAudioGainDB, "%d dB", imgui.SliderFlagsAlwaysClamp)
	imgui.TextDisabled("Boosts above 0 dB can clip.")
	if imgui.Button("Apply") {
		var err error
		clip.Offset, err = parseAudioPosition(menu.position)
		if err == nil {
			clip.SourceStart, err = parseTimecode(menu.in)
		}
		if err == nil {
			clip.SourceEnd, err = parseTimecode(menu.out)
		}
		if err == nil && clip.SourceEnd <= clip.SourceStart {
			err = errors.New("keep Source In before Source Out")
		}
		clip.Muted, clip.GainDB = menu.muted, int(menu.gain)
		if err != nil {
			a.errorText = err.Error()
		} else {
			v.updateImportedClip(clip)
			if a.errorText == "" {
				imgui.CloseCurrentPopup()
			}
		}
	}
	if imgui.Button("Split at playhead") {
		v.splitImportedClip()
		imgui.CloseCurrentPopup()
	}
	imgui.SameLine()
	if imgui.Button("Remove clip") {
		v.removeImportedClip()
		imgui.CloseCurrentPopup()
	}
	if a.errorText != "" {
		imgui.TextWrapped(a.errorText)
	}
}
