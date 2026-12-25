//go:build native_smoke

package desktop

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/exportfile"
	"video-editor/internal/probe"
	"video-editor/internal/reencode"
)

func TestReencodeNativeWorkflow(t *testing.T) {
	var worker *reencode.Worker
	t.Cleanup(func() {
		if worker == nil {
			return
		}
		select {
		case <-worker.Done():
		case <-time.After(time.Second):
			t.Error("encoder survived native shutdown")
		}
	})
	h := selectionHarness(t)
	v := h.v
	v.options.FFmpegPath = os.Getenv("VIDEO_EDITOR_FFMPEG_PATH")
	h.wait(func() bool { return !v.Source().Loading && v.Source().Error == "" })
	if err := v.segments.list.Add(0, time.Second, v.state.Duration); err != nil {
		t.Fatal(err)
	}
	if err := v.segments.list.Add(2*time.Second, 3*time.Second, v.state.Duration); err != nil {
		t.Fatal(err)
	}
	v.segments.selected = 0
	v.setExportMode(domain.Reencode)
	if v.encoding.mode != domain.Reencode {
		t.Fatal("re-encode mode was not selected")
	}
	e := &v.encoding
	e.initialize()
	e.profile.Resolution = reencode.Resolution{Width: 320, Height: 180}
	e.profile.Speed = "fast"
	e.fps = 60
	v.encodeSettingsChanged()
	v.prepareEncode(false)
	if e.worker == nil {
		t.Fatal("preparing the selected range did not submit re-encoding")
	}
	worker = e.worker
	before := h.draws
	h.wait(func() bool { return !worker.Snapshot().Busy })
	s := worker.Snapshot()
	if s.Error != "" || s.Plan == nil || h.draws-before < 2 {
		t.Fatalf("native planning failed: %+v, draws %d", s, h.draws-before)
	}
	if s.Plan.Profile().Resolution != (reencode.Resolution{Width: 320, Height: 180}) || s.Plan.Timeline().Cadence().FrameRate.Numerator != 60 {
		t.Fatal("prepared snapshot lost settings")
	}
	if err := v.segments.list.Update(0, 0, 1500*time.Millisecond, v.state.Duration); err != nil {
		t.Fatal(err)
	}
	h.step()
	if worker.Snapshot().Plan != nil {
		t.Fatal("edited ranges retained a stale plan")
	}
	v.prepareEncode(false)
	h.wait(func() bool { return !worker.Snapshot().Busy })
	v.requestEncodeSave()
	if v.picker == nil || v.picker.saveMode != domain.Reencode {
		t.Fatal("re-encode save picker did not capture its mode")
	}
	v.resetEncode()
	h.wait(func() bool { v.pickFile(); return v.picker == nil })
	if worker.Snapshot().Plan != nil {
		t.Fatal("cancelled picker retained a prepared export")
	}
	v.prepareEncode(true)
	h.wait(func() bool { return !worker.Snapshot().Busy })
	if s = worker.Snapshot(); s.Error != "" || s.Plan == nil {
		t.Fatalf("prepare all: %+v", s)
	}
	out := filepath.Join(t.TempDir(), "reencoded.mp4")
	v.startEncode(out)
	if !worker.Snapshot().Exporting {
		t.Fatal("re-encode did not start")
	}
	if err := v.segments.list.Update(0, 0, 2*time.Second, v.state.Duration); err != nil {
		t.Fatal(err)
	}
	before = h.draws
	h.wait(func() bool { return !worker.Snapshot().Busy })
	s = worker.Snapshot()
	if s.Error != "" || s.Result.Path != out || h.draws-before < 2 {
		t.Fatalf("native export failed: %+v, draws %d", s, h.draws-before)
	}
	metadata, err := probe.Read(context.Background(), v.options.FFprobePath, out)
	if err != nil {
		t.Fatal(err)
	}
	if metadata.Streams[0].Video.Width != 320 || metadata.Streams[0].Video.Height != 180 || s.Result.Duration != 2500*time.Millisecond {
		t.Fatalf("export snapshot changed while editing: %+v", s.Result)
	}
	e.profile.Resolution = reencode.Resolution{Width: 319, Height: 180}
	v.encodeSettingsChanged()
	v.prepareEncode(false)
	if !strings.Contains(e.error, "even values") || worker.Snapshot().Busy {
		t.Fatalf("invalid dimensions reached the worker: %s", e.error)
	}
	e.profile.Resolution = reencode.Resolution{}
	v.encodeSettingsChanged()
	v.prepareEncode(false)
	path := v.Source().Path
	v.Open(path)
	if v.exit.open == nil || v.exit.open.path != path {
		t.Fatal("source replacement did not ask to discard edited ranges")
	}
	v.openPending()
	h.wait(func() bool { return !worker.Snapshot().Busy })
	if worker.Snapshot().Plan != nil {
		t.Fatal("source replacement retained a stale software export")
	}
}

