package desktop

/*
#include "native_windows.h"
*/
import "C"

import (
	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/encodercaps"
	"video-editor/internal/mediatools"
	"video-editor/internal/reencode"
)

type encoderSupportRow struct{ label, status, details string }

var cpuEncoders = [...]string{"libx264", "libx265"}

const amfAV1PresetKbps = 6000

type amfAV1Preset struct{ name, speed string }

var amfAV1Presets = [...]amfAV1Preset{
	{name: "AV1 AMF balanced", speed: "balanced"},
	{name: "AV1 AMF quality", speed: "quality"},
}

func (p amfAV1Preset) matches(profile reencode.Profile) bool {
	return profile.VideoEncoder == "av1_amf" && profile.Speed == p.speed &&
		profile.RateControl == reencode.AverageBitrate && profile.VideoKbps == amfAV1PresetKbps
}

func (e *encodeControls) applyAMFAV1Preset(preset amfAV1Preset) {
	e.selectEncoder("av1_amf")
	e.profile.Name, e.profile.Speed = preset.name, preset.speed
	e.profile.RateControl, e.profile.VideoKbps = reencode.AverageBitrate, amfAV1PresetKbps
}

type encoderSupportControls struct {
	worker    *encodercaps.Worker
	revision  uint64
	rows      []encoderSupportRow
	available []encodercaps.Encoder
}

func (u *encoderSupportControls) sync() encodercaps.State {
	if u.worker == nil {
		return encodercaps.State{}
	}
	state := u.worker.Status()
	if !state.Ready {
		u.available = u.available[:0]
		return state
	}
	if state.Revision == u.revision {
		return state
	}
	report := u.worker.Result()
	u.rows = make([]encoderSupportRow, len(report.Encoders))
	u.available = u.available[:0]
	for i, support := range report.Encoders {
		profile := reencode.Profile{VideoEncoder: support.Name}
		row := encoderSupportRow{label: profile.Backend() + " / " + profile.VideoName(), status: "Unavailable", details: support.Name + "\n" + support.Reason}
		if support.Available {
			row.status, row.details = "Test passed", support.Name+"\nEncoding and decoding passed."
			u.available = append(u.available, support.Encoder)
		} else if !support.Compiled {
			row.status = "Not in FFmpeg"
		}
		u.rows[i] = row
	}
	u.revision = state.Revision
	return state
}

func (u *encoderSupportControls) supports(name string) bool {
	u.sync()
	for _, encoder := range u.available {
		if encoder.Name == name {
			return true
		}
	}
	return false
}

func (v *Preview) drawVideoEncoder() bool {
	e := &v.encoding
	v.encoders.sync()
	imgui.TextUnformatted("Video encoder")
	imgui.SetNextItemWidth(-1)
	changed := false
	current := e.profile.Backend() + " / " + e.profile.VideoName()
	if !e.limitSize {
		for _, preset := range amfAV1Presets {
			if preset.matches(e.profile) {
				current = preset.name
			}
		}
	}
	if imgui.BeginCombo("##Video encoder", current) {
		choices := append([]string(nil), cpuEncoders[:]...)
		for _, encoder := range v.encoders.available {
			if encoder.Hardware {
				choices = append(choices, encoder.Name)
			}
		}
		for _, name := range choices {
			if name == "av1_amf" && !e.limitSize {
				for _, preset := range amfAV1Presets {
					selected := preset.matches(e.profile)
					if imgui.SelectableBoolV(preset.name, selected, 0, imgui.Vec2{}) && !selected {
						e.applyAMFAV1Preset(preset)
						changed = true
					}
					if selected {
						imgui.SetItemDefaultFocus()
					}
				}
				continue
			}
			profile := reencode.Profile{VideoEncoder: name}
			selected := e.profile.VideoEncoder == name
			if imgui.SelectableBoolV(profile.Backend()+" / "+profile.VideoName(), selected, 0, imgui.Vec2{}) && !selected {
				e.selectEncoder(name)
				changed = true
			}
			if selected {
				imgui.SetItemDefaultFocus()
			}
		}
		imgui.EndCombo()
	}
	if e.profile.Hardware() {
		imgui.TextDisabled("GPU encodes video; decoding, filters and audio also use the CPU.")
	} else if len(v.encoders.available) == 0 {
		imgui.TextDisabled("Check Encoder support above to find compatible GPU encoders.")
	}
	if e.profile.VideoName() == "AV1" {
		imgui.TextWrapped("Some older devices and players may not support AV1. Choose H.264 for wider compatibility.")
	}
	return changed
}

