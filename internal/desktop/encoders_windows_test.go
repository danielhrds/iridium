//go:build native_smoke

package desktop

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/encodercaps"
	"video-editor/internal/exportqueue"
	"video-editor/internal/reencode"
	"video-editor/internal/testmedia/require"
)

func TestSizeLimitEncoderNativeWorkflow(t *testing.T) {
	for _, test := range []struct {
		gpu, cpu string
		reopen   bool
	}{
		{"h264_amf", "libx264", false}, {"hevc_nvenc", "libx265", false},
		{"av1_amf", "libx264", true}, {"av1_nvenc", "libx265", false},
	} {
		t.Run(test.gpu+"/"+test.cpu, func(t *testing.T) {
			h := selectionHarness(t)
			v := h.v
			v.setExportMode(domain.Reencode)
			e := &v.encoding
			e.initialize()
			e.selectEncoder(test.gpu)
			e.profile.Resolution = reencode.Resolution{Width: 320, Height: 180}
			e.profile.AudioKbps = 128
			e.fps = 30
			e.customSizeLimit, e.customMaxMB = true, "0.5"
			v.cuts.format = domain.MKV
			v.crop.turns, v.crop.flipH = 1, true
			e.setRateControl(true, e.profile.RateControl)
			v.encodeSettingsChanged()
			if !e.limitSize || e.profile.VideoEncoder != test.gpu {
				t.Fatal("selecting maximum size silently changed the encoder")
			}
			if test.reopen {
				path := filepath.Join(t.TempDir(), "gpu size limit.veproj")
				profile := e.profile
				v.saveProject(path)
				h.wait(func() bool { return v.project.task == nil })
				if v.project.path != path {
					t.Fatalf("save: %s", v.project.status)
				}
				v.openProject(path, "", nil)
				h.wait(func() bool { return v.project.task == nil && v.controlsAvailable() && !v.Source().Loading })
				if e.profile != profile || !e.limitSize || e.customMaxMB != "0.5" {
					t.Fatalf("project silently changed size-limit settings: %s", v.project.status)
				}
			}
			before, err := v.encodeRequest(true)
			if !errors.Is(err, reencode.ErrSizeLimitEncoder) {
				t.Fatalf("GPU size-limit guidance hidden by detection: %v", err)
			}
			v.prepareEncode(true)
			v.requestQueueEncode(true)
			if e.worker != nil || v.picker != nil || v.queue.manager != nil {
				t.Fatal("incompatible export started background work or a save dialog")
			}
			cpu := reencode.Profile{VideoEncoder: test.cpu}
			e.selectEncoder(cpu.VideoEncoder)
			v.encodeSettingsChanged()
			after, err := v.encodeRequest(true)
			if err != nil {
				t.Fatal(err)
			}
			if e.profile.VideoEncoder != test.cpu || !reflect.DeepEqual(before, after) || e.profile.AudioKbps != 128 || e.profile.Resolution != (reencode.Resolution{Width: 320, Height: 180}) {
				t.Fatal("explicit CPU selection lost export settings or edits")
			}
			v.prepareEncode(true)
			h.wait(func() bool { return e.worker != nil && !e.worker.Snapshot().Busy })
			if s := e.worker.Snapshot(); s.Error != "" || s.Plan == nil || s.Plan.Profile().VideoEncoder != test.cpu || s.Plan.Timeline().MaxBytes() != 500_000 {
				t.Fatalf("size-limited CPU prepare: %+v", s)
			}
			dir := t.TempDir()
			path := filepath.Join(dir, "direct.mkv")
			v.startEncode(path)
			h.waitFor(20*time.Second, func() bool { return !e.worker.Snapshot().Busy })
			if s := e.worker.Snapshot(); s.Error != "" || s.Result.Path != path || s.Result.Bytes <= 0 || s.Result.Bytes > 500_000 {
				t.Fatalf("direct size-controlled export: %+v", s)
			}
			v.options.QueuePath = filepath.Join(dir, "queue.json")
			m := v.ensureQueue()
			h.wait(func() bool { return m.Snapshot().Loaded })
			v.requestQueueEncode(true)
			if v.picker == nil || v.picker.queue == nil {
				t.Fatal("size-controlled queue save dialog did not open")
			}
			captured := v.picker.queue
			v.cancelPicker()
			h.wait(func() bool { v.pickFile(); return v.picker == nil })
			path = filepath.Join(dir, "queued.mkv")
			v.finishQueuePicker(captured, 1, path, "")
			e.selectEncoder(test.gpu)
			v.encodeSettingsChanged()
			if input, ok := m.CopyInput(1); !ok || input.Profile.VideoEncoder != test.cpu || *input.Request.Settings.MaxBytes != 500_000 {
				t.Fatal("editing the current encoder changed the queued CPU export")
			}
			m.Start()
			h.waitFor(20*time.Second, func() bool { return !m.Snapshot().Enabled && m.Snapshot().RunningID == 0 })
			if rows := m.Rows(); len(rows) != 1 || rows[0].State != exportqueue.Completed {
				t.Fatalf("queued size-controlled export: %+v", rows)
			}
			if info, err := os.Stat(path); err != nil || info.Size() <= 0 || info.Size() > 500_000 {
				t.Fatalf("queued maximum byte count: %v; %v", info, err)
			}
		})
	}
}

