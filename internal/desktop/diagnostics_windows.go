package desktop

/*
#include <stdlib.h>
#include "native_windows.h"
*/
import "C"

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
	"unsafe"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/diagnostics"
	"video-editor/internal/exportfile"
	"video-editor/internal/playback"
	"video-editor/internal/shortcuts"
)

type diagnosticControls struct {
	open, toggle                       bool
	status                             string
	session                            *diagnostics.Recorder
	trace                              *previewCompositionTrace
	rows                               [diagnostics.ExportTotal + 1][4]string
	countLabel                         string
	refresh, windowAt, mediaAt, seekAt time.Time
	seekID, previousPresent            uint64
	seekFrame                          bool
	player                             *playback.Player
	drops, decoderDrops                int64
}

func (v *Preview) startDiagnostics() {
	d := &v.diagnostic
	d.session = diagnostics.Start()
	d.refresh, d.windowAt, d.mediaAt, d.seekAt = time.Time{}, time.Time{}, time.Time{}, time.Time{}
	d.seekID, d.previousPresent = 0, 0
	d.seekFrame = false
	d.player, d.drops, d.decoderDrops = v.player, v.state.Drops, v.state.DecoderDrops
	origin := time.Now()
	d.trace = &previewCompositionTrace{
		now:    func() uint64 { return uint64(time.Since(origin)) },
		record: func(frame previewCompositionFrame) { v.recordDiagnostics(frame) },
	}
}

func (d *diagnosticControls) stop() {
	if d.trace != nil {
		d.session.Stop()
		d.trace = nil
		d.refresh = time.Time{}
	}
}

func (v *Preview) compositionTrace() *previewCompositionTrace {
	if previewCompositionEnabled && previewComposition != nil {
		return previewComposition
	}
	return v.diagnostic.trace
}

func (v *Preview) recordDiagnostics(frame previewCompositionFrame) {
	d := &v.diagnostic
	if d.trace == nil {
		return
	}
	started := time.Now()
	s := d.session
	s.Observe(diagnostics.FrameSetup, frame.SetupNS)
	s.Observe(diagnostics.PreviewUpdate, frame.UpdateNS-frame.VideoNS)
	if frame.VideoFrame {
		s.Observe(diagnostics.VideoRender, frame.VideoNS)
	}
	s.Observe(diagnostics.Widgets, frame.WidgetsNS)
	s.Observe(diagnostics.ImGui, frame.ImGuiNS)
	s.Observe(diagnostics.Submit, frame.SubmitNS)
	s.Observe(diagnostics.Present, frame.PresentNS)
	if d.previousPresent != 0 {
		s.Observe(diagnostics.PresentInterval, time.Duration(frame.PresentedNS-d.previousPresent))
	}
	d.previousPresent = frame.PresentedNS
	if !d.windowAt.IsZero() {
		s.Observe(diagnostics.WindowReady, time.Since(d.windowAt))
		d.windowAt = time.Time{}
	}
	if frame.VideoFrame && !v.retiring && !d.mediaAt.IsZero() {
		s.Observe(diagnostics.MediaReady, time.Since(d.mediaAt))
		d.mediaAt = time.Time{}
	}

	drops, decoder := v.state.Drops, v.state.DecoderDrops
	reset := d.player != v.player || drops < d.drops || decoder < d.decoderDrops
	base, baseDecoder := d.drops, d.decoderDrops
	if d.player != v.player || drops < base {
		base = 0
	}
	if d.player != v.player || decoder < baseDecoder {
		baseDecoder = 0
	}
	if reset || drops != base || decoder != baseDecoder {
		s.AddDrops(uint64(max(0, drops-base)), uint64(max(0, decoder-baseDecoder)), reset)
	}
	if d.player != v.player {
		d.seekID = 0
	}
	d.player, d.drops, d.decoderDrops = v.player, drops, decoder
	if d.seekID != 0 {
		d.seekFrame = d.seekFrame || frame.VideoFrame
		if d.seekFrame && v.state.CompletedMove >= d.seekID && !v.state.Seeking {
			if v.state.ControlError == "" {
				s.Observe(diagnostics.SeekPresent, time.Since(d.seekAt))
			}
			d.seekID = 0
		}
	}
	s.Observe(diagnostics.RecordFrame, time.Since(started))
}

