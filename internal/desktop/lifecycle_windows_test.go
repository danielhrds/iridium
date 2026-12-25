//go:build native_smoke

package desktop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/playback"
	"video-editor/internal/project"
	"video-editor/internal/testmedia/require"
)

func lifecycleVideo(t *testing.T) string {
	t.Helper()
	video := require.SmokeVideo(t)
	require.MPV(t)
	return video
}

func TestPreviewCloseAfterRenderError(t *testing.T) {
	h := newTransportHarness(t, lifecycleVideo(t))
	v := h.v
	h.wait(func() bool { return v.controlsAvailable() && !v.state.Paused })
	player := v.player
	playback.SmokeFailNextRender()
	err := v.close()
	if err == nil || !strings.Contains(err.Error(), "libmpv") {
		t.Fatalf("missing render diagnostic: %v", err)
	}
	if v.renderer != nil || v.texture != nil || smokeResources()&smokeVideoResources != 0 {
		t.Error("render failure bypassed native video cleanup")
		// Keep the failing baseline test from stranding the native device.
		v.releaseVideo()
		player.Shutdown()
	}
	select {
	case <-player.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("playback worker survived close")
	}
	if smokeDevice() == 0 {
		t.Fatal("video close destroyed the shared UI device")
	}
}

func TestRendererReservationDuringPlayerShutdown(t *testing.T) {
	dll := require.MPV(t)
	closeHost, err := openSmokeHost()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := closeHost(); err != nil {
			t.Error(err)
		}
	}()

	player := playback.New(playback.Options{LibraryPath: dll})
	defer func() {
		player.Shutdown()
		select {
		case <-player.Done():
		case <-time.After(5 * time.Second):
			t.Error("player retained its client after renderer shutdown")
		}
	}()
	waitFor := func(message string, condition func() bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for !condition() {
			if time.Now().After(deadline) {
				t.Fatal(message)
			}
			smokeEvents(10)
		}
	}
	waitFor("player did not initialize", func() bool { return player.Snapshot().Ready })
	assertPending := func() {
		t.Helper()
		select {
		case <-player.Done():
			t.Fatal("player finished while a renderer held a client reservation")
		default:
		}
	}
	playback.SmokeAfterRendererClientReserved(func() {
		player.Shutdown()
		waitFor("worker did not start closing during renderer creation", func() bool { return player.Snapshot().Closing })
		assertPending()
	})
	defer playback.SmokeAfterRendererClientReserved(nil)
	renderer, err := player.NewRenderer(smokeDevice(), smokeWindowHandle())
	if err != nil {
		t.Fatal(err)
	}
	defer renderer.Close()
	assertPending()
	renderer.Close()
	select {
	case <-player.Done():
		if message := player.Snapshot().Error; message != "" {
			t.Fatalf("player failed during shutdown: %s", message)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the worker did not finish after the renderer released its reservation")
	}
}

func TestPlayerShutdownReleasesPreviewRenderer(t *testing.T) {
	h := newTransportHarness(t, lifecycleVideo(t))
	v := h.v
	h.wait(func() bool { return v.state.Video && v.renderer != nil && v.texture != nil })
	player := v.player
	player.Shutdown()
	h.wait(func() bool {
		select {
		case <-player.Done():
			return v.stopped && v.renderer == nil && v.texture == nil
		default:
			return false
		}
	})
}