func TestSelectedEncodeRejectsInvalidTimecode(t *testing.T) {
	h := selectionHarness(t)
	v := h.v
	e := &v.encoding
	h.wait(func() bool { return !v.Source().Loading && v.Source().Error == "" })
	if err := v.segments.list.Add(2*time.Second, 4*time.Second, v.state.Duration); err != nil {
		t.Fatal(err)
	}
	v.loadSegment(0)
	v.prepareEncode(false)
	h.wait(func() bool { return e.worker != nil && !e.worker.Snapshot().Busy })
	prepared := e.worker.Snapshot()
	if prepared.Plan == nil || prepared.Error != "" {
		t.Fatalf("prepare original range: %+v", prepared)
	}
	original := v.selection.rangeValue.interval
	revision := v.segments.list.Revision()
	out := filepath.Join(t.TempDir(), "selected.mp4")
	// Mirrors typing into the Out field and pressing Enter.
	enterOut := func(text string) {
		v.selection.text[selectionOut-1], v.selection.dirty[selectionOut-1] = text, true
		v.commitSelection(selectionOut)
	}

	for _, draft := range []string{"invalid", "999:00:00.000", "2562048:00:00.000"} {
		enterOut(draft)
		if v.selection.errors[1] == "" || v.selection.rangeValue.interval != original ||
			v.segments.list.Revision() != revision || v.segments.list.Ranges()[0] != original {
			t.Fatalf("invalid Out %q changed the accepted range or lost its error", draft)
		}
		v.prepareEncode(false)
		if state := e.worker.Snapshot(); state.Busy || state.Plan != prepared.Plan || !strings.Contains(e.error, "timecode") {
			t.Fatalf("preparation used the previous range for %q: %+v, %q", draft, state, e.error)
		}
		v.requestEncodeSave()
		if v.picker != nil {
			t.Fatalf("invalid Out %q opened the save picker", draft)
		}
		v.requestQueueEncode(false)
		if v.picker != nil || !strings.Contains(v.queue.error, "timecode") {
			t.Fatalf("queue accepted invalid Out %q: %q", draft, v.queue.error)
		}
		v.submitVideoSave(&filePicker{saveMode: domain.Reencode}, exportfile.Target{Path: out})
		if e.worker.Snapshot().Busy || !strings.Contains(e.error, "timecode") {
			t.Fatalf("destination confirmation accepted invalid Out %q: %q", draft, e.error)
		}
		if _, err := os.Stat(out); !os.IsNotExist(err) {
			t.Fatalf("invalid Out %q left a destination: %v", draft, err)
		}
	}
	if request, err := v.encodeRequest(true); err != nil || len(request.Project.Clips) != 1 || request.Project.Clips[0].Range != original {
		t.Fatalf("timeline export should still use its committed edit: %+v, %v", request.Project.Clips, err)
	}

	enterOut("00:00:03.500")
	corrected := domain.TimeRange{Start: selectionTimestamp(2 * time.Second), End: selectionTimestamp(3500 * time.Millisecond)}
	if v.selection.errors != [2]string{} || v.segments.list.Ranges()[0] != corrected {
		t.Fatal("corrected Out did not update the kept range")
	}
	v.requestEncodeSave()
	if v.picker != nil || e.worker.Snapshot().Plan != nil {
		t.Fatal("the corrected edit retained a stale export plan")
	}
	v.prepareEncode(false)
	h.wait(func() bool { return !e.worker.Snapshot().Busy })
	state := e.worker.Snapshot()
	if state.Plan == nil || state.Error != "" || state.Plan.Timeline().Segments()[0].RequestedRange != corrected {
		t.Fatalf("retry did not prepare the corrected range: %+v", state)
	}
	v.submitVideoSave(&filePicker{saveMode: domain.Reencode}, exportfile.Target{Path: out})
	h.wait(func() bool { return !e.worker.Snapshot().Busy })
	state = e.worker.Snapshot()
	if state.Error != "" || state.Result.Path != out || state.Result.Duration != 1500*time.Millisecond {
		t.Fatalf("corrected range did not export: %+v", state)
	}
}