func (v *Preview) drawDiagnostics() {
	d := &v.diagnostic
	if d.toggle {
		d.toggle = false
		if !v.diagnosticChordAssigned() && !v.shortcutInputBlocked() && !imgui.CurrentIO().WantTextInput() && v.picker == nil {
			d.open = !d.open
		}
	}
	if !d.open {
		return
	}
	imgui.SetNextWindowSizeV(imgui.Vec2{X: 490, Y: 530}, imgui.CondFirstUseEver)
	if imgui.BeginV("Diagnostics", &d.open, imgui.WindowFlagsNoDocking|imgui.WindowFlagsNoSavedSettings) {
		enabled := d.trace != nil
		if imgui.Checkbox("Record diagnostics", &enabled) {
			if enabled {
				v.startDiagnostics()
			} else {
				d.stop()
			}
		}
		imgui.SameLine()
		imgui.BeginDisabledV(d.session == nil || v.picker != nil || v.wantDialog)
		if imgui.Button("Export JSON…") {
			v.saveDiagnostics()
		}
		imgui.EndDisabled()
		if d.status != "" {
			imgui.TextWrapped(d.status)
		}
		if d.session != nil {
			if d.refresh.IsZero() || d.trace != nil && !time.Now().Before(d.refresh) {
				var buffer [diagnostics.Window]time.Duration
				for stage := diagnostics.WindowReady; stage <= diagnostics.ExportTotal; stage++ {
					stats := d.session.Summary(stage, &buffer)
					if stats.Retained == 0 {
						d.rows[stage] = [4]string{}
						continue
					}
					d.rows[stage] = [4]string{stage.String(), formatDiagnosticTime(stats.P50), formatDiagnosticTime(stats.P95), fmt.Sprint(stats.Total)}
				}
				counts := d.session.Counts()
				d.countLabel = fmt.Sprintf("mpv drops: %d video / %d decoder   •   %d resets", counts.VideoDrops, counts.DecoderDrops, counts.Resets)
				d.refresh = time.Now().Add(250 * time.Millisecond)
			}
			imgui.TextUnformatted(d.countLabel)
			if imgui.BeginTableV("Diagnostic stages", 4, imgui.TableFlagsRowBg|imgui.TableFlagsBordersInnerH, imgui.Vec2{}, 0) {
				for _, label := range [...]string{"Stage", "p50 (ms)", "p95 (ms)", "Samples"} {
					imgui.TableSetupColumn(label)
				}
				imgui.TableHeadersRow()
				for _, row := range d.rows {
					if row[0] == "" {
						continue
					}
					imgui.TableNextRow()
					for _, label := range row {
						imgui.TableNextColumn()
						imgui.TextUnformatted(label)
					}
				}
				imgui.EndTable()
			}
		}
	}
	imgui.End()
}

func (v *Preview) diagnosticChordAssigned() bool {
	chord := shortcuts.Chord{Key: "D", Ctrl: true, Shift: true}
	for action := shortcuts.Action(0); action < shortcuts.ActionCount; action++ {
		binding := v.shortcuts.bindings.For(action)
		if chord == binding.Primary || chord == binding.Alternate {
			return true
		}
	}
	return false
}

func formatDiagnosticTime(d time.Duration) string {
	return fmt.Sprintf("%.3f", float64(d)/float64(time.Millisecond))
}

type diagnosticSave struct {
	session *diagnostics.Recorder
	err     error
}

func (v *Preview) saveDiagnostics() {
	name := C.CString("diagnostics.json")
	defer C.free(unsafe.Pointer(name))
	save := &diagnosticSave{session: v.diagnostic.session}
	if !v.startPicker(&filePicker{native: C.picker_create_save(C.host_window_handle(), C.PICKER_DIAGNOSTICS, name), diagnostic: save}) {
		v.diagnostic.status = "Cannot open the diagnostics file picker."
	}
}

func (s *diagnosticSave) write(ctx context.Context, name string) error {
	path, err := exportfile.ResolveDestination(name, ".json")
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".iridium-diagnostics-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "  ")
	if err := errors.Join(encoder.Encode(s.session.Report()), file.Close()); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return exportfile.Publish(file.Name(), path)
}
