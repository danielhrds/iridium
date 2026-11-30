//go:build native_smoke

package desktop

/*
#cgo CPPFLAGS: -I${SRCDIR}/../../.cache/native/mpv/include
#cgo CXXFLAGS: -DVIDEO_EDITOR_NATIVE_TESTS
#include <stdlib.h>
#include "native_windows.h"
#include "smoke_windows.h"
void host_test_fail(const char *operation, uint32_t result);
unsigned host_test_resources(void);
int host_test_multithread_protected(void);
int host_test_recovery_dialog(void);
void host_test_render_counts(uint64_t *frames, uint64_t *presents);
int host_test_cloak_hook_active(void);
uint32_t host_test_set_cloak(uintptr_t hwnd, int cloak);
void host_test_end_window(uintptr_t hwnd);
*/
import "C"

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"unsafe"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/videogeometry"
)

func smokeError() error { return errors.New(C.GoString(C.smoke_error())) }
func openSmokeHost() (func() error, error) {
	runtime.LockOSThread()
	context := imgui.CreateContext()
	close := func() error {
		remaining := C.host_close()
		imgui.DestroyContext()
		runtime.UnlockOSThread()
		if remaining != 0 {
			return fmt.Errorf("device final Release: %d", remaining)
		}
		return nil
	}
	if C.host_open(unsafe.Pointer(context.CData)) == 0 {
		err := nativeError()
		_ = close()
		return nil, err
	}
	if err := loadEmbeddedFonts(); err != nil {
		_ = close()
		return nil, err
	}
	return close, nil
}
func smokeWaitTimeout() uint32       { return uint32(C.host_wait_timeout()) }
func smokeEvents(timeout uint32) int { return int(C.host_events(C.uint(timeout))) }
func smokeFrame() int {
	if C.host_try_frame(1000) != 1 {
		return -1
	}
	return int(C.host_new_frame())
}
func smokePresent() error {
	imgui.Render()
	C.host_draw()
	if C.host_present() == 0 {
		return nativeError()
	}
	return nil
}
func smokeDraw() { imgui.Render(); C.host_draw() }
func smokePresentDrawn() error {
	if C.host_present() == 0 {
		return nativeError()
	}
	return nil
}
func smokeWindow(action, w, h int) { C.smoke_window(C.int(action), C.int(w), C.int(h)) }
func smokePixel(x, y int) uint32   { return uint32(C.smoke_pixel(C.int(x), C.int(y))) }
func smokePixels(video bool, points []image.Point) ([]uint32, error) {
	if len(points) == 0 {
		return nil, nil
	}
	native := make([]C.smoke_point, len(points))
	for i, point := range points {
		native[i] = C.smoke_point{x: C.int(point.X), y: C.int(point.Y)}
	}
	var target C.int
	if video {
		target = 1
	}
	pixels := make([]uint32, len(points))
	if C.smoke_pixels(target, &native[0], (*C.uint32_t)(unsafe.Pointer(&pixels[0])), C.int(len(points))) == 0 {
		return nil, errors.New("cannot read native D3D11 pixel samples")
	}
	return pixels, nil
}
func smokeCaptureBackbuffer() (*image.RGBA, error) {
	var w, h C.int
	need := int(C.smoke_capture_backbuffer(nil, 0, &w, &h))
	if need <= 0 || w <= 0 || h <= 0 {
		return nil, errors.New("backbuffer unavailable for capture")
	}
	img := image.NewRGBA(image.Rect(0, 0, int(w), int(h)))
	if C.smoke_capture_backbuffer((*C.uchar)(unsafe.Pointer(&img.Pix[0])), C.int(len(img.Pix)), &w, &h) == 0 {
		return nil, errors.New("failed to read backbuffer pixels")
	}
	return img, nil
}
func smokeDPI(dpi int)          { C.smoke_dpi(C.uint(dpi)) }
func smokeMouse(x, y, down int) { C.smoke_mouse(C.int(x), C.int(y), C.int(down)) }
func smokeHasCapture() bool     { return C.smoke_has_capture() != 0 }
func smokeLoseCapture() bool    { return C.smoke_lose_capture() != 0 }

type smokeMonitor struct {
	Bounds image.Rectangle
	Scale  float32
}