func TestHybridNativeWorkflow(t *testing.T) {
	h := selectionHarness(t)
	v := h.v
	v.options.FFmpegPath = os.Getenv("VIDEO_EDITOR_FFMPEG_PATH")
	h.wait(func() bool { return !v.Source().Loading && v.Source().Error == "" })
	e := &v.encoding
	e.initialize()
	e.fps, e.limitSize = 60, true
	e.profile.Resolution = reencode.Resolution{Width: 1280, Height: 720}
	v.setExportMode(domain.Hybrid)
	if e.mode != domain.Hybrid {
		t.Fatal("hybrid mode was not selected")
	}
	// Precise output settings neither block Hybrid and Lossless nor read as image edits; Hybrid
	// copies the source video and the Precise choices stay saved for the next Precise export.
	if v.imageEditsActive() {
		t.Fatal("a Precise output resolution counted as crop, rotate or flip")
	}
	if blocked, reason := v.hybridModeBlocked(); blocked {
		t.Fatalf("Precise settings blocked Hybrid: %s", reason)
	}
	if blocked, reason := v.losslessCopyBlocked(true); blocked {
		t.Fatalf("Precise settings blocked Lossless: %s", reason)
	}
	request, err := v.encodeRequest(true)
	if err != nil {
		t.Fatal(err)
	}
	if request.Settings.FrameRate != nil || request.Settings.MaxBytes != nil || !v.exportProfile().Resolution.Source() {
		t.Fatalf("Hybrid received Precise output settings: %+v", request.Settings)
	}
	if e.fps != 60 || !e.limitSize || e.profile.Resolution.Width != 1280 {
		t.Fatal("Hybrid discarded the saved Precise settings")
	}
	v.prepareEncode(false)
	h.wait(func() bool { return e.worker != nil && !e.worker.Snapshot().Busy })
	state := e.worker.Snapshot()
	if state.Error != "" || state.Plan == nil || state.Plan.Timeline().Mode() != domain.Hybrid {
		t.Fatalf("native hybrid preparation: %+v", state)
	}
	v.requestEncodeSave()
	if v.picker == nil || v.picker.saveMode != domain.Hybrid {
		t.Fatal("hybrid save picker lost its mode")
	}
	v.resetEncode()
	h.wait(func() bool { v.pickFile(); return v.picker == nil })
	v.prepareEncode(true)
	h.wait(func() bool { return !e.worker.Snapshot().Busy })
	out := filepath.Join(t.TempDir(), "hybrid.mp4")
	v.startEncode(out)
	before := h.draws
	h.wait(func() bool { return !e.worker.Snapshot().Busy })
	state = e.worker.Snapshot()
	if state.Error != "" || state.Result.Path != out || h.draws-before < 2 {
		t.Fatalf("native hybrid export: %+v", state)
	}
}