func TestPreviewRepeatedLifecycle(t *testing.T) {
	h := newTransportHarness(t, lifecycleVideo(t))
	v := h.v
	device := smokeDevice()
	h.wait(func() bool { return v.controlsAvailable() && !v.state.Paused })
	firstWidth := v.width
	first := silentTransportVideo(t, lifecycleVideo(t))
	second, err := filepath.Abs(filepath.Join("..", "..", ".cache", "media-fixtures", "fnd07-final", "first", "mpeg4-24.mkv"))
	if err != nil {
		t.Fatal(err)
	}
	second = silentTransportVideo(t, second)
	for cycle := 0; cycle < 12; cycle++ {
		h.wait(func() bool { return v.controlsAvailable() && !v.state.Paused })
		if smokeDevice() != device || smokeResources() != smokeUIResources|smokeVideoResources {
			t.Fatalf("cycle %d loaded resources: %d", cycle, smokeResources())
		}
		old := v.player
		if cycle%2 == 0 {
			old.Stop()
			h.wait(func() bool { return v.stopped })
			if v.renderer != nil || v.texture != nil || smokeResources() != smokeUIResources {
				t.Fatalf("cycle %d retained video resources: %d", cycle, smokeResources())
			}
		}
		path, width := first, firstWidth
		if cycle%2 == 0 {
			path, width = second, 160
		}
		v.Open(path)
		h.wait(func() bool { return v.controlsAvailable() && v.state.Width == width && v.player != old })
		select {
		case <-old.Done():
		default:
			t.Fatalf("cycle %d old worker alive", cycle)
		}
		t.Logf("cycle=%d device=0x%x width=%d resources=%d", cycle, device, v.width, smokeResources())
	}
}

func TestGraphicsFailureCleanup(t *testing.T) {
	for _, operation := range []string{
		"CreateTexture2D", "CreateShaderResourceView", "CreateThumbnailTexture", "CreateThumbnailView",
		"ResizeBuffers", "GetBuffer", "CreateRenderTargetView", "Present", "mpv_render_context_render",
	} {
		t.Run(operation, func(t *testing.T) {
			defer smokeFailGraphics("")
			before := showDeviceLoss
			defer func() { showDeviceLoss = before }()
			var player *playback.Player
			injected := false
			prompted := false
			showDeviceLoss = func(diagnostic string, canSave, unsaved bool) int {
				prompted = true
				if !strings.Contains(diagnostic, operation) || !strings.Contains(diagnostic, "0x887a0005") {
					t.Errorf("missing HRESULT diagnostic: %s", diagnostic)
				}
				if smokeResources() != smokeWindowResource {
					t.Errorf("graphics resources survived until the prompt: %d", smokeResources())
				}
				return recoveryClose
			}
			watchdogDone := make(chan struct{})
			timer := time.AfterFunc(12*time.Second, func() { defer close(watchdogDone); smokeWindow(3, 0, 0) })
			defer func() {
				if !timer.Stop() {
					<-watchdogDone
				}
			}()
			err := RunVideo(VideoOptions{MediaPath: silentTransportVideo(t, lifecycleVideo(t)), LibraryPath: os.Getenv("VIDEO_EDITOR_MPV_DLL")}, func(v *Preview) {
				imgui.Begin("Preview")
				v.Draw()
				imgui.End()
				if !v.ready || injected {
					return
				}
				player = v.player
				injected = true
				v.nextDeviceRecovery = time.Now().Add(deviceRecoveryGrace)
				smokeFailGraphics(operation)
				switch operation {
				case "CreateTexture2D", "CreateShaderResourceView":
					v.width = 0
				case "CreateThumbnailTexture", "CreateThumbnailView":
					if smokeCreateThumbnail() {
						t.Error("the failed thumbnail appeared to succeed")
					}
				case "ResizeBuffers", "GetBuffer", "CreateRenderTargetView":
					smokeWindow(0, 850, 610)
				case "mpv_render_context_render":
					playback.SmokeFailNextRender()
				}
				smokeWake()
			})
			if err != nil {
				t.Fatal(err)
			}
			if !injected || !prompted {
				t.Fatalf("device loss did not reach the prompt (injected %t)", injected)
			}
			if smokeResources() != 0 {
				t.Fatalf("native host resources survived error: %d", smokeResources())
			}
			select {
			case <-player.Done():
			default:
				t.Fatal("worker survived graphics error")
			}
		})
	}
}