func TestHardwareEncodeNativeWorkflow(t *testing.T) {
	require.AllowMissing(t)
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
	v.setExportMode(domain.Reencode)
	e := &v.encoding
	e.initialize()
	e.selectEncoder(hardware)
	v.encodeSettingsChanged()
	if e.profile.VideoEncoder != hardware || e.profile.RateControl != reencode.AverageBitrate || e.profile.Speed != "balanced" {
		t.Fatalf("GPU selection was not applied: %+v", e.profile)
	}
	e.profile.Resolution = reencode.Resolution{Width: 640, Height: 360}
	e.fps = 30
	v.encodeSettingsChanged()
	v.prepareEncode(false)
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
	e.setRateControl(false, reencode.Quality)
	v.encodeSettingsChanged()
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

func TestAMFAV1PresetsNativeWorkflow(t *testing.T) {
	require.AllowMissing(t)
	h := selectionHarness(t)
	v := h.v
	v.checkEncoders(false)
	h.waitFor(20*time.Second, func() bool { return !v.encoders.worker.Status().Running })
	if !v.encoders.supports("av1_amf") {
		t.Skip("AV1 AMF encoder unavailable")
	}
	v.setExportMode(domain.Reencode)
	e := &v.encoding
	e.initialize()
	if e.profile.VideoEncoder != "libx264" || e.profile.Speed != "medium" {
		t.Fatalf("default encoder changed: %+v", e.profile)
	}
	e.profile.Resolution = reencode.Resolution{Width: 640, Height: 360}
	e.profile.AudioKbps = 128
	v.cuts.format = domain.MP4
	for _, preset := range amfAV1Presets {
		t.Run(preset.speed, func(t *testing.T) {
			e.applyAMFAV1Preset(preset)
			v.encodeSettingsChanged()
			if !preset.matches(e.profile) || e.profile.Name != preset.name || e.profile.AudioKbps != 128 ||
				e.profile.Resolution != (reencode.Resolution{Width: 640, Height: 360}) || e.fps != 0 || e.limitSize {
				t.Fatalf("applying the preset lost export settings: %+v", v.exportPreferences())
			}
			saved := v.exportPreferences()
			e.selectEncoder("libx264")
			v.applyExportPreferences(saved)
			v.prepareEncode(true)
			h.wait(func() bool { return e.worker != nil && !e.worker.Snapshot().Busy })
			if s := e.worker.Snapshot(); s.Error != "" || s.Plan == nil || s.Plan.Profile() != saved.Profile || s.Plan.Timeline().Cadence() != nil {
				t.Fatalf("prepare AV1 preset with source cadence: %+v", s)
			}
			path := filepath.Join(t.TempDir(), "av1.mp4")
			v.startEncode(path)
			h.waitFor(20*time.Second, func() bool { return !e.worker.Snapshot().Busy })
			if s := e.worker.Snapshot(); s.Error != "" || s.Result.Path != path {
				t.Fatalf("export AV1 preset: %+v", s)
			}
		})
	}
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
	h.step()
	if v.encoders.worker != nil {
		t.Fatal("encoder probing started without a request")
	}
	v.checkEncoders(false)
	worker = v.encoders.worker
	if worker == nil {
		t.Fatal("the encoder check did not start the background worker")
	}
	before := h.draws
	h.waitFor(20*time.Second, func() bool { return !worker.Status().Running })
	state := worker.Status()
	if !state.Ready || state.Error != "" || h.draws-before < 2 {
		t.Fatalf("native detection failed or blocked rendering: %+v", state)
	}
	v.encoders.sync()
	if len(v.encoders.rows) == 0 || v.encoders.revision != state.Revision {
		t.Fatal("completed report did not reach the encoder list")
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
	v.checkEncoders(true)
	worker.Cancel()
	h.wait(func() bool { return !worker.Status().Running })
	if worker.Status().Ready || worker.Status().Error == "" {
		t.Fatal("cancelled check published an incomplete report")
	}
	v.checkEncoders(false)
}