func TestSizeLimitNativeWorkflow(t *testing.T) {
	h := selectionHarness(t)
	v := h.v
	v.options.FFmpegPath = os.Getenv("VIDEO_EDITOR_FFMPEG_PATH")
	h.wait(func() bool { return !v.Source().Loading && v.Source().Error == "" })
	for _, bounds := range [][2]time.Duration{{0, time.Second}, {2 * time.Second, 3 * time.Second}} {
		if err := v.segments.list.Add(bounds[0], bounds[1], v.state.Duration); err != nil {
			t.Fatal(err)
		}
	}
	v.segments.selected = 0
	v.setExportMode(domain.Reencode)
	e := &v.encoding
	e.initialize()
	e.profile.CRF = -1
	e.fps = 30
	// Mirrors the size controls: they only set these fields and report a settings change.
	setSize := func(presetMB int, custom string) {
		e.limitSize, e.customSizeLimit = true, custom != ""
		if custom == "" {
			e.sizePresetMB = presetMB
		} else {
			e.customMaxMB = custom
		}
		v.encodeSettingsChanged()
	}
	for _, megabytes := range []int{20, 50, 200, 500} {
		setSize(megabytes, "")
		request, err := v.encodeRequest(true)
		if err != nil || request.Settings.MaxBytes == nil || *request.Settings.MaxBytes != int64(megabytes)*1_000_000 {
			t.Fatalf("preset %d MB: %+v, %v", megabytes, request.Settings, err)
		}
	}
	setSize(0, "0")
	if _, err := v.encodeRequest(true); err == nil {
		t.Fatal("zero maximum size was accepted")
	}
	setSize(0, "0.05")
	v.prepareEncode(false)
	if e.worker == nil {
		t.Fatal("size-limit preparation was not submitted")
	}
	h.wait(func() bool { return !e.worker.Snapshot().Busy })
	state := e.worker.Snapshot()
	if state.Plan != nil || !strings.Contains(state.Error, "container reserve") {
		t.Fatalf("infeasible size limit was not explained: %+v", state)
	}
	setSize(0, "1.2345678")
	v.prepareEncode(true)
	h.wait(func() bool { return !e.worker.Snapshot().Busy })
	state = e.worker.Snapshot()
	if state.Error != "" || state.Plan == nil || state.Plan.Timeline().MaxBytes() != 1_234_567 || state.Plan.Profile().RateControl != reencode.AverageBitrate || state.Plan.Profile().VideoKbps <= 0 {
		t.Fatalf("custom size budget was not prepared: %+v", state)
	}
	if megabytesText(state.Plan.Timeline().MaxBytes()) != "1.234567" {
		t.Fatal("displayed maximum was rounded upward")
	}
	setSize(0, "2.5")
	if state := e.worker.Snapshot(); state.Plan != nil || state.Cancelled {
		t.Fatal("changed maximum retained a stale export or reported a job cancellation")
	}
	v.prepareEncode(true)
	h.wait(func() bool { return !e.worker.Snapshot().Busy })
	prepared := e.worker.Snapshot().Plan
	if prepared == nil {
		t.Fatal(e.worker.Snapshot().Error)
	}
	output := filepath.Join(t.TempDir(), "size-limited.mp4")
	v.startEncode(output)
	if !e.worker.Snapshot().Exporting {
		t.Fatal("size-limited export did not start")
	}
	e.customMaxMB = "4.5"
	v.encodeSettingsChanged()
	h.wait(func() bool { return !e.worker.Snapshot().Busy })
	state = e.worker.Snapshot()
	if state.Error != "" || state.Result.Path != output || state.Result.Bytes <= 0 || state.Result.Bytes > 2_500_000 || state.Result.Duration != 2*time.Second || prepared.Timeline().MaxBytes() != 2_500_000 {
		t.Fatalf("size-limited export lost its snapshot: %+v", state)
	}
	e.limitSize, e.profile.RateControl = false, reencode.Quality
	v.encodeSettingsChanged()
	request, err := v.encodeRequest(true)
	if request.Settings.MaxBytes != nil || err == nil || !strings.Contains(err.Error(), "CRF") {
		t.Fatal("manual quality settings were not restored independently")
	}
	v.setExportMode(domain.StreamCopy)
	lossless, _ := v.cutRequest()
	if lossless.Settings.MaxBytes != nil || lossless.Settings.FrameRate != nil {
		t.Fatal("stream copy inherited size/FPS conversion settings")
	}
}

