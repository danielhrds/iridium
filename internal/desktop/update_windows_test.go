//go:build native_smoke

package desktop

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"video-editor/internal/releasenotes"
	"video-editor/internal/update"
)

// TestUpdateDialogStates draws the update chip and dialog in each state. With
// VIDEO_EDITOR_UPDATE_CAPTURE set to a folder it also saves screenshots for review.
// releaseNotes are the v1.1.1 notes as GitHub returns them.
const releaseNotes = "## Viewer mode\r\n\r\n- **Volume slider.** Viewer mode now has a speaker button and a volume slider next to the timecode. The speaker mutes and restores the previous level. The volume only changes what you hear: edits and exports keep their audio. It is remembered between sessions.\r\n\r\n## Fixes\r\n\r\n- Toggling \"Stopping returns to where playback started\" in Preferences no longer resets other playback settings.\r\n\r\n## Updating\r\n\r\nIridium 1.1.0 and later update themselves: open the app and click **Update 1.1.1**. Only the changed files are downloaded, and the signed checksums are verified before anything is installed."

func TestUpdateDialogStates(t *testing.T) {
	h := selectionHarness(t)
	h.editor = true
	v := h.v
	h.wait(func() bool { return v.controlsAvailable() && v.selection.rangeValue.ready() })
	out := os.Getenv("VIDEO_EDITOR_UPDATE_CAPTURE")
	capture := func(name string) {
		t.Helper()
		for range 4 {
			h.step()
			time.Sleep(10 * time.Millisecond)
		}
		if out == "" {
			return
		}
		if err := os.MkdirAll(out, 0o755); err != nil {
			t.Fatal(err)
		}
		var captured *image.RGBA
		var captureErr error
		h.afterDraw = func() { captured, captureErr = smokeCaptureBackbuffer() }
		h.step()
		h.afterDraw = nil
		if captureErr != nil {
			t.Fatal(captureErr)
		}
		f, err := os.Create(filepath.Join(out, name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, captured); err != nil {
			t.Fatal(err)
		}
	}

	u := &v.updates
	if u.cancel != nil {
		t.Fatal("a development build started update checks")
	}
	u.writable = true
	u.state = updateAvailable
	u.plan = update.Plan{
		Release: update.Release{Version: update.Version{Major: 1, Minor: 1}, Tag: "v1.1.0", Notes: releaseNotes},
		Files:   []update.File{{Path: "iridium.exe", Size: 10 << 20}},
		Bytes:   10 << 20,
	}
	capture("update_chip.png")
	if u.chipText != "Update 1.1.0" {
		t.Fatalf("chip text %q", u.chipText)
	}
	u.open = true
	capture("update_available.png")
	if len(u.notes.blocks) != 6 || u.notes.blocks[0].kind != releasenotes.Heading || !u.notes.blocks[1].words[0].bold {
		t.Fatalf("release notes were not formatted: %+v", u.notes.blocks)
	}
	for _, block := range u.notes.blocks {
		for _, word := range block.words {
			if strings.ContainsAny(word.text, "*#`") {
				t.Fatalf("markdown left in the notes: %q", word.text)
			}
		}
	}
	if !strings.Contains(u.sizeText, "10.0 MB (1 file)") {
		t.Fatalf("size text %q", u.sizeText)
	}

	// A pending edit blocks the restart that installing needs.
	if err := v.segments.list.Add(time.Second, 2*time.Second, v.selection.rangeValue.duration); err != nil {
		t.Fatal(err)
	}
	if blocked := v.updateBlocked(); !strings.Contains(blocked, "Save or discard") {
		t.Fatalf("unsaved edits did not block the update: %q", blocked)
	}
	before := u.state
	v.beginUpdateDownload()
	if u.state != before || u.done != nil {
		t.Fatal("the download started with unsaved edits")
	}
	capture("update_blocked.png")
	v.segments.list.Undo()

	u.writable = false
	if blocked := v.updateBlocked(); !strings.Contains(blocked, "read-only") {
		t.Fatalf("a read-only folder did not block the update: %q", blocked)
	}
	u.writable = true

	u.state = updateDownloading
	u.progress.Store(4 << 20)
	capture("update_downloading.png")

	u.state, u.err = updateFailed, "the release is not signed with Iridium's release key; nothing was installed"
	capture("update_failed.png")
	u.state = updateCurrent
	capture("update_current.png")
}
