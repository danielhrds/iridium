//go:build native_smoke

package desktop

import (
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
)

func TestRunDrainsQueuedKeyboardEvents(t *testing.T) {
	var watchdog *time.Timer
	watchdogDone := make(chan struct{})
	defer func() {
		if watchdog != nil && !watchdog.Stop() {
			<-watchdogDone
		}
	}()
	draws, pending := 0, 0
	injected, drained, redrawn := false, false, false
	err := RunVideo(VideoOptions{}, func(v *Preview) {
		draws++
		imgui.Begin("Input queue")
		imgui.TextUnformatted("Keyboard input without an active video or text field")
		imgui.End()
		if !injected {
			injected = true
			io := imgui.CurrentIO()
			for range 12 {
				io.AddKeyEvent(imgui.KeyF24, true)
				io.AddKeyEvent(imgui.KeyF24, false)
			}
			smokeWake()
			watchdog = time.AfterFunc(2*time.Second, func() { smokeWindow(3, 0, 0); close(watchdogDone) })
		} else if drained {
			redrawn = true
			smokeWindow(3, 0, 0)
		} else {
			pending = imgui.CurrentContext().InputEventsQueue().Size
			if pending == 0 {
				drained = true
				v.visualChanged()
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if !drained {
		t.Fatalf("application slept with %d input events pending after %d draws", pending, draws)
	}
	if !redrawn {
		t.Fatal("application slept before redrawing a visual change made by the last queued input event")
	}
	t.Logf("application consumed the queued keyboard burst and redrew its final visual change in %d draws without another input event", draws)
}