func smokeMonitors() []smokeMonitor {
	count := int(C.smoke_monitors(nil, 0))
	if count == 0 {
		return nil
	}
	native := make([]C.smoke_monitor, count)
	count = min(count, int(C.smoke_monitors(&native[0], C.int(count))))
	monitors := make([]smokeMonitor, count)
	for i, monitor := range native[:count] {
		monitors[i] = smokeMonitor{image.Rect(int(monitor.left), int(monitor.top), int(monitor.right), int(monitor.bottom)), float32(monitor.scale)}
	}
	return monitors
}
func smokePlaceWindow(bounds image.Rectangle) bool {
	return C.smoke_place_window(C.int(bounds.Min.X), C.int(bounds.Min.Y), C.int(bounds.Dx()), C.int(bounds.Dy())) != 0
}
func smokePreviewBounds() (videogeometry.Rect, videogeometry.Rect, bool) {
	var bounds [8]C.float
	ok := C.smoke_preview_bounds(&bounds[0]) != 0
	return videogeometry.Rect{Left: float64(bounds[0]), Top: float64(bounds[1]), Right: float64(bounds[2]), Bottom: float64(bounds[3])},
		videogeometry.Rect{Left: float64(bounds[4]), Top: float64(bounds[5]), Right: float64(bounds[6]), Bottom: float64(bounds[7])}, ok
}
func smokeTexture(w, h int, pixels []byte) (*imgui.TextureRef, error) {
	var data *C.uchar
	if len(pixels) > 0 {
		if w < 1 || h < 1 || len(pixels) != w*h*4 {
			return nil, errors.New("invalid RGBA buffer size")
		}
		data = (*C.uchar)(unsafe.Pointer(&pixels[0]))
	}
	if C.host_texture(C.int(w), C.int(h), data) == 0 {
		return nil, nativeError()
	}
	return imgui.NewTextureRefTextureID(imgui.TextureID(C.host_texture_id())), nil
}
func smokeReleaseTexture() { C.host_texture_release() }
func smokeWake()           { C.host_wake() }

const (
	smokeWindowResource uint32 = 64
	smokeUIResources    uint32 = 1 | 2 | 4 | 8 | smokeWindowResource // Device, context, swapchain, backbuffer, HWND.
	smokeVideoResources uint32 = 16 | 32                             // Texture and SRV.
)

func smokeDevice() uintptr   { return uintptr(C.host_device()) }
func smokeResources() uint32 { return uint32(C.host_test_resources()) }
func smokeWindowHandle() uintptr {
	return uintptr(C.host_window_handle())
}
func smokeRenderCounts() (frames, presents uint64) {
	var nativeFrames, nativePresents C.uint64_t
	C.host_test_render_counts(&nativeFrames, &nativePresents)
	return uint64(nativeFrames), uint64(nativePresents)
}
func smokeCloakHookActive() bool { return C.host_test_cloak_hook_active() != 0 }
func smokeCloseGraphics() uint32 { return uint32(C.host_close_graphics()) }
func smokeSetCloaked(hwnd uintptr, cloaked bool) error {
	var value C.int
	if cloaked {
		value = 1
	}
	if code := C.host_test_set_cloak(C.uintptr_t(hwnd), value); code != 0 {
		return fmt.Errorf("DWMWA_CLOAK: HRESULT 0x%08x", uint32(code))
	}
	return nil
}
func smokeEndWindow(hwnd uintptr) { C.host_test_end_window(C.uintptr_t(hwnd)) }
func smokeMultithreadProtected() bool {
	return C.host_test_multithread_protected() != 0
}
func smokeRecoveryDialog() bool { return C.host_test_recovery_dialog() != 0 }
func smokeCreateThumbnail() bool {
	pixel := [4]C.uchar{0, 0, 0, 255}
	id := C.host_thumbnail_create(1, 1, &pixel[0])
	if id == 0 {
		return false
	}
	C.host_thumbnail_release(id)
	return true
}
func smokeFailGraphics(operation string) {
	smokeFailGraphicsWith(operation, 0x887a0005)
}

func smokeFailGraphicsWith(operation string, result uint32) {
	name := C.CString(operation)
	defer C.free(unsafe.Pointer(name))
	C.host_test_fail(name, C.uint32_t(result))
}
func smokeSignal() uintptr         { return uintptr(C.signal_create()) }
func smokeSet(signal uintptr) bool { return C.signal_set(C.uintptr_t(signal)) != 0 }
func smokeWait(signal uintptr, timeout uint32) uint32 {
	return uint32(C.signal_wait(C.uintptr_t(signal), C.uint(timeout)))
}
func smokeCloseSignal(signal uintptr) bool { return C.signal_close(C.uintptr_t(signal)) != 0 }
func smokeFocus(focused bool) bool {
	var value C.int
	if focused {
		value = 1
	}
	return C.smoke_focus(value) != 0
}
func smokeDrop(first, second string) error {
	a := C.CString(first)
	defer C.free(unsafe.Pointer(a))
	var b *C.char
	if second != "" {
		b = C.CString(second)
		defer C.free(unsafe.Pointer(b))
	}
	if C.smoke_drop(a, b) == 0 {
		return errors.New("cannot construct native file drop")
	}
	return nil
}

type smokePlayerState struct {
	Idle, Video, Paused     bool
	Width, Height           int
	Decoder, Version, Error string
	Drops, DecoderDrops     int64
}
type smokeCommand struct{ action, value string }
type smokePlayer struct {
	handle   unsafe.Pointer
	signal   uintptr
	commands chan smokeCommand
	state    atomic.Value
	stop     atomic.Bool
	done     chan struct{}
}

