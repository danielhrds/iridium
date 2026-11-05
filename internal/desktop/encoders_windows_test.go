//go:build native_smoke

package desktop

import (
	"testing"
	"time"

	"video-editor/internal/encodercaps"
)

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
