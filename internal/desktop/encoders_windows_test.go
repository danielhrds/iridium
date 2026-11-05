//go:build native_smoke

package desktop

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/domain"
	"video-editor/internal/encodercaps"
	"video-editor/internal/exportqueue"
	"video-editor/internal/reencode"
)

func TestHardwareEncodeNativeWorkflow(t *testing.T) {
	h := selectionHarness(t)
	v := h.v
	h.wait(func() bool { return !v.Source().Loading && v.Source().Error == "" })
	v.checkEncoders(false)
	h.waitFor(20*time.Second, func() bool { return !v.encoders.worker.Status().Running })
	v.encoders.sync()
	var hardware string
	for _, encoder := range v.encoders.available {
		if encoder.Hardware {
			hardware = encoder.Name
			break
		}
	}
	if hardware == "" {
		t.Skip("no compatible GPU encoder")
	}
	h.after = func() { drawJoinTestWindow(v) }
	activateJoinControl(h, "Precise / Re-encode", nil)
	activateJoinControl(h, "##Video encoder", nil)
	selectionKey(h, imgui.KeyHome)
	selectionKey(h, imgui.KeyDownArrow)
	selectionKey(h, imgui.KeyDownArrow)
	selectionKey(h, imgui.KeyEnter)
	e := &v.encoding
	if e.profile.VideoEncoder != hardware || e.profile.RateControl != reencode.AverageBitrate || e.profile.Speed != "balanced" {
		t.Fatalf("GPU selection was not applied: %+v", e.profile)
	}
	e.profile.Resolution = reencode.Resolution{Width: 640, Height: 360}
	e.fps = 30
	v.encodeSettingsChanged()
	activateJoinControl(h, "Prepare whole video", nil)
	h.wait(func() bool { return e.worker != nil && !e.worker.Snapshot().Busy })
	if s := e.worker.Snapshot(); s.Error != "" || s.Plan == nil || s.Plan.Profile().VideoEncoder != hardware {
		t.Fatalf("native GPU preparation: %+v", s)
	}
	path := filepath.Join(t.TempDir(), "gpu.mp4")
	v.startEncode(path)
	before := h.draws
	h.waitFor(20*time.Second, func() bool { return !e.worker.Snapshot().Busy })
	if s := e.worker.Snapshot(); s.Error != "" || s.Result.Path != path || h.draws-before < 2 {
		t.Fatalf("native GPU export: %+v", s)
	}
	v.options.QueuePath = filepath.Join(t.TempDir(), "queue.json")
	m := v.ensureQueue()
	h.wait(func() bool { return m.Snapshot().Loaded })
	activateJoinControl(h, "##Rate control", nil)
	selectionKey(h, imgui.KeyHome)
	selectionKey(h, imgui.KeyEnter)
	if e.profile.RateControl != reencode.ConstantQP {
		t.Fatal("GPU Constant QP control was not applied")
	}
	v.requestQueueEncode(true)
	if v.picker == nil || v.picker.queue == nil {
		t.Fatal("GPU queue save dialog did not open")
	}
	captured := v.picker.queue
	v.cancelPicker()
	h.wait(func() bool { v.pickFile(); return v.picker == nil })
	v.finishQueuePicker(captured, 1, filepath.Join(t.TempDir(), "queued.mp4"), "")
	e.selectEncoder("libx264")
	v.encodeSettingsChanged()
	if input, _ := m.CopyInput(1); input.Profile.VideoEncoder != hardware || input.Profile.Speed != "balanced" || input.Profile.RateControl != reencode.ConstantQP || input.Profile.Quantizer != 23 {
		t.Fatal("queued GPU settings changed with current settings")
	}
	m.Start()
	h.waitFor(20*time.Second, func() bool { return !m.Snapshot().Enabled && m.Snapshot().RunningID == 0 })
	if rows := m.Rows(); len(rows) != 1 || rows[0].State != exportqueue.Completed {
		t.Fatalf("native queued GPU export: %+v", rows)
	}
	m.Close()
	select {
	case <-m.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("GPU queue was not saved")
	}
	restored := exportqueue.New(exportqueue.Options{Path: v.options.QueuePath})
	defer func() { restored.Close(); <-restored.Done() }()
	h.wait(func() bool { return restored.Snapshot().Loaded })
	if input, ok := restored.CopyInput(1); !ok || input.Profile.VideoEncoder != hardware || input.Profile.RateControl != reencode.ConstantQP || input.Profile.Quantizer != 23 {
		t.Fatal("saved GPU queue lost encoder settings")
	}
	e.selectEncoder(hardware)
	e.limitSize = true
	if _, err := v.encodeRequest(true); err == nil {
		t.Fatal("GPU maximum size silently accepted")
	}
	e.limitSize = false
	v.setExportMode(domain.Hybrid)
	e.fps = 0
	e.profile.Resolution = reencode.Resolution{}
	if _, err := v.encodeRequest(true); err != nil {
		t.Fatalf("inactive GPU blocked hybrid: %v", err)
	}
	v.setExportMode(domain.Reencode)
	v.checkEncoders(true)
	if _, err := v.encodeRequest(true); err == nil {
		t.Fatal("stale encoder report remained eligible during recheck")
	}
	v.encoders.worker.Cancel()
}

func TestEncoderSupportNativeWorkflow(t *testing.T) {
	var worker *encodercaps.Worker
	t.Cleanup(func() {
		if worker != nil {
			select {
			case <-worker.Done():
			case <-time.After(time.Second):
				t.Error("encoder check survived native shutdown")
			}
		}
	})
	h := selectionHarness(t)
	v := h.v
	h.after = func() { drawJoinTestWindow(v) }
	h.step()
	if v.encoders.worker != nil {
		t.Fatal("encoder probing started without a request")
	}
	activateJoinControl(h, "Encoder support", nil)
	activateJoinControl(h, "Check encoders", nil)
	worker = v.encoders.worker
	if worker == nil {
		t.Fatal("check control did not start the background worker")
	}
	before := h.draws
	h.waitFor(20*time.Second, func() bool { return !worker.Status().Running })
	state := worker.Status()
	if !state.Ready || state.Error != "" || h.draws-before < 2 {
		t.Fatalf("native detection failed or blocked rendering: %+v", state)
	}
	if len(v.encoders.rows) == 0 || v.encoders.revision != state.Revision {
		t.Fatal("completed report did not reach the UI")
	}
	if worker.Check(false) {
		t.Fatal("cached check was repeated")
	}
	revision := state.Revision
	path := v.Source().Path
	v.Open(path)
	h.wait(func() bool { return v.controlsAvailable() && !v.Source().Loading })
	if state := worker.Status(); !state.Ready || state.Revision != revision {
		t.Fatal("opening media discarded the encoder cache")
	}
	activateJoinControl(h, "Check again", nil)
	activateJoinControl(h, "Cancel encoder check", nil)
	h.wait(func() bool { return !worker.Status().Running })
	if worker.Status().Ready || worker.Status().Error == "" {
		t.Fatal("cancelled check published an incomplete report")
	}
	v.checkEncoders(false)
}