func (v *Preview) drawSizeLimitEncoder() bool {
	e := &v.encoding
	imgui.TextWrapped("Maximum file size uses verified two-pass CPU encoding. GPU bitrate and QP do not enforce a hard size limit.")
	if name, ok := e.profile.SizeLimitEncoder(); ok {
		if imgui.Button("Use CPU / " + e.profile.VideoName() + " for size limit") {
			e.selectEncoder(name)
			return true
		}
		return false
	}
	imgui.TextWrapped("This codec has no verified CPU size-limit path. Choose the output codec:")
	for _, name := range cpuEncoders {
		profile := reencode.Profile{VideoEncoder: name}
		if imgui.Button("Use CPU / " + profile.VideoName() + " for size limit") {
			e.selectEncoder(name)
			return true
		}
	}
	return false
}

func (v *Preview) checkEncoders(refresh bool) {
	if v.closing || v.exportBusy() || v.queueActive() {
		return
	}
	if v.encoders.worker == nil {
		v.encoders.worker = encodercaps.NewWorker(mediatools.Paths{FFmpeg: v.options.FFmpegPath, FFprobe: v.options.FFprobePath}, func() { C.host_wake() })
	}
	v.encoders.worker.Check(refresh)
}

func (v *Preview) drawEncoderSupport(focused bool) {
	if !imgui.CollapsingHeaderTreeNodeFlags("Encoder support") {
		return
	}
	u := &v.encoders
	state := u.sync()
	imgui.BeginDisabledV(!focused || state.Running || v.exportBusy() || v.queueActive())
	label := "Check encoders"
	if state.Ready {
		label = "Check again"
	}
	if imgui.Button(label) {
		v.checkEncoders(state.Ready)
	}
	imgui.EndDisabled()
	if u.worker != nil {
		state = u.worker.Status()
	}
	if state.Running {
		imgui.TextWrapped(state.Progress)
		imgui.BeginDisabledV(!focused || state.Cancelling)
		if imgui.Button("Cancel encoder check") {
			u.worker.Cancel()
		}
		imgui.EndDisabled()
	}
	if state.Error != "" {
		imgui.TextWrapped(state.Error)
	}
	if state.Ready {
		u.sync()
		if imgui.BeginTableV("##encoder support", 2, imgui.TableFlagsSizingStretchProp, imgui.Vec2{}, 0) {
			statusWidth := imgui.CalcTextSize("Unavailable").X + imgui.CurrentStyle().FramePadding().X*2
			imgui.TableSetupColumnV("Encoder", imgui.TableColumnFlagsWidthStretch, 0, 0)
			imgui.TableSetupColumnV("Status", imgui.TableColumnFlagsWidthFixed, statusWidth, 0)
			for _, row := range u.rows {
				imgui.TableNextRow()
				imgui.TableNextColumn()
				imgui.TextUnformatted(row.label)
				imgui.TableNextColumn()
				imgui.PushIDStr(row.label)
				if imgui.SmallButton(row.status) {
					imgui.OpenPopupStr("Encoder details")
				}
				if imgui.BeginPopup("Encoder details") {
					imgui.PushTextWrapPosV(imgui.FontSize() * 40)
					imgui.TextUnformatted(row.details)
					imgui.PopTextWrapPos()
					imgui.EndPopup()
				}
				imgui.PopID()
			}
			imgui.EndTable()
		}
		imgui.TextDisabled("Small 8-bit SDR sample. Click a status for details.")
	}
}
