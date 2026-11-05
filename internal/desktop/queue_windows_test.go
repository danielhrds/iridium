//go:build native_smoke

package desktop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/domain"
	"video-editor/internal/exportqueue"
	"video-editor/internal/reencode"
)

func TestExportQueueNativeWorkflow(t *testing.T) {
	h := selectionHarness(t)
	v := h.v
	h.wait(func() bool { return !v.Source().Loading && v.Source().Error == "" })
	v.options.QueuePath = filepath.Join(t.TempDir(), "saved queue.json")
	m := v.ensureQueue()
	h.wait(func() bool { return m.Snapshot().Loaded })
	v.queue.visible = true
	h.after = func() { v.drawQueue() }
	v.setExportMode(domain.Reencode)
	v.encoding.initialize()
	v.encoding.fps = 60
	v.encoding.profile.Resolution = reencode.Resolution{Width: 320, Height: 180}
	v.encoding.profile.Speed = "veryfast"
	v.requestQueueEncode(true)
	if v.picker == nil || v.picker.queue == nil {
		t.Fatal("queue action did not open its save picker")
	}
	captured := v.picker.queue
	v.encoding.fps = 24
	v.encodeSettingsChanged()
	if captured.input.Request.Settings.FrameRate.Numerator != 60 {
		t.Fatal("settings changed inside the pending save dialog")
	}
	v.cancelPicker()
	h.wait(func() bool { v.pickFile(); return v.picker == nil })
	if m.Snapshot().Count != 0 {
		t.Fatal("cancelled save dialog enqueued a job")
	}
	firstPath := filepath.Join(t.TempDir(), "first.mp4")
	v.finishQueuePicker(captured, 1, firstPath, "")
	if m.Snapshot().Count != 1 || !strings.Contains(v.queue.details, "60/1") {
		t.Fatal("queue did not capture or inspect first settings")
	}
	firstInput, _ := m.CopyInput(1)
	secondSource := filepath.Join(t.TempDir(), "second source.mp4")
	if err := os.Link(v.Source().Path, secondSource); err != nil {
		t.Fatal(err)
	}
	v.Open(secondSource)
	h.wait(func() bool { return v.controlsAvailable() && !v.Source().Loading && v.Source().Path == secondSource })
	v.player.SetPaused(true)
	h.wait(func() bool { return v.state.Paused })
	v.requestQueueEncode(true)
	if v.picker == nil || v.picker.queue == nil {
		t.Fatal("second source could not be queued")
	}
	captured = v.picker.queue
	v.cancelPicker()
	h.wait(func() bool { v.pickFile(); return v.picker == nil })
	v.finishQueuePicker(captured, 1, filepath.Join(t.TempDir(), "second.mp4"), "")
	if input, _ := m.CopyInput(1); input.Request.Project.Assets[0].Path != firstInput.Request.Project.Assets[0].Path || input.Request.Settings.FrameRate.Numerator != 60 {
		t.Fatal("opening another video changed the first export")
	}
	if !m.Move(2, -1) || !m.Move(2, 1) {
		t.Fatal("pending order could not be edited")
	}
	before := h.draws
	m.Start()
	h.wait(func() bool { return m.Snapshot().RunningID != 0 })
	v.prepareEncode(true)
	if v.encoding.worker != nil && v.encoding.worker.Snapshot().Busy {
		t.Fatal("manual encoder competed with queue execution")
	}
	v.Open(firstInput.Request.Project.Assets[0].Path)
	h.waitFor(20*time.Second, func() bool { state := m.Snapshot(); return !state.Enabled && state.RunningID == 0 })
	for _, row := range m.Rows() {
		if row.State != exportqueue.Completed {
			t.Fatalf("queued export failed: %+v", row)
		}
	}
	if h.draws-before < 3 {
		t.Fatal("interface did not render during queue execution")
	}
	m.Close()
	select {
	case <-m.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("queue did not save and shut down")
	}
	restored := exportqueue.New(exportqueue.Options{Path: v.options.QueuePath})
	defer func() { restored.Close(); <-restored.Done() }()
	h.wait(func() bool { return restored.Snapshot().Loaded })
	if restored.Snapshot().Count != 2 || restored.Snapshot().Enabled || restored.Snapshot().StorageError != "" {
		t.Fatal("native queue was not restored stopped")
	}
}

