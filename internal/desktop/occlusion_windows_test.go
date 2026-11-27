//go:build native_smoke

package desktop

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/playback"
)

func TestCloakedWindowSuspendAndResume(t *testing.T) {
	for _, mode := range []string{"empty", "paused", "playback"} {
		t.Run(mode, func(t *testing.T) {
			options := VideoOptions{}
			if mode != "empty" {
				options.MediaPath = lifecycleVideo(t)
				options.LibraryPath = os.Getenv("VIDEO_EDITOR_MPV_DLL")
				options.FFprobePath = os.Getenv("VIDEO_EDITOR_FFPROBE_PATH")
			}
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			opened := make(chan uintptr, 1)
			ready := make(chan *playback.Player, 1)
			finished := make(chan error, 1)
			go func() {
				var hwnd uintptr
				var measured error
				defer func() {
					if hwnd != 0 {
						smokeEndWindow(hwnd)
					}
					finished <- measured
				}()
				select {
				case hwnd = <-opened:
				case <-ctx.Done():
					measured = ctx.Err()
					return
				}
				select {
				case player := <-ready:
					measured = measureCloakCycle(t, hwnd, player, mode == "playback")
				case <-ctx.Done():
					measured = ctx.Err()
				}
			}()
			shown, pauseRequested, initialized := false, false, false
			err := RunVideo(options, func(v *Preview) {
				if !shown {
					shown = true
					opened <- smokeWindowHandle()
					smokeWindow(2, 0, 0)
					if !smokeCloakHookActive() {
						t.Error("the host did not subscribe to cloak events")
						v.exit.approved = true
					}
				}
				v.DrawEditor()
				if mode != "playback" {
					// A text field may still be active when the window is cloaked.
					imgui.CurrentIO().SetWantTextInput(true)
				}
				if initialized {
					return
				}
				if mode != "empty" {
					if !v.ready || !v.playing {
						return
					}
					if mode == "paused" && !pauseRequested && !v.state.Paused {
						v.player.SetPaused(true)
						pauseRequested = true
						return
					}
					if v.state.Paused != (mode == "paused") || mode == "paused" && !pauseRequested {
						return
					}
				}
				initialized = true
				ready <- v.player
			})
			cancel()
			if err := errors.Join(err, <-finished); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func measureCloakCycle(t *testing.T, hwnd uintptr, player *playback.Player, playing bool) error {
	time.Sleep(100 * time.Millisecond)
	if err := smokeSetCloaked(hwnd, true); err != nil {
		return err
	}
	cloaked := true
	defer func() {
		if cloaked {
			_ = smokeSetCloaked(hwnd, false)
		}
	}()
	// WinEvents are delivered asynchronously on the host thread. Let the
	// transition and any frames already scheduled at the boundary finish.
	time.Sleep(150 * time.Millisecond)
	frames, presents := smokeRenderCounts()
	var startPosition time.Duration
	if playing {
		startPosition = player.Snapshot().Position
	}
	time.Sleep(350 * time.Millisecond)
	endFrames, endPresents := smokeRenderCounts()
	if endPresents != presents {
		return fmt.Errorf("cloaked window presented %d frames", endPresents-presents)
	}
	if !playing && endFrames != frames {
		return fmt.Errorf("idle cloaked window ran %d frames", endFrames-frames)
	}
	var advance time.Duration
	if playing {
		advance = player.Snapshot().Position - startPosition
		if endFrames == frames || advance < 200*time.Millisecond {
			return fmt.Errorf("cloaked playback did not advance: %s, %d updates", advance, endFrames-frames)
		}
	}
	reveal := time.Now()
	if err := smokeSetCloaked(hwnd, false); err != nil {
		return err
	}
	cloaked = false
	for time.Since(reveal) < 500*time.Millisecond {
		if _, count := smokeRenderCounts(); count > endPresents {
			t.Logf("cloaked: %d updates, 0 presents, media advanced %s; first present after %s",
				endFrames-frames, advance, time.Since(reveal))
			return nil
		}
		time.Sleep(2 * time.Millisecond)
	}
	return errors.New("uncloaking did not wake the host and present a frame")
}

func TestCloakStateRestoredAfterDeviceLoss(t *testing.T) {
	closeHost, err := openSmokeHost()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := closeHost(); err != nil {
			t.Error(err)
		}
		if smokeCloakHookActive() {
			t.Error("closing the host kept the cloak hook")
		}
	}()
	if !smokeCloakHookActive() {
		t.Fatal("opening the host did not install the cloak hook")
	}
	if remaining := smokeCloseGraphics(); remaining != 0 || smokeCloakHookActive() {
		t.Fatalf("closing graphics kept resources or its cloak hook: %d references", remaining)
	}
	hwnd := smokeWindowHandle()
	if err := smokeSetCloaked(hwnd, true); err != nil {
		t.Fatal(err)
	}
	v := newPreview(nil)
	defer func() {
		if err := v.close(); err != nil {
			t.Error(err)
		}
	}()
	if err := v.reopenGraphics(&deviceRecovery{}); err != nil {
		t.Fatal(err)
	}
	if !smokeCloakHookActive() || smokeFrame() != 0 {
		t.Fatal("reopening graphics did not detect an already cloaked window")
	}
	if err := smokeSetCloaked(hwnd, false); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		smokeEvents(10)
		if smokeFrame() > 0 {
			return
		}
	}
	t.Fatal("the recreated device did not receive a frame after uncloaking")
}