func newSmokePlayer(dll string) (*smokePlayer, error) {
	if !filepath.IsAbs(dll) {
		return nil, errors.New("VIDEO_EDITOR_MPV_DLL must be absolute")
	}
	p := &smokePlayer{commands: make(chan smokeCommand, 4), done: make(chan struct{})}
	p.state.Store(smokePlayerState{})
	ready := make(chan error, 1)
	go p.worker(dll, ready)
	if err := <-ready; err != nil {
		<-p.done
		return nil, err
	}
	return p, nil
}
func (p *smokePlayer) snapshot() smokePlayerState { return p.state.Load().(smokePlayerState) }
func (p *smokePlayer) request(action, value string) error {
	select {
	case p.commands <- smokeCommand{action, value}:
		C.signal_set(C.uintptr_t(p.signal))
		return nil
	default:
		return errors.New("smoke command queue is full")
	}
}
func (p *smokePlayer) close() { p.stop.Store(true); C.signal_set(C.uintptr_t(p.signal)); <-p.done }
func (p *smokePlayer) worker(dll string, ready chan<- error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(p.done)
	file, err := os.Open(dll)
	if err != nil {
		ready <- fmt.Errorf("open pinned libmpv DLL: %w", err)
		return
	}
	digest := sha256.New()
	_, hashErr := io.Copy(digest, file)
	closeErr := file.Close()
	if err := errors.Join(hashErr, closeErr); err != nil {
		ready <- err
		return
	}
	if fmt.Sprintf("%x", digest.Sum(nil)) != "04e4d27dc385dc18ddd93fbe69c75e635b864f3c6ec53a9122df54c2f7842f4a" {
		ready <- errors.New("libmpv DLL SHA256 differs from the pinned migration input")
		return
	}
	path := C.CString(dll)
	loaded := C.smoke_load(path)
	C.free(unsafe.Pointer(path))
	defer C.smoke_library_close()
	if loaded == 0 {
		ready <- smokeError()
		return
	}
	p.handle = C.smoke_player_create()
	if p.handle == nil {
		ready <- errors.New("mpv_create returned nil")
		return
	}
	defer func() {
		C.smoke_player_destroy(p.handle)
		if p.signal != 0 {
			C.signal_close(C.uintptr_t(p.signal))
		}
	}()
	options := [][2]string{{"config", "no"}, {"terminal", "no"}, {"vo", "libmpv"}, {"hwdec", "d3d11va"}, {"video-rotate", "no"}, {"keepaspect", "no"}, {"idle", "yes"}, {"keep-open", "yes"}, {"pause", "yes"}, {"mute", "yes"}, {"osc", "no"}, {"input-default-bindings", "no"}, {"demuxer-max-bytes", "64MiB"}, {"demuxer-max-back-bytes", "16MiB"}}
	for _, option := range options {
		name, value := C.CString(option[0]), C.CString(option[1])
		code := C.smoke_option(p.handle, name, value)
		C.free(unsafe.Pointer(name))
		C.free(unsafe.Pointer(value))
		if code < 0 {
			ready <- smokeError()
			return
		}
	}
	p.signal = smokeSignal()
	if p.signal == 0 {
		ready <- errors.New("CreateEventW failed")
		return
	}
	if C.smoke_initialize(p.handle, C.uintptr_t(p.signal)) < 0 {
		ready <- smokeError()
		return
	}
	ready <- nil
	var state C.smoke_state
	for !p.stop.Load() {
		select {
		case command := <-p.commands:
			state.error = 0
			if command.action == "load" {
				info, err := os.Stat(command.value)
				if err != nil || !info.Mode().IsRegular() {
					p.state.Store(smokePlayerState{Error: fmt.Sprintf("invalid local input: %s", command.value)})
					C.host_wake()
					continue
				}
			}
			name, value := C.CString(command.action), C.CString(command.value)
			code := C.smoke_command(p.handle, name, value)
			C.free(unsafe.Pointer(name))
			C.free(unsafe.Pointer(value))
			if code < 0 {
				p.state.Store(smokePlayerState{Error: smokeError().Error()})
				C.host_wake()
				continue
			}
		default:
		}
		changed := C.smoke_poll(p.handle, &state)
		s := smokePlayerState{Idle: state.idle != 0, Video: state.vo != 0, Paused: state.paused != 0, Width: int(state.width), Height: int(state.height), Decoder: C.GoString(&state.decoder[0]), Version: C.GoString(&state.version[0]), Drops: int64(state.drops), DecoderDrops: int64(state.decoder_drops)}
		if state.error < 0 {
			s.Error = smokeError().Error()
		}
		p.state.Store(s)
		if changed > 0 {
			C.host_wake()
		}
		if len(p.commands) == 0 {
			C.signal_wait(C.uintptr_t(p.signal), ^C.uint(0))
		}
	}
}
func (p *smokePlayer) attach() error {
	if C.smoke_attach(p.handle) < 0 {
		return smokeError()
	}
	return nil
}
func smokeDetach() { C.smoke_detach() }
func smokeRender(discard bool) (bool, error) {
	var skip C.int
	if discard {
		skip = 1
	}
	code := C.smoke_render(skip)
	if code < 0 {
		return false, smokeError()
	}
	return code > 0, nil
}
func smokeSwap() { C.smoke_report_swap() }
