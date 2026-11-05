//go:build native_smoke

package desktop

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/shortcuts"
)

func TestRunRepeatsHeldFrameKeys(t *testing.T) {
	for _, custom := range []bool{false, true} {
		name := "defaults"
		if custom {
			name = "custom modifiers and alternate"
		}
		t.Run(name, func(t *testing.T) { testRunRepeatsHeldFrameKeys(t, custom) })
	}
}

func testRunRepeatsHeldFrameKeys(t *testing.T, custom bool) {
	nextKey, previousKey := imgui.KeyPeriod, imgui.KeyComma
	if custom {
		nextKey, previousKey = imgui.KeyRightArrow, imgui.KeyLeftArrow
	}
	video, err := filepath.Abs(filepath.Join("..", "..", ".cache", "media-fixtures", "fnd07-final", "first", "long-gop-60.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	dll := os.Getenv("VIDEO_EDITOR_MPV_DLL")
	if dll == "" {
		t.Skip("set VIDEO_EDITOR_MPV_DLL")
	}
	video = silentTransportVideo(t, video)
	watchdogDone := make(chan struct{})
	watchdog := time.AfterFunc(8*time.Second, func() { smokeWindow(3, 0, 0); close(watchdogDone) })
	defer func() {
		if !watchdog.Stop() {
			<-watchdogDone
		}
	}()
	var idleWake *time.Timer
	defer func() {
		if idleWake != nil {
			idleWake.Stop()
		}
	}()
	phase := 0
	var request, settled uint64
	var heldAt, idleAt time.Time
	var start, forward, backward time.Duration
	finished := false
	unexpectedPlaying := 0
	err = RunVideo(VideoOptions{MediaPath: video, LibraryPath: dll}, func(v *Preview) {
		imgui.Begin("Preview")
		v.DrawTransport()
		v.DrawSelection()
		v.HandleTransportShortcuts()
		v.Draw()
		imgui.End()
		if !v.controlsAvailable() {
			return
		}
		io := imgui.CurrentIO()
		if phase >= 2 && phase <= 5 && !v.player.Paused() {
			unexpectedPlaying++
		}
		switch phase {
		case 0:
			if custom {
				v.shortcuts.bindings.PreviousFrame = shortcuts.Binding{Primary: shortcuts.Chord{Key: "Left", Ctrl: true}}
				v.shortcuts.bindings.NextFrame = shortcuts.Binding{Alternate: shortcuts.Chord{Key: "Right", Ctrl: true}}
			}
			smokeFocus(true)
			v.player.SetPaused(true)
			request = v.Seek(3 * time.Second)
			phase = 1
		case 1:
			if v.state.Paused && !v.player.Moving() && v.state.CompletedMove >= request {
				start, heldAt = v.state.Position, time.Now()
				if custom {
					io.AddKeyEvent(imgui.ModCtrl, true)
				}
				io.AddKeyEvent(nextKey, true)
				phase = 2
			}
		case 2:
			if time.Since(heldAt) >= 700*time.Millisecond {
				io.AddKeyEvent(nextKey, false)
				phase = 3
			}
		case 3:
			if !imgui.IsKeyDown(nextKey) && !v.state.Moving && !v.player.Moving() {
				forward, heldAt = v.state.Position, time.Now()
				io.AddKeyEvent(previousKey, true)
				phase = 4
			}
		case 4:
			if time.Since(heldAt) >= 700*time.Millisecond {
				io.AddKeyEvent(previousKey, false)
				if custom {
					io.AddKeyEvent(imgui.ModCtrl, false)
				}
				phase = 5
			}
		case 5:
			live := v.player.Snapshot()
			// Compare settled snapshots, not a cached moving frame with a newer
			// transport completion that arrived during this draw callback.
			if !imgui.IsKeyDown(previousKey) && !v.state.Moving && !live.Moving && !v.state.Seeking && v.state.CompletedMove == live.CompletedMove && v.state.Position == live.Position {
				backward, settled, idleAt = v.state.Position, v.state.CompletedMove, time.Now()
				idleWake = time.AfterFunc(200*time.Millisecond, smokeWake)
				phase = 6
			}
		case 6:
			if time.Since(idleAt) >= 190*time.Millisecond {
				if v.state.Position != backward || v.state.CompletedMove != settled || !v.state.Paused {
					t.Errorf("frame steps continued after key release: settled=%d position=%s current=%+v live=%+v frames=%d", settled, backward, v.state, v.player.Snapshot(), v.frames)
				}
				finished = true
				smokeWindow(3, 0, 0)
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if !finished {
		t.Fatalf("held-key event loop stalled at phase %d", phase)
	}
	if unexpectedPlaying != 0 {
		t.Fatalf("playback control switched to Pause during frame stepping in %d UI frames", unexpectedPlaying)
	}
	if forward-start < 2*time.Second/60 || forward-backward < 2*time.Second/60 {
		t.Fatalf("held keys did not repeat: start=%s forward=%s backward=%s", start, forward, backward)
	}
	t.Logf("single injected key-down repeated in the real event loop: %s -> %s -> %s; release stopped repetition", start, forward, backward)
}