func TestDeviceLossSavesAndReopensPreview(t *testing.T) {
	defer smokeFailGraphics("")
	oldPrompt, oldPicker := showDeviceLoss, pickDeviceLossProject
	defer func() { showDeviceLoss, pickDeviceLossProject = oldPrompt, oldPicker }()
	path := filepath.Join(t.TempDir(), "recover edição"+project.Extension)
	picks := 0
	pickDeviceLossProject = func(name string) (string, error) {
		picks++
		if picks == 1 {
			return path + ".txt", nil // Exercise a failed save without touching the original.
		}
		return path, nil
	}
	var prior *playback.Player
	prompts := 0
	showDeviceLoss = func(message string, canSave, unsaved bool) int {
		prompts++
		if !canSave || unsaved != (prompts <= 2) || smokeResources() != smokeWindowResource {
			t.Errorf("prompt %d: can save %t, unsaved %t, resources %d", prompts, canSave, unsaved, smokeResources())
		}
		switch prompts {
		case 1:
			if !strings.Contains(message, "0x887a0007") || !strings.Contains(message, "Automatic graphics recovery failed") {
				t.Errorf("missing RESET or automatic recovery failure diagnostic: %s", message)
			}
			return recoverySave
		case 2:
			if !strings.Contains(message, "Could not save the project") {
				t.Errorf("missing save failure: %s", message)
			}
			return recoverySave
		case 3:
			if !strings.Contains(message, path) {
				t.Errorf("missing saved project path: %s", message)
			}
			smokeFailGraphicsWith("D3D11CreateDeviceAndSwapChain", 0x887a0007)
			return recoveryReopen
		case 4:
			if !strings.Contains(message, "Could not reopen the preview") || !strings.Contains(message, "0x887a0007") {
				t.Errorf("missing reopen failure: %s", message)
			}
			return recoveryReopen
		default:
			t.Errorf("unexpected device-loss prompt: %s", message)
			return recoveryClose
		}
	}
	watchdog := time.AfterFunc(15*time.Second, func() { smokeWindow(7, 0, 0) })
	defer watchdog.Stop()
	var reopened bool
	err := RunVideo(VideoOptions{
		MediaPath: silentTransportVideo(t, lifecycleVideo(t)), LibraryPath: os.Getenv("VIDEO_EDITOR_MPV_DLL"),
		FFprobePath: os.Getenv("VIDEO_EDITOR_FFPROBE_PATH"),
	}, func(v *Preview) {
		imgui.Begin("Preview")
		v.Draw()
		imgui.End()
		if !v.controlsAvailable() || v.exit.needsBaseline || !v.selection.rangeValue.ready() {
			return
		}
		if prior == nil {
			prior = v.player
			v.crop.flipV = true
			smokeFailGraphicsWith("CreateThumbnailTexture", 0x887a0007)
			if smokeCreateThumbnail() {
				t.Error("the failed thumbnail appeared to succeed")
			}
			smokeFailGraphicsWith("D3D11CreateDeviceAndSwapChain", 0x887a0007)
			return
		}
		if v.player == prior || !v.crop.flipV || v.unsavedEdits() || smokeResources() != smokeUIResources|smokeVideoResources {
			t.Errorf("reopen lost the saved session: old player %t, flip %t, dirty %t, resources %d", v.player == prior, v.crop.flipV, v.unsavedEdits(), smokeResources())
		}
		reopened = true
		v.exit.approved = true
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reopened || prompts != 4 || picks != 2 || smokeResources() != 0 {
		t.Fatalf("reopened %t, prompts %d, picks %d, remaining resources %d", reopened, prompts, picks, smokeResources())
	}
	document, err := project.Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if !document.Video.FlipV {
		t.Fatalf("saved project lost the video edit: %+v", document.Video)
	}
	select {
	case <-prior.Done():
	default:
		t.Fatal("the original playback worker is still running")
	}
}

func TestDeviceLossDialogControls(t *testing.T) {
	if !smokeRecoveryDialog() {
		t.Fatal("could not initialize the native recovery dialog")
	}
}

func TestDeviceLossRestoresTransport(t *testing.T) {
	media := silentTransportVideo(t, lifecycleVideo(t))
	for _, tc := range []struct {
		name          string
		paused        bool
		sequence      bool
		repeatFailure bool
	}{
		{name: "paused", paused: true},
		{name: "playing", repeatFailure: true},
		{name: "edited_sequence", sequence: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			oldPrompt := showDeviceLoss
			defer func() { showDeviceLoss = oldPrompt }()
			defer smokeFailGraphics("")
			prompts, restoredFrames := 0, 0
			var original, restored *playback.Player
			var playhead, end time.Duration
			var move uint64
			repeatInjected := false
			showDeviceLoss = func(message string, canSave, unsaved bool) int {
				prompts++
				if !repeatInjected || !canSave || !unsaved || !strings.Contains(message, "0x887a0007") {
					t.Errorf("unexpected recovery prompt: %s (can save %t, unsaved %t)", message, canSave, unsaved)
				}
				return recoveryClose
			}
			watchdog := time.AfterFunc(15*time.Second, func() { smokeWindow(7, 0, 0) })
			defer watchdog.Stop()
			err := RunVideo(VideoOptions{MediaPath: media, LibraryPath: os.Getenv("VIDEO_EDITOR_MPV_DLL"),
				FFprobePath: os.Getenv("VIDEO_EDITOR_FFPROBE_PATH")}, func(v *Preview) {
				imgui.Begin("Preview")
				v.Draw()
				imgui.End()
				if original != nil && v.deviceRecovery != nil && v.submitted {
					restoredFrames++
					delta := v.state.Position - playhead
					if !v.state.HasPosition || delta < -time.Second/60 || delta > time.Second/60 {
						t.Errorf("first restored frame: playhead %v, position %v, valid %t", playhead, v.state.Position, v.state.HasPosition)
					}
				}
				if !v.controlsAvailable() || v.exit.needsBaseline || !v.state.Seekable || !v.state.HasDuration || !v.selection.rangeValue.ready() {
					return
				}
				const target = time.Second
				if move == 0 {
					v.crop.flipV = true
					if tc.sequence {
						end = min(v.state.Duration, 3*time.Second)
						if err := v.segments.list.Add(time.Second/2, end, v.state.Duration); err != nil {
							t.Fatal(err)
						}
						if !v.playSequenceFrom(target) {
							t.Fatal("could not start the edited sequence")
						}
						move = v.sequence.move
					} else {
						v.player.SetPaused(tc.paused)
						move = v.Seek(target)
						if move == 0 {
							t.Fatal("could not seek to the test playhead")
						}
					}
					return
				}
				if v.state.Moving || v.state.Seeking || v.state.Paused != tc.paused || !v.state.HasPosition {
					return
				}
				if original == nil {
					if v.state.CompletedMove < move || v.state.Position < target-time.Second/60 {
						return
					}
					original, playhead = v.player, v.cursorPosition()
					smokeFailGraphics("Present")
					return
				}
				if v.player == original || restored != nil {
					return
				}
				restored = v.player
				if !v.crop.flipV || !v.unsavedEdits() || v.Source().Path != media {
					t.Error("recovery changed the current media or unsaved edits")
				}
				if tc.sequence && (v.sequence.move == 0 || v.player.RangeEnd() != end) {
					t.Errorf("edited sequence did not resume: move %d, end %v, want %v", v.sequence.move, v.player.RangeEnd(), end)
				}
				if tc.repeatFailure {
					repeatInjected = true
					smokeFailGraphicsWith("Present", 0x887a0007)
					return
				}
				v.exit.approved = true
			})
			if err != nil {
				t.Fatal(err)
			}
			wantPrompts := 0
			if tc.repeatFailure {
				wantPrompts = 1
			}
			if restored == nil || restoredFrames != 1 || prompts != wantPrompts || smokeResources() != 0 {
				t.Fatalf("recovered %t, restored frames %d, prompts %d, resources %d", restored != nil, restoredFrames, prompts, smokeResources())
			}
			select {
			case <-original.Done():
			default:
				t.Fatal("the original player survived recovery")
			}
		})
	}
}

func TestDeviceLossPreservesSessionIfReloadFails(t *testing.T) {
	oldPrompt := showDeviceLoss
	defer func() { showDeviceLoss = oldPrompt }()
	defer smokeFailGraphics("")
	var original *playback.Player
	var failedReload, prompted bool
	showDeviceLoss = func(message string, canSave, unsaved bool) int {
		prompted = true
		if !failedReload || !canSave || !unsaved || !strings.Contains(message, "0x887a0005") || !strings.Contains(message, "libmpv") {
			t.Errorf("recovery did not preserve the session and diagnostics: %s (can save %t, unsaved %t)", message, canSave, unsaved)
		}
		return recoveryClose
	}
	watchdog := time.AfterFunc(15*time.Second, func() { smokeWindow(7, 0, 0) })
	defer watchdog.Stop()
	err := RunVideo(VideoOptions{MediaPath: silentTransportVideo(t, lifecycleVideo(t)), LibraryPath: os.Getenv("VIDEO_EDITOR_MPV_DLL"),
		FFprobePath: os.Getenv("VIDEO_EDITOR_FFPROBE_PATH")}, func(v *Preview) {
		imgui.Begin("Preview")
		v.Draw()
		imgui.End()
		if original == nil && v.controlsAvailable() && !v.exit.needsBaseline && v.selection.rangeValue.ready() {
			original = v.player
			v.crop.flipV = true
			smokeFailGraphics("Present")
		} else if original != nil && !failedReload && v.deviceRecovery != nil && v.renderer != nil && !v.submitted {
			failedReload = true
			playback.SmokeFailNextRender()
			requestRedraw()
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if !prompted || smokeResources() != 0 {
		t.Fatalf("recovery prompt shown %t, remaining resources %d", prompted, smokeResources())
	}
}

func TestHostStartupFailureCleanup(t *testing.T) {
	for _, tt := range []struct {
		operation, diagnostic, hresult string
		result                         uint32
	}{
		{"CreateRenderTargetView", "CreateRenderTargetView", "0x887a0005", 0x887a0005},
		{"EnableD3D11MultithreadProtection", "Enable D3D11 multithread protection", "0x80004002", 0x80004002},
	} {
		t.Run(tt.operation, func(t *testing.T) {
			defer smokeFailGraphics("")
			smokeFailGraphicsWith(tt.operation, tt.result)
			err := Run(func() { t.Error("startup failure reached UI drawing") })
			if err == nil || !strings.Contains(err.Error(), tt.diagnostic) || !strings.Contains(err.Error(), tt.hresult) {
				t.Fatalf("missing startup HRESULT: %v", err)
			}
			if smokeResources() != 0 {
				t.Fatal("partial startup retained native resources")
			}
			closeHost, err := openSmokeHost()
			if err != nil {
				t.Fatalf("cannot reopen after startup failure: %v", err)
			}
			if err := closeHost(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestDeviceLossKeepsMultithreadProtection(t *testing.T) {
	for _, name := range []string{"default", "fallback_to_d3d10"} {
		t.Run(name, func(t *testing.T) {
			defer smokeFailGraphics("")
			failPreferredQuery := func() {
				if name == "fallback_to_d3d10" {
					smokeFailGraphicsWith("QueryInterface(ID3D11Multithread)", 0x80004002)
				}
			}
			failPreferredQuery()
			closeHost, err := openSmokeHost()
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := closeHost(); err != nil {
					t.Error(err)
				}
			}()
			if !smokeMultithreadProtected() {
				t.Fatal("the window opened without D3D11 multithread protection")
			}

			v := newPreview(nil)
			defer func() {
				if err := v.close(); err != nil {
					t.Error(err)
				}
			}()
			originalPrompt := showDeviceLoss
			defer func() { showDeviceLoss = originalPrompt }()
			showDeviceLoss = func(message string, _, _ bool) int {
				t.Errorf("unexpected device loss prompt: %s", message)
				return recoveryClose
			}
			smokeFailGraphics("Present")
			loss, ok := smokePresentDrawn().(deviceLostError)
			if !ok {
				t.Fatal("the injected Present failure did not report device loss")
			}
			failPreferredQuery()
			if !v.handleDeviceLoss(loss) || v.deviceRecovery == nil {
				t.Fatal("the empty window did not recreate its graphics device")
			}
			if v.player != nil || !smokeMultithreadProtected() {
				t.Fatal("the recreated device was not protected before opening media")
			}
			v.presented()
			if v.deviceRecovery != nil {
				t.Fatal("recovery did not finish")
			}
		})
	}
}

func TestPreviewWindowTransitions(t *testing.T) {
	h := newTransportHarness(t, lifecycleVideo(t))
	v := h.v
	h.wait(func() bool {
		return v.controlsAvailable() && v.state.Seekable && v.state.HasDuration && !v.state.Paused
	})
	device := smokeDevice()
	for _, paused := range []bool{false, true} {
		v.player.SetPaused(true)
		h.wait(func() bool { return v.state.Paused })
		h.move(v.Seek(v.state.Duration/3), v.frames)
		v.player.SetPaused(paused)
		h.wait(func() bool { return v.state.Paused == paused })
		h.capture = true
		h.step()
		pixel, frames, draws := h.pixel, v.frames, h.draws
		smokeWindow(1, 0, 0)
		for i := 0; i < 12; i++ {
			h.step()
		}
		if v.frames != frames || h.draws != draws {
			t.Fatal("minimized window submitted video/UI frames")
		}
		smokeWindow(2, 0, 0)
		h.wait(func() bool { return v.frames > frames && h.draws > draws })
		if v.state.Paused != paused || (paused && h.pixel != pixel) {
			t.Fatalf("restore changed paused frame: paused=%t pixel=%08x->%08x", paused, pixel, h.pixel)
		}
		for _, size := range [][2]int{{1100, 800}, {760, 560}, {960, 640}} {
			smokeWindow(0, size[0], size[1])
			h.step()
			if smokeDevice() != device || smokeResources() != smokeUIResources|smokeVideoResources {
				t.Fatal("resize changed device/video ownership")
			}
			if paused && h.pixel != pixel {
				t.Fatalf("resize lost paused video: %08x->%08x", pixel, h.pixel)
			}
		}
		t.Logf("minimize/restore and three resizes passed; paused=%t, composed pixel=%08x", paused, h.pixel)
	}
	old := v.player
	smokeWindow(1, 0, 0)
	old.Stop()
	h.wait(func() bool { return v.stopped })
	if smokeResources() != smokeUIResources {
		t.Fatal("minimized unload retained video resources")
	}
	smokeWindow(2, 0, 0)
	v.Open(silentTransportVideo(t, lifecycleVideo(t)))
	h.wait(func() bool { return v.controlsAvailable() && v.player != old })
	if smokeDevice() != device {
		t.Fatal("minimized unload/reopen restarted shared device")
	}
}

// TestOpenTimesLogFirstFrame opens a video and checks that open-times.log beside the preferences
// gets one line with every stage measured, and that a second frame adds nothing.
func TestOpenTimesLogFirstFrame(t *testing.T) {
	dir := t.TempDir()
	h := newPreviewHarnessOptions(t, VideoOptions{MediaPath: lifecycleVideo(t), PreferencesPath: filepath.Join(dir, "settings.json")})
	v := h.v
	h.waitFor(20*time.Second, func() bool { return v.openTimes.done && v.frames > 0 })
	v.openTimes.wait()
	data, err := os.ReadFile(filepath.Join(dir, "open-times.log"))
	if err != nil {
		t.Fatal(err)
	}
	line := string(data)
	if strings.Count(line, "\n") != 1 || strings.Contains(strings.Replace(line, "open→closed -", "", 1), " - ") || !strings.Contains(line, "open→first frame ") || !strings.Contains(line, filepath.Base(lifecycleVideo(t))) {
		t.Fatalf("open-times.log: %q", line)
	}
	h.move(v.Seek(500*time.Millisecond), v.frames)
	if again, _ := os.ReadFile(filepath.Join(dir, "open-times.log")); string(again) != line {
		t.Fatalf("later frames changed open-times.log: %q", again)
	}
}
