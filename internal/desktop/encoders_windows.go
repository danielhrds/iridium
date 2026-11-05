package desktop

/*
#include "native_windows.h"
*/
import "C"

import (
	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/encodercaps"
	"video-editor/internal/mediatools"
)

type encoderSupportRow struct{ label, status, details string }
type encoderSupportControls struct {
	worker   *encodercaps.Worker
	revision uint64
	rows     []encoderSupportRow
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
	state := encodercaps.State{}
	if u.worker != nil {
		state = u.worker.Status()
	}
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
		if state.Revision != u.revision {
			report := u.worker.Result()
			u.rows = make([]encoderSupportRow, len(report.Encoders))
			for i, support := range report.Encoders {
				codec := map[string]string{"h264": "H.264", "hevc": "HEVC", "av1": "AV1"}[support.Codec]
				row := encoderSupportRow{label: support.Backend + " / " + codec, status: "Unavailable", details: support.Name + "\n" + support.Reason}
				if support.Available {
					row.status, row.details = "Test passed", support.Name+"\nEncoding and decoding passed."
				} else if !support.Compiled {
					row.status = "Not in FFmpeg"
				}
				u.rows[i] = row
			}
			u.revision = state.Revision
		}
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
	imgui.TextDisabled("Exports use software encoding.")
}
