//go:build native_smoke

package desktop

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/playback"
)

func lifecycleVideo(t *testing.T) string {
	t.Helper()
	video := os.Getenv("VIDEO_EDITOR_SMOKE_VIDEO")
	if video == "" {
		t.Skip("set VIDEO_EDITOR_SMOKE_VIDEO")
	}
	if os.Getenv("VIDEO_EDITOR_MPV_DLL") == "" {
		t.Skip("set VIDEO_EDITOR_MPV_DLL")
	}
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
	for _, operation := range []string{"CreateTexture2D", "CreateShaderResourceView", "ResizeBuffers", "CreateRenderTargetView", "Present"} {
		t.Run(operation, func(t *testing.T) {
			defer smokeFailGraphics("")
			var player *playback.Player
			injected := false
			var previewError error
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
				if v.failure != nil {
					previewError = v.failure
					smokeWindow(3, 0, 0)
					return
				}
				if !v.ready || injected {
					return
				}
				player = v.player
				injected = true
				smokeFailGraphics(operation)
				switch operation {
				case "CreateTexture2D", "CreateShaderResourceView":
					v.width = 0
				case "ResizeBuffers", "CreateRenderTargetView":
					smokeWindow(0, 850, 610)
				}
				smokeWake()
			})
			if !injected {
				t.Fatal("did not reach failure injection")
			}
			// Video allocation failures are reported by the preview, host failures by Run.
			if strings.HasPrefix(operation, "CreateTexture") || operation == "CreateShaderResourceView" {
				if err != nil {
					t.Fatal(err)
				}
				if previewError == nil || !strings.Contains(previewError.Error(), operation) || !strings.Contains(previewError.Error(), "0x887a0005") {
					t.Fatalf("missing preview HRESULT: %v", previewError)
				}
			} else if err == nil || !strings.Contains(err.Error(), operation) || !strings.Contains(err.Error(), "0x887a0005") {
				t.Fatalf("missing HRESULT diagnostic: %v", err)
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

func TestPreviewResourceBoundaries(t *testing.T) {
	if os.Getenv("VIDEO_EDITOR_LIFECYCLE_RESOURCES") != "1" {
		t.Skip("set VIDEO_EDITOR_LIFECYCLE_RESOURCES for sampled native resource diagnostics")
	}
	video := silentTransportVideo(t, lifecycleVideo(t))
	closeHost, err := openSmokeHost()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeHost != nil {
			if err := closeHost(); err != nil {
				t.Error(err)
			}
		}
	}()
	v := newPreview(&VideoOptions{LibraryPath: os.Getenv("VIDEO_EDITOR_MPV_DLL")})
	defer func() {
		if !v.closing {
			if err := v.close(); err != nil {
				t.Error(err)
			}
		}
	}()
	h := &transportHarness{t: t, v: v}
	phase := func(name string) {
		fmt.Printf("LIFECYCLE_PHASE %s %s pid=%d resources=%d\n", time.Now().UTC().Format(time.RFC3339Nano), name, os.Getpid(), smokeResources())
		until := time.Now().Add(4 * time.Second)
		for time.Now().Before(until) {
			if closeHost == nil {
				time.Sleep(25 * time.Millisecond)
			} else {
				h.step()
			}
		}
	}
	phase("device-idle")
	v.Open(video)
	h.wait(func() bool { return v.controlsAvailable() && !v.state.Paused })
	v.player.SetPaused(true)
	h.wait(func() bool { return v.state.Paused })
	phase("loaded-paused")
	player := v.player
	player.Stop()
	h.wait(func() bool { return v.stopped })
	select {
	case <-player.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("unloaded player did not exit")
	}
	if smokeResources() != smokeUIResources {
		t.Fatal("video resources survived unload")
	}
	phase("unloaded-device-alive")
	if err := v.close(); err != nil {
		t.Fatal(err)
	}
	if err := closeHost(); err != nil {
		t.Fatal(err)
	}
	closeHost = nil
	if smokeResources() != 0 {
		t.Fatal("native resources survived device shutdown")
	}
	phase("device-closed")
}

func TestHostStartupFailureCleanup(t *testing.T) {
	defer smokeFailGraphics("")
	smokeFailGraphics("CreateRenderTargetView")
	err := Run(func() { t.Error("startup failure reached UI drawing") })
	if err == nil || !strings.Contains(err.Error(), "CreateRenderTargetView") || !strings.Contains(err.Error(), "0x887a0005") {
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