func TestBackgroundExportProgressAndCancellation(t *testing.T) {
	h := selectionHarness(t)
	v := h.v
	v.options.FFmpegPath = os.Getenv("VIDEO_EDITOR_FFMPEG_PATH")
	h.wait(func() bool { return !v.Source().Loading && v.Source().Error == "" })
	v.setExportMode(domain.Reencode)
	e := &v.encoding
	e.initialize()
	e.limitSize, e.sizePresetMB, e.fps = true, 20, 120
	e.profile.Speed = "veryslow"
	e.profile.Resolution = reencode.Resolution{Width: 1280, Height: 720}
	v.prepareEncode(true)
	h.wait(func() bool { return !e.worker.Snapshot().Busy })
	if state := e.worker.Snapshot(); state.Error != "" || state.Plan == nil {
		t.Fatalf("background export was not prepared: %+v", state)
	}
	directory := t.TempDir()
	output := filepath.Join(directory, "cancelled.mp4")
	v.startEncode(output)
	before := h.draws
	// Reaching the second veryslow pass depends on how busy the CPU is.
	h.waitFor(20*time.Second, func() bool {
		state := e.worker.Snapshot()
		return state.Exporting && strings.HasSuffix(state.Progress.Stage, "(pass 2/2)") && state.Progress.OutputTime > 0
	})
	if h.draws-before < 3 {
		t.Fatalf("the UI stopped drawing during the export: draws=%d", h.draws-before)
	}
	v.prepareTrim()
	v.prepareEncode(false)
	v.setExportMode(domain.StreamCopy)
	other := filepath.Join(directory, "concurrent.mp4")
	v.startEncode(other)
	if v.trim.worker != nil || e.mode != domain.Reencode || !e.worker.Snapshot().Exporting {
		t.Fatal("an active export allowed concurrent work or a mode change")
	}
	h.move(v.Seek(2*time.Second), v.frames)
	e.worker.Cancel()
	h.wait(func() bool { return !e.worker.Snapshot().Busy })
	if state := e.worker.Snapshot(); !state.Cancelled || state.Error != "" || state.Result.Path != "" {
		t.Fatalf("cancellation did not stop re-encoding: %+v", state)
	}
	// The Precise output resize does not apply to stream copy: the copy is prepared and the
	// resize stays saved for the next Precise export.
	v.setExportMode(domain.StreamCopy)
	v.prepareTrim()
	if v.trim.worker == nil {
		t.Fatalf("a saved Precise resize blocked stream copy: %s", v.trim.error)
	}
	if e.profile.Resolution.Source() {
		t.Fatal("stream copy discarded the saved Precise resize")
	}
	h.wait(func() bool { return !v.trim.worker.Snapshot().Busy })
	if state := v.trim.worker.Snapshot(); state.Error != "" || state.Plan == nil {
		t.Fatalf("cancellation prevented a subsequent export: %+v", state)
	}
	copyOutput := filepath.Join(directory, "cancelled-copy.mp4")
	v.startTrim(copyOutput)
	v.trim.worker.Cancel()
	h.wait(func() bool { return !v.trim.worker.Snapshot().Busy })
	if state := v.trim.worker.Snapshot(); !state.Cancelled || state.Error != "" || state.Result.Path != "" {
		t.Fatalf("cancellation did not stop stream copy: %+v", state)
	}
	for _, path := range []string{output, other, copyOutput} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("cancelled or refused export published %s: %v", path, err)
		}
	}
	if files, err := filepath.Glob(filepath.Join(directory, "video-editor-*")); err != nil || len(files) != 0 {
		t.Fatalf("cancelled jobs retained temporary files: %v, %v", files, err)
	}
}