func activateQueueControl(h *transportHarness, label string) {
	h.t.Helper()
	if !smokeFocus(true) {
		h.t.Fatal("cannot focus queue owner")
	}
	after := h.after
	var target imgui.ID
	h.after = func() {
		imgui.SetNextWindowFocus()
		imgui.Begin("Export queue")
		target = imgui.IDStr(label)
		imgui.SetKeyboardFocusHere()
		imgui.End()
		h.v.drawQueue()
	}
	h.step()
	h.after = after
	imgui.SetNavCursorVisible(true)
	for n := 0; n < 40 && imgui.CurrentContext().NavId() != target; n++ {
		selectionKey(h, imgui.KeyTab)
	}
	if imgui.CurrentContext().NavId() != target {
		h.t.Fatalf("queue control %q not focused: target %d, navigation %d in %q, selected %d, rows %+v", label, target, imgui.CurrentContext().NavId(), imgui.CurrentContext().NavWindow().Name(), h.v.queue.selected, h.v.queue.manager.Rows())
	}
	selectionKey(h, imgui.KeyEnter)
}

func TestExportQueueNativeCancelAndRetry(t *testing.T) {
	h := selectionHarness(t)
	v := h.v
	h.wait(func() bool { return !v.Source().Loading && v.Source().Error == "" })
	v.options.QueuePath = filepath.Join(t.TempDir(), "queue.json")
	m := v.ensureQueue()
	h.wait(func() bool { return m.Snapshot().Loaded })
	v.queue.visible = true
	h.after = func() { v.drawQueue() }
	v.setExportMode(domain.Reencode)
	v.encoding.initialize()
	v.encoding.fps = 60
	v.encoding.profile.Resolution = reencode.Resolution{Width: 1280, Height: 720}
	v.encoding.profile.Speed = "veryslow"
	request, err := v.encodeRequest(true)
	if err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(t.TempDir(), "retried.mp4")
	id, err := m.Add(exportqueue.Input{Request: request, Profile: v.encoding.profile, Destination: destination})
	if err != nil {
		t.Fatal(err)
	}
	v.selectQueueJob(id)
	activateQueueControl(h, "Cancel job")
	if rows := m.Rows(); rows[0].State != exportqueue.Cancelled {
		t.Fatal("pending cancel control failed:", rows)
	}
	activateQueueControl(h, "Retry job")
	id = v.queue.selected
	if rows := m.Rows(); rows[0].ID != id || rows[0].State != exportqueue.Pending || m.Snapshot().Enabled {
		t.Fatal("retry control did not queue a stopped attempt:", rows)
	}
	activateQueueControl(h, "Start queue")
	h.wait(func() bool { return m.Snapshot().RunningID == id })
	before := h.draws
	activateQueueControl(h, "Cancel job")
	h.wait(func() bool { s := m.Snapshot(); return s.RunningID == 0 && !s.Enabled })
	if rows := m.Rows(); rows[0].State != exportqueue.Cancelled {
		t.Fatal("running cancel control failed:", rows)
	}
	if _, err := os.Stat(destination); !os.IsNotExist(err) {
		t.Fatalf("native cancellation published output: %v", err)
	}
	activateQueueControl(h, "Retry job")
	activateQueueControl(h, "Start queue")
	h.waitFor(30*time.Second, func() bool { s := m.Snapshot(); return s.RunningID == 0 && !s.Enabled })
	if rows := m.Rows(); rows[0].State != exportqueue.Completed {
		t.Fatal("native retry failed:", rows)
	}
	if h.draws-before < 3 {
		t.Fatal("interface stopped rendering during cancellation/retry")
	}
}
