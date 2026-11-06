//go:build native_smoke

package desktop

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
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
	h.after = func() { drawJoinTestWindow(v) }
	activateJoinControl(h, "Precise / Re-encode", nil)
	if v.encoding.mode != domain.Reencode {
		t.Fatal("re-encode control did not change the export mode")
	}
	e := &v.encoding
	e.profile.Resolution = reencode.Resolution{Width: 320, Height: 180}
	e.profile.Speed = "fast"
	e.fps = 60
	v.encodeSettingsChanged()
	activateJoinControl(h, "Prepare selected range", nil)
	if e.worker == nil {
		t.Fatal("native prepare button did not submit re-encoding")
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
	v.Open(v.Source().Path)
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

	for _, draft := range []string{"invalid", "999:00:00.000", "2562048:00:00.000"} {
		selectionText(h, selectionOut, draft)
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

	selectionText(h, selectionOut, "00:00:03.500")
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
	h.after = func() { drawJoinTestWindow(v) }
	e := &v.encoding
	e.initialize()
	e.fps, e.limitSize = 60, true
	e.profile.Resolution = reencode.Resolution{Width: 1280, Height: 720}
	activateJoinControl(h, "Hybrid / Copy video + encode audio", nil)
	if e.mode != domain.Hybrid {
		t.Fatal("hybrid export control did not select its mode")
	}
	if _, err := v.encodeRequest(true); err == nil {
		t.Fatal("hybrid silently ignored FPS, resolution or size settings")
	}
	activateJoinControl(h, "Use Source video settings", nil)
	if e.fps != 0 || e.limitSize || !e.profile.Resolution.Source() {
		t.Fatal("Source settings were not applied")
	}
	activateJoinControl(h, "Prepare whole video", nil)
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
	h.after = func() { drawJoinTestWindow(v) }
	activateJoinControl(h, "Precise / Re-encode", nil)
	e := &v.encoding
	e.profile.CRF = -1
	e.fps = 30
	choose := func(label string, index int) {
		activateJoinControl(h, "##"+label, nil)
		selectionKey(h, imgui.KeyHome)
		for n := 0; n < index; n++ {
			selectionKey(h, imgui.KeyDownArrow)
		}
		selectionKey(h, imgui.KeyEnter)
	}
	choose("Rate control", 2)
	if !e.limitSize {
		t.Fatal("maximum-size rate control was not selected")
	}
	for index, expected := range []int64{20_000_000, 50_000_000, 200_000_000, 500_000_000} {
		choose("Maximum file size", index)
		request, err := v.encodeRequest(true)
		if err != nil || request.Settings.MaxBytes == nil || *request.Settings.MaxBytes != expected {
			t.Fatalf("preset %d: %+v, %v", index, request.Settings, err)
		}
	}
	choose("Maximum file size", 4)
	edit := func(text string) {
		activateJoinControl(h, "##Maximum MB", nil)
		imgui.CurrentIO().AddInputCharactersUTF8(text)
		h.step()
		processSelectionInput(h)
		selectionKey(h, imgui.KeyEnter)
		if e.customMaxMB != text {
			t.Fatalf("custom size input was not replaced: %q", e.customMaxMB)
		}
	}
	edit("0")
	if _, err := v.encodeRequest(true); err == nil {
		t.Fatal("zero maximum size was accepted")
	}
	edit("0.05")
	activateJoinControl(h, "Prepare selected range", nil)
	if e.worker == nil {
		t.Fatal("size-limit preparation was not submitted")
	}
	h.wait(func() bool { return !e.worker.Snapshot().Busy })
	state := e.worker.Snapshot()
	if state.Plan != nil || !strings.Contains(state.Error, "container reserve") {
		t.Fatalf("infeasible size limit was not explained: %+v", state)
	}
	edit("1.2345678")
	activateJoinControl(h, "Prepare all kept ranges", nil)
	h.wait(func() bool { return !e.worker.Snapshot().Busy })
	state = e.worker.Snapshot()
	if state.Error != "" || state.Plan == nil || state.Plan.Timeline().MaxBytes() != 1_234_567 || state.Plan.Profile().RateControl != reencode.AverageBitrate || state.Plan.Profile().VideoKbps <= 0 {
		t.Fatalf("custom size budget was not prepared: %+v", state)
	}
	if megabytesText(state.Plan.Timeline().MaxBytes()) != "1.234567" {
		t.Fatal("displayed maximum was rounded upward")
	}
	edit("2.5")
	if state := e.worker.Snapshot(); state.Plan != nil || state.Cancelled {
		t.Fatal("changed maximum retained a stale export or reported a job cancellation")
	}
	activateJoinControl(h, "Prepare all kept ranges", nil)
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
	choose("Rate control", 0)
	request, err := v.encodeRequest(true)
	if e.limitSize || request.Settings.MaxBytes != nil || err == nil || !strings.Contains(err.Error(), "CRF") {
		t.Fatal("manual quality settings were not restored independently")
	}
	activateJoinControl(h, "Lossless / Stream Copy", nil)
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
	focusCancel, scrollToBottom := false, false
	var cancelID imgui.ID
	var scrollY, scrollMax float32
	h.after = func() {
		imgui.SetNextWindowPos(imgui.Vec2{Y: 320})
		imgui.SetNextWindowSize(imgui.Vec2{X: 360, Y: 180})
		if focusCancel {
			imgui.SetNextWindowFocus()
		}
		imgui.BeginV("Stream copy", nil, imgui.WindowFlagsNoDecoration)
		cancelID = imgui.IDStr("Cancel export")
		if scrollToBottom {
			imgui.SetScrollYFloat(imgui.ScrollMaxY())
		}
		if focusCancel {
			imgui.SetKeyboardFocusHere()
		}
		v.DrawCutAnalysis()
		scrollY, scrollMax = imgui.ScrollY(), imgui.ScrollMaxY()
		imgui.End()
	}
	v.prepareEncode(true)
	h.wait(func() bool { return !e.worker.Snapshot().Busy })
	if state := e.worker.Snapshot(); state.Error != "" || state.Plan == nil {
		t.Fatalf("background export was not prepared: %+v", state)
	}
	scrollToBottom = true
	h.step()
	scrollToBottom = false
	h.step()
	if scrollY <= 0 {
		t.Fatal("settings fixture did not scroll")
	}
	directory := t.TempDir()
	output := filepath.Join(directory, "cancelled.mp4")
	v.startEncode(output)
	before := h.draws
	h.wait(func() bool {
		state := e.worker.Snapshot()
		return state.Exporting && strings.HasSuffix(state.Progress.Stage, "(pass 2/2)") && state.Progress.OutputTime > 0
	})
	if h.draws-before < 3 || scrollY != 0 || scrollMax != 0 {
		t.Fatalf("active progress was hidden or the UI stopped drawing: draws=%d, scroll=%v/%v", h.draws-before, scrollY, scrollMax)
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
	focusCancel = true
	h.step()
	h.step()
	if imgui.CurrentContext().NavId() != cancelID {
		t.Fatal("active export cancellation was not accessible")
	}
	focusCancel = false
	imgui.SetNavCursorVisible(true)
	selectionKey(h, imgui.KeyEnter)
	if state := e.worker.Snapshot(); !state.Cancelled {
		t.Fatalf("native Cancel did not receive keyboard activation: %+v", state)
	}
	h.wait(func() bool { return !e.worker.Snapshot().Busy })
	if state := e.worker.Snapshot(); !state.Cancelled || state.Error != "" || state.Result.Path != "" {
		t.Fatalf("UI cancellation did not stop re-encoding: %+v", state)
	}
	v.setExportMode(domain.StreamCopy)
	v.prepareTrim()
	if v.trim.worker != nil || v.trim.error == "" {
		t.Fatal("stream copy accepted the previous output resize")
	}
	e.profile.Resolution = reencode.Resolution{}
	v.visualChanged()
	v.prepareTrim()
	if v.trim.worker == nil {
		t.Fatalf("stream copy with Source resolution was not prepared: %s", v.trim.error)
	}
	h.wait(func() bool { return !v.trim.worker.Snapshot().Busy })
	if state := v.trim.worker.Snapshot(); state.Error != "" || state.Plan == nil {
		t.Fatalf("cancellation prevented a subsequent export: %+v", state)
	}
	copyOutput := filepath.Join(directory, "cancelled-copy.mp4")
	v.startTrim(copyOutput)
	focusCancel = true
	h.step()
	h.step()
	if imgui.CurrentContext().NavId() != cancelID {
		t.Fatal("stream-copy cancellation was not accessible")
	}
	focusCancel = false
	selectionKey(h, imgui.KeyEnter)
	h.wait(func() bool { return !v.trim.worker.Snapshot().Busy })
	if state := v.trim.worker.Snapshot(); !state.Cancelled || state.Error != "" || state.Result.Path != "" {
		t.Fatalf("UI cancellation did not stop stream copy: %+v", state)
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
