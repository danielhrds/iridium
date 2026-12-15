package desktop

import (
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/shortcuts"
)

func (v *Preview) controlsAvailable() bool {
	return v.proxy.restore == nil && v.player != nil && v.ready && v.playing && v.state.Loaded && v.failure == nil && !v.retiring && !v.closing
}

func (v *Preview) TogglePlayback() {
	if !v.controlsAvailable() {
		return
	}
	v.clearSequencePlayback()
	v.seekResume = false
	v.seekFinish = 0
	paused := v.player.Paused()
	if paused && (v.state.EOF || v.state.RangeEnd > 0) {
		target := v.state.Position
		if v.state.EOF && (v.state.RangeEnd == 0 || !v.state.HasDuration || v.state.RangeEnd >= v.state.Duration) {
			target = 0
		}
		if v.player.Seek(target) == 0 {
			return
		}
	}
	v.player.SetPaused(!paused)
}

func (v *Preview) Seek(position time.Duration) uint64 {
	if !v.controlsAvailable() {
		return 0
	}
	playing := v.timelinePlaying()
	id := v.player.Seek(position)
	if id != 0 {
		v.clearSequencePlayback()
		v.trackSeek(id, position)
		if playing {
			v.movePlayStartToSource(position)
		}
	}
	return id
}

func (v *Preview) trackSeek(id uint64, position time.Duration) {
	if d := &v.diagnostic; d.trace != nil {
		d.seekAt, d.seekID, d.seekFrame = time.Now(), id, false
	}
	v.seekFinish = id
	v.seekTarget = position
	v.seekPosition = float32(position.Seconds())
}

func (v *Preview) cursorPosition() time.Duration {
	if v.sequenceStep.move != 0 {
		return v.sequenceStep.origin
	}
	if v.scrubbing || v.seekFinish != 0 {
		return v.seekTarget
	}
	return v.state.Position
}

func (v *Preview) Step(direction int) uint64 {
	if !v.controlsAvailable() {
		return 0
	}
	v.clearSequencePlayback()
	v.seekResume = false
	v.seekFinish = 0
	return v.player.Step(direction)
}

func (v *Preview) updateTransport() {
	if !v.controlsAvailable() || v.state.Error != "" {
		v.scrubbing, v.seekResume, v.seekFinish = false, false, 0
		return
	}
	if v.scrubbing && !windowFocused() {
		v.scrubbing = false
	}
	if v.scrubbing || v.selection.drag != selectionNone || v.player.Moving() || v.state.Seeking || v.state.CompletedMove < v.seekFinish {
		return
	}
	v.seekFinish = 0
	if v.seekResume {
		v.seekResume = false
		if v.state.ControlError == "" {
			v.player.SetPaused(false)
		}
	}
}

func (v *Preview) DrawTransport() {
	available := v.controlsAvailable()
	// ImGui's AppFocusLost is an event flag cleared at EndFrame, not persistent focus.
	focused := windowFocused() && v.picker == nil && !v.wantDialog
	imgui.BeginDisabledV(!available)
	label := "Play"
	if available && !v.player.Paused() {
		label = "Pause"
	}
	if imgui.ButtonV(label+"###playback", imgui.Vec2{X: imgui.FrameHeight() * 3}) && focused {
		v.TogglePlayback()
	}
	imgui.SameLine()
	imgui.TextUnformatted(timecode(v.state.Position, available && v.state.HasPosition) + " / " + timecode(v.state.Duration, available && v.state.HasDuration))
	imgui.EndDisabled()

	imgui.BeginDisabledV(!available || !v.state.Seekable || !v.state.HasDuration)
	if !v.scrubbing && v.seekFinish == 0 && (v.player == nil || !v.player.Moving()) {
		v.seekPosition = float32(v.state.Position.Seconds())
	}
	imgui.SetNextItemWidth(-1)
	changed := imgui.SliderFloatV("##position", &v.seekPosition, 0, float32(v.state.Duration.Seconds()), "", imgui.SliderFlagsNoInput)
	if imgui.IsItemActivated() && available && focused {
		if v.seekFinish == 0 && !v.seekResume {
			v.seekResume = !v.player.Paused()
		}
		v.scrubbing = true
		v.player.SetPaused(true)
	}
	if changed && available && focused {
		v.Seek(time.Duration(float64(v.seekPosition) * float64(time.Second)))
	}
	if v.scrubbing && (!imgui.IsItemActive() || !focused) {
		v.scrubbing = false
		// The latest drag request is already exact; do not repeat it on release.
		v.updateTransport()
	}
	if imgui.IsItemHovered() {
		b := &v.shortcuts.bindings
		imgui.SetTooltip(b.PlayPause.String() + ": play/pause   " + b.PreviousFrame.String() + ": previous frame   " + b.NextFrame.String() + ": next frame")
	}
	imgui.EndDisabled()
	if available && v.state.ControlError != "" {
		imgui.PushTextWrapPos()
		imgui.TextUnformatted(v.state.ControlError)
		imgui.PopTextWrapPos()
	}
}

func (v *Preview) editorShortcutsAvailable() bool {
	io := imgui.CurrentIO()
	focused := windowFocused() && v.picker == nil && !v.wantDialog
	return v.controlsAvailable() && focused && !io.WantTextInput() && !io.KeySuper() && !imgui.IsAnyItemActive() && !imgui.IsPopupOpenStrV("", imgui.PopupFlagsAnyPopup) && !v.shortcutInputBlocked()
}

func (v *Preview) repeatingTransportKey() bool {
	return v.editorShortcutsAvailable() && (v.shortcutHeld(shortcuts.PreviousFrame) || v.shortcutHeld(shortcuts.NextFrame))
}

func (v *Preview) claimShortcutKeys(action shortcuts.Action) {
	owner := imgui.IDStr("##transport_shortcuts")
	binding := v.shortcuts.bindings.For(action)
	for _, chord := range [...]shortcuts.Chord{binding.Primary, binding.Alternate} {
		if chord.Key != "" && shortcutModifiersMatch(chord) {
			imgui.InternalSetKeyOwner(shortcutKeys[chord.Key], owner)
		}
	}
}

func (v *Preview) HandleTransportShortcuts() {
	if !v.editorShortcutsAvailable() {
		return
	}
	v.claimShortcutKeys(shortcuts.PreviousFrame)
	v.claimShortcutKeys(shortcuts.NextFrame)
	play := v.shortcutPressed(shortcuts.PlayPause, false)
	if !play && v.shortcutPressed(shortcuts.PauseHere, false) {
		if v.layout.initialized {
			v.pauseHere()
		} else {
			v.TogglePlayback()
		}
		return
	}
	direction := 0
	if v.shortcutPressed(shortcuts.PreviousFrame, true) {
		direction = -1
	} else if v.shortcutPressed(shortcuts.NextFrame, true) {
		direction = 1
	}
	if play {
		if v.layout.initialized {
			v.playStop()
		} else {
			v.TogglePlayback()
		}
	} else if direction != 0 {
		if v.layout.initialized {
			v.stepEditor(direction)
		} else {
			v.Step(direction)
		}
	}
}
