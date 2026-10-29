//go:build native_smoke

package desktop

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/ffmpeg"
)

func TestWholeSourceSelectionUsesProbedDuration(t *testing.T) {
	executable := os.Getenv("VIDEO_EDITOR_FFMPEG_PATH")
	if executable == "" {
		t.Skip("set VIDEO_EDITOR_FFMPEG_PATH")
	}
	workspace, err := ffmpeg.NewWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := workspace.Close(); err != nil {
			t.Error(err)
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	fixture, err := workspace.Run(ctx, ffmpeg.Request{Executable: executable, Arguments: []string{"-f", "lavfi", "-i", "color=size=96x64:rate=60", "-frames:v", "17", "-c:v", "libx264", "-threads", "1", "-bf", "0", "-movie_timescale", "1000000", "-f", "mp4"}, OutputName: "fractional.mp4"})
	if err != nil {
		t.Fatal(err)
	}
	h := newTransportHarness(t, fixture.OutputPath)
	v := h.v
	h.wait(func() bool { return v.controlsAvailable() && v.selection.rangeValue.ready() })
	v.player.SetPaused(true)
	h.wait(func() bool { return v.state.Paused })
	duration := v.Source().Metadata.Duration
	if duration == nil || v.state.Duration <= *duration {
		t.Fatalf("fixture did not expose the player/probe duration difference: player=%s, probe=%v", v.state.Duration, duration)
	}
	if v.selection.rangeValue.end() != *duration {
		t.Fatal("initial selection did not use the probed duration")
	}
	v.options.FFmpegPath = executable
	v.segments.selected = -1
	if err := v.setSelection(0, *duration/2); err != nil {
		t.Fatal(err)
	}
	v.encoding.initialize()
	v.encoding.limitSize, v.encoding.sizePresetMB = true, 20
	for _, all := range []bool{false, true} {
		request, err := v.encodeRequest(all)
		if err != nil || len(request.Project.Clips) != 1 || request.Project.Clips[0].Range.End != selectionTimestamp(*duration) {
			t.Fatalf("empty list did not resolve to the whole source: %+v, %v", request.Project, err)
		}
	}
	request, available := v.cutRequest()
	if !available || !request.WholeSource || len(request.Ranges) != 0 {
		t.Fatalf("whole-source stream copy was unavailable: %+v", request)
	}
	h.after = func() { drawJoinTestWindow(v) }
	activateJoinControl(h, "Prepare whole video", nil)
	if v.trim.worker == nil {
		t.Fatal("whole-source stream copy was not submitted")
	}
	h.wait(func() bool { return !v.trim.worker.Snapshot().Busy })
	copyState := v.trim.worker.Snapshot()
	if copyState.Error != "" || copyState.Plan == nil {
		t.Fatalf("whole-source stream copy was not prepared: %+v", copyState)
	}
	if start, end := copyState.Plan.Requested(); start != 0 || end != v.state.Duration {
		t.Fatalf("whole-source stream copy changed its range: %s..%s", start, end)
	}
	activateJoinControl(h, "Precise / Re-encode", nil)
	activateJoinControl(h, "Prepare whole video", nil)
	if v.encoding.worker == nil {
		t.Fatal("whole-source re-encoding was not submitted")
	}
	h.wait(func() bool { return !v.encoding.worker.Snapshot().Busy })
	encoded := v.encoding.worker.Snapshot()
	if encoded.Error != "" || encoded.Plan == nil || encoded.Plan.Timeline().MaxBytes() != 20_000_000 {
		t.Fatalf("whole-source size export was not prepared: %+v", encoded)
	}
	output := filepath.Join(t.TempDir(), "whole.mp4")
	v.startEncode(output)
	if !v.encoding.worker.Snapshot().Exporting {
		t.Fatal("whole-source export did not start")
	}
	h.wait(func() bool { return !v.encoding.worker.Snapshot().Busy })
	encoded = v.encoding.worker.Snapshot()
	if encoded.Error != "" || encoded.Result.Path != output || encoded.Result.Bytes > 20_000_000 {
		t.Fatalf("whole-source export failed: %+v", encoded)
	}
	if v.segments.list.Len() != 0 || v.segments.list.CanUndo() {
		t.Fatal("implicit whole-source export changed the edit history")
	}
	h.after = func() {
		imgui.SetNextWindowPos(imgui.Vec2{Y: 250})
		imgui.SetNextWindowSize(imgui.Vec2{X: 700, Y: 250})
		imgui.BeginV("Segments", nil, imgui.WindowFlagsNoDecoration)
		v.DrawSegments()
		imgui.End()
	}
	segmentAction(h, "Add selection")
	if v.segments.list.Len() != 1 {
		t.Fatal("whole-source selection was not added")
	}
	start, end := v.segments.list.At(0)
	if start != 0 || end != *duration/2 {
		t.Fatalf("explicit selection changed its range: %s..%s", start, end)
	}
	explicit, err := v.encodeRequest(true)
	if err != nil || explicit.Project.Clips[0].Range.End != selectionTimestamp(end) {
		t.Fatalf("explicit range was replaced by the whole source: %+v, %v", explicit.Project, err)
	}
	for _, action := range []string{"Remove", "Undo", "Redo"} {
		segmentAction(h, action)
		expected := *duration
		if action == "Undo" {
			expected = end
		}
		request, err := v.encodeRequest(true)
		if err != nil || request.Project.Clips[0].Range.End != selectionTimestamp(expected) {
			t.Fatalf("%s did not restore the intended export range: %+v, %v", action, request.Project, err)
		}
	}
	if err := v.setSelection(0, *duration+time.Nanosecond); err == nil {
		t.Fatal("out-of-bounds selection was accepted")
	}
}

func (u *selectionControls) set(edge selectionEdge, position time.Duration) {
	if err := u.rangeValue.setEdge(edge, position); err != nil {
		u.errors[edge-1] = err.Error()
		return
	}
	u.errors[edge-1], u.dirty[edge-1] = "", false
	u.text[edge-1] = timecode(position, true)
}

func selectionHarness(t *testing.T) *transportHarness {
	t.Helper()
	video, err := filepath.Abs(filepath.Join("..", "..", ".cache", "media-fixtures", "fnd07-final", "first", "long-gop-60.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(video); err != nil {
		t.Skip("media fixtures unavailable")
	}
	h := newTransportHarness(t, video)
	h.wait(func() bool { return h.v.controlsAvailable() && h.v.selection.rangeValue.ready() && !h.v.state.Paused })
	h.v.player.SetPaused(true)
	h.wait(func() bool { return h.v.state.Paused })
	h.move(h.v.Seek(0), h.v.frames)
	return h
}

func selectionKey(h *transportHarness, key imgui.Key) {
	h.t.Helper()
	processSelectionInput(h)
	io := imgui.CurrentIO()
	io.AddKeyEvent(key, true)
	h.step()
	processSelectionInput(h)
	if h.traceInput != nil {
		h.traceInput(fmt.Sprintf("key %d down", key))
	}
	io.AddKeyEvent(key, false)
	h.step()
	processSelectionInput(h)
	if h.traceInput != nil {
		h.traceInput(fmt.Sprintf("key %d up", key))
	}
}

func processSelectionInput(h *transportHarness) {
	h.t.Helper()
	// ImGui can spread queued key transitions and text over multiple frames.
	for frame := 0; frame < 32 && imgui.CurrentContext().InputEventsQueue().Size > 0; frame++ {
		h.step()
		if h.traceInput != nil {
			h.traceInput("processing queued input")
		}
	}
	if queued := imgui.CurrentContext().InputEventsQueue().Size; queued != 0 {
		h.t.Fatalf("input did not settle: %d queued events", queued)
	}
}

func selectionField(h *transportHarness, edge selectionEdge) {
	h.t.Helper()
	processSelectionInput(h)
	for n := 0; n < 24 && !h.v.selection.editing[edge-1]; n++ {
		selectionKey(h, imgui.KeyTab)
	}
	if !h.v.selection.editing[edge-1] {
		h.t.Fatalf("could not focus selection field %d", edge)
	}
}

func selectionText(h *transportHarness, edge selectionEdge, text string) {
	h.t.Helper()
	selectionField(h, edge)
	imgui.CurrentIO().AddInputCharactersUTF8(text)
	h.step()
	processSelectionInput(h)
	if h.traceInput != nil {
		h.traceInput("typed " + text)
	}
	if got := h.v.selection.text[edge-1]; got != text || !h.v.selection.editing[edge-1] {
		h.t.Fatalf("text input did not reach field %d: got %q, want %q; editing=%v", edge, got, text, h.v.selection.editing)
	}
	selectionKey(h, imgui.KeyEnter)
}

func traceSelectionInput(h *transportHarness) {
	h.t.Helper()
	const limit = 128
	var trace [limit]string
	count := 0
	h.traceInput = func(action string) {
		u := &h.v.selection
		io, context := imgui.CurrentIO(), imgui.CurrentContext()
		active := imgui.InternalActiveID()
		selection := ""
		if state := imgui.InternalInputTextState(active); state.CData != nil {
			selection = fmt.Sprintf(" input=%q cursor=%d selection=%d..%d", state.InternalText(), state.InternalCursorPos(), state.InternalSelectionStart(), state.InternalSelectionEnd())
		}
		trace[count%limit] = fmt.Sprintf("%s frame=%d draws=%d active=%v focus=%v focused=%t lost=%t queued=%d enter=%t tab=%t mods=%t/%t/%t/%t text=%q editing=%v dirty=%v errors=%q%s", action, imgui.FrameCount(), h.draws, active, imgui.InternalFocusID(), windowFocused(), io.AppFocusLost(), context.InputEventsQueue().Size, imgui.IsKeyDown(imgui.KeyEnter), imgui.IsKeyDown(imgui.KeyTab), io.KeyCtrl(), io.KeyShift(), io.KeyAlt(), io.KeySuper(), u.text, u.editing, u.dirty, u.errors, selection)
		count++
	}
	h.t.Cleanup(func() {
		if h.t.Failed() {
			for n := max(0, count-limit); n < count; n++ {
				h.t.Log(trace[n%limit])
			}
		}
	})
}

func TestSelectionWorkflow(t *testing.T) {
	h := selectionHarness(t)
	traceSelectionInput(h)
	v, u := h.v, &h.v.selection
	if u.rangeValue.start() != 0 || u.rangeValue.end() != v.state.Duration {
		t.Fatal("initial range did not include whole media")
	}
	selectionText(h, selectionIn, "00:00:01.250")
	selectionText(h, selectionOut, "00:00:04.500")
	if u.rangeValue.start() != 1250*time.Millisecond || u.rangeValue.end() != 4500*time.Millisecond || u.rangeValue.length() != 3250*time.Millisecond {
		t.Fatalf("numeric selection failed: %+v; text=%v errors=%v", u.rangeValue, u.text, u.errors)
	}
	origin, size := h.origin, h.size
	previous := u.rangeValue.interval
	selectionText(h, selectionOut, "00:00:00.500")
	if u.errors[1] == "" || u.rangeValue.interval != previous || h.origin != origin || h.size != size {
		t.Fatal("invalid order changed selection or video layout")
	}
	selectionText(h, selectionOut, "invalid")
	if u.errors[1] == "" || u.rangeValue.interval != previous {
		t.Fatal("malformed input was accepted")
	}
	selectionText(h, selectionIn, "00:00:01.500")
	if u.errors[1] == "" {
		t.Fatal("editing In hid the unresolved Out error")
	}
	selectionText(h, selectionOut, "00:00:04.000")
	if u.errors != [2]string{} || u.rangeValue.end() != 4*time.Second {
		t.Fatalf("valid input did not recover from errors: text=%v errors=%v end=%s editing=%v dirty=%v", u.text, u.errors, u.rangeValue.end(), u.editing, u.dirty)
	}
	selectionField(h, selectionIn)
	imgui.CurrentIO().AddInputCharactersUTF8("00:00:01.750")
	h.step()
	selectionKey(h, imgui.KeyTab)
	if u.rangeValue.start() != 1750*time.Millisecond {
		t.Fatal("leaving an edited field did not commit its timecode")
	}
	selectionField(h, selectionIn)
	h.wait(func() bool { return !v.player.Moving() && v.seekFinish == 0 })
	completed := v.state.CompletedMove
	selectionKey(h, imgui.KeySpace)
	selectionKey(h, imgui.KeyPeriod)
	selectionKey(h, imgui.KeyComma)
	if !v.player.Paused() || v.player.Moving() || v.state.CompletedMove != completed {
		t.Fatal("transport shortcut activated while editing a timecode")
	}
	selectionKey(h, imgui.KeyEnter)
	for _, edge := range []selectionEdge{selectionIn, selectionOut} {
		selectionField(h, edge)
		selectionKey(h, imgui.KeyTab) // Set current.
		selectionKey(h, imgui.KeyTab) // Go to boundary.
		before, completed := v.frames, v.state.CompletedMove
		selectionKey(h, imgui.KeyEnter)
		position := u.rangeValue.start()
		if edge == selectionOut {
			position = u.rangeValue.end()
		}
		h.wait(func() bool {
			return v.state.CompletedMove > completed && !v.player.Moving() && v.frames > before && absTime(v.state.Position-position) < 20*time.Millisecond
		})
	}
	for _, test := range []struct {
		edge     selectionEdge
		position time.Duration
	}{{selectionIn, 2*time.Second + time.Second/60}, {selectionOut, 3 * time.Second}} {
		h.move(v.Seek(test.position), v.frames)
		selectionField(h, test.edge)
		selectionKey(h, imgui.KeyTab)
		selectionKey(h, imgui.KeyEnter)
		if test.edge == selectionIn && u.rangeValue.start() != v.state.Position || test.edge == selectionOut && u.rangeValue.end() != v.state.Position {
			t.Fatal("Set current did not preserve playback timestamp")
		}
		selectionField(h, test.edge)
		selectionKey(h, imgui.KeyEnter)
		if test.edge == selectionIn && u.rangeValue.start() != v.state.Position || test.edge == selectionOut && u.rangeValue.end() != v.state.Position {
			t.Fatal("unedited timecode rounded a source-frame timestamp")
		}
	}
	selectionField(h, selectionOut)
	for n := 0; n < 4; n++ {
		selectionKey(h, imgui.KeyTab)
	}
	selectionKey(h, imgui.KeyEnter)
	if u.rangeValue.start() != 0 || u.rangeValue.end() != u.rangeValue.duration {
		t.Fatal("Reset range failed")
	}
	selectionText(h, selectionIn, "00:00:01.000")
	selectionText(h, selectionOut, "invalid")
	replacement, err := filepath.Abs(filepath.Join("..", "..", ".cache", "media-fixtures", "fnd07-final", "first", "mpeg4-24.mkv"))
	if err != nil {
		t.Fatal(err)
	}
	v.Open(silentTransportVideo(t, replacement))
	h.wait(func() bool {
		return v.controlsAvailable() && u.rangeValue.ready() && u.rangeValue.start() == 0 && u.rangeValue.end() == v.state.Duration
	})
	if u.errors != [2]string{} || u.dirty != [2]bool{} {
		t.Fatal("source replacement retained draft fields")
	}
	t.Log("numeric validation, Go/Set boundaries, duration, reset and source replacement passed without audio")
}

func TestSelectionQueuedInput(t *testing.T) {
	for _, pairs := range []int{1, 6, 12} {
		t.Run(fmt.Sprintf("%d_key_transitions", pairs*2), func(t *testing.T) {
			h := selectionHarness(t)
			traceSelectionInput(h)
			io := imgui.CurrentIO()
			for range pairs {
				io.AddKeyEvent(imgui.KeyF24, true)
				io.AddKeyEvent(imgui.KeyF24, false)
			}
			selectionText(h, selectionIn, "00:00:01.250")
			selectionText(h, selectionOut, "00:00:04.500")
			u := &h.v.selection
			if u.rangeValue.start() != 1250*time.Millisecond || u.rangeValue.end() != 4500*time.Millisecond || u.errors != [2]string{} {
				t.Fatalf("queued input moved focus or lost text: range=%+v text=%v errors=%v", u.rangeValue, u.text, u.errors)
			}
		})
	}
}

func TestSelectionQueuedRecovery(t *testing.T) {
	h := selectionHarness(t)
	traceSelectionInput(h)
	selectionText(h, selectionIn, "00:00:01.250")
	selectionText(h, selectionOut, "00:00:04.500")
	selectionText(h, selectionOut, "00:00:00.500")
	selectionText(h, selectionOut, "invalid")
	selectionText(h, selectionIn, "00:00:01.500")
	u := &h.v.selection
	if u.rangeValue.end() != 4500*time.Millisecond || u.errors[1] == "" {
		t.Fatal("invalid Out precondition was not established")
	}
	io := imgui.CurrentIO()
	for range 6 {
		io.AddKeyEvent(imgui.KeyF24, true)
		io.AddKeyEvent(imgui.KeyF24, false)
	}
	selectionText(h, selectionOut, "00:00:04.000")
	if u.errors != [2]string{} || u.rangeValue.start() != 1500*time.Millisecond || u.rangeValue.end() != 4*time.Second {
		t.Fatalf("valid input did not recover with queued keys: text=%v errors=%v end=%s", u.text, u.errors, u.rangeValue.end())
	}
}

func TestSelectionMarkerDrag(t *testing.T) {
	h := selectionHarness(t)
	v, u := h.v, &h.v.selection
	if err := v.segments.list.Add(0, v.state.Duration, v.state.Duration); err != nil {
		t.Fatal(err)
	}
	v.loadSegment(0)
	radius := (h.rangeMax.Y - h.rangeMin.Y) / 2
	left, width := h.rangeMin.X+radius, h.rangeMax.X-h.rangeMin.X-2*radius
	// ImGui floors pointer coordinates to pixels; the bar's time precision follows its width.
	pixelTime := v.state.Duration/time.Duration(width) + time.Millisecond
	grabOffset := float32(2)
	mouse := imgui.Vec2{X: left + grabOffset, Y: (h.rangeMin.Y + h.rangeMax.Y) / 2}
	down := true
	io := imgui.CurrentIO()
	h.input = func() { io.AddMousePosEvent(mouse.X, mouse.Y); io.AddMouseButtonEvent(0, down) }
	t.Cleanup(func() { io.AddMouseButtonEvent(0, false) })
	h.wait(func() bool { return u.drag == selectionIn })
	if u.rangeValue.start() != 0 {
		t.Fatal("grabbing a marker moved it before the pointer moved")
	}
	mouse.X = left + width/4 + grabOffset
	h.wait(func() bool { return absTime(u.rangeValue.start()-1500*time.Millisecond) <= pixelTime })
	for n := 1; n <= 10; n++ {
		mouse.X = left + width/4 + grabOffset + float32(n)
		h.step()
	}
	mouse.X = left + width/4 + grabOffset
	h.step()
	firstIn := u.rangeValue.start()
	if start, _ := v.segments.list.At(0); start != firstIn {
		t.Fatal("drag did not update the selected range while held")
	}
	down = false
	h.wait(func() bool { return u.drag == selectionNone })
	mouse.X, down = left+width-grabOffset, true
	h.wait(func() bool { return u.drag == selectionOut })
	if u.rangeValue.end() != v.state.Duration {
		t.Fatal("grabbing Out changed the endpoint")
	}
	mouse.X = left + width*3/4 - grabOffset
	h.wait(func() bool { return absTime(u.rangeValue.end()-4500*time.Millisecond) <= pixelTime })
	down = false
	h.wait(func() bool { return u.drag == selectionNone })
	mouse.X, down = left+width/4+grabOffset, true
	h.wait(func() bool { return u.drag == selectionIn })
	mouse.X = left + width
	h.wait(func() bool { return u.rangeValue.length() == time.Millisecond })
	down = false
	h.wait(func() bool { return u.drag == selectionNone })
	if err := u.rangeValue.interval.Validate(selectionTimestamp(v.state.Duration)); err != nil {
		t.Fatal(err)
	}
	h.wait(func() bool { return !v.player.Moving() && v.seekFinish == 0 && v.state.Paused })
	if absTime(v.state.Position-u.rangeValue.start()) > 20*time.Millisecond {
		t.Fatal("cursor did not follow the dragged In boundary")
	}
	finalIn, finalOut := u.rangeValue.start(), u.rangeValue.end()
	if start, end := v.segments.list.At(0); start != finalIn || end != finalOut {
		t.Fatal("dragged bounds were not saved automatically")
	}
	if !v.segments.list.Undo() {
		t.Fatal("drag was not undoable")
	}
	if start, end := v.segments.list.At(0); start != firstIn || end != finalOut {
		t.Fatal("Undo did not restore the preceding gesture")
	}
	if !v.segments.list.Undo() {
		t.Fatal("Out drag was not undoable")
	}
	if start, end := v.segments.list.At(0); start != firstIn || end != v.state.Duration {
		t.Fatal("Undo did not restore Out")
	}
	if !v.segments.list.Undo() {
		t.Fatal("In drag was not undoable")
	}
	if start, end := v.segments.list.At(0); start != 0 || end != v.state.Duration {
		t.Fatal("multi-update In drag required more than one Undo")
	}
	t.Log("In/Out drags followed the cursor, updated the selected range and retained one undo action per gesture without audio")
}
