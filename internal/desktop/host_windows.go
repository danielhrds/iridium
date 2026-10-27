package desktop

/*
#cgo CPPFLAGS: -I${SRCDIR}/../../.cache/native/cimgui-go/cwrappers/imgui -I${SRCDIR}/../../.cache/native/cimgui-go/cwrappers/imgui/backends -DIMGUI_USE_WCHAR32 -DIMGUI_DISABLE_OBSOLETE_FUNCTIONS
#cgo CXXFLAGS: -std=c++17 -O2
#cgo LDFLAGS: -ld3d11 -ldxgi -ld3dcompiler -ldwmapi -lgdi32 -limm32 -luser32 -static-libgcc -static-libstdc++
#include "native_windows.h"
*/
import "C"

import (
	"errors"
	"fmt"
	"runtime"
	"sync/atomic"
	"unsafe"

	"github.com/AllenDang/cimgui-go/imgui"
)

var running atomic.Bool
var resizeFrame func()

//export desktop_resize_frame
func desktop_resize_frame() {
	if resizeFrame != nil {
		resizeFrame()
	}
}

func nativeError() error { return errors.New(C.GoString(C.host_error())) }

// Run owns Win32, ImGui and D3D11 calls on one OS thread until the window closes.
// draw constructs Go widgets on that thread and must not block on I/O or player work.
func Run(draw func()) (err error) {
	if !running.CompareAndSwap(false, true) {
		return errors.New("desktop host is already running")
	}
	defer running.Store(false)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	context := imgui.CreateContext()
	defer imgui.DestroyContext()
	defer func() {
		if remaining := C.host_close(); remaining != 0 {
			err = errors.Join(err, fmt.Errorf("D3D11 device retained %d references on shutdown", remaining))
		}
	}()
	if C.host_open(unsafe.Pointer(context.CData)) == 0 {
		return nativeError()
	}
	if uintptr(C.host_context()) != uintptr(unsafe.Pointer(imgui.CurrentContext().CData)) {
		return errors.New("Go/native ImGui context identity mismatch")
	}
	render := func() {
		if err != nil {
			return
		}
		switch C.host_new_frame() {
		case -1:
			err = nativeError()
			return
		case 0:
			return
		}
		imgui.NewFrame()
		draw()
		imgui.Render()
		C.host_draw()
		if C.host_present() == 0 {
			err = nativeError()
		}
	}
	resizeFrame = render
	defer func() { resizeFrame = nil }()
	redraw := 3
	for err == nil {
		var timeout C.uint
		if redraw == 0 {
			timeout = C.host_wait_timeout()
		}
		events := C.host_events(timeout)
		if events == -2 {
			return nativeError()
		}
		if events == -1 {
			break
		}
		if events > 0 {
			redraw = 3
		}
		if redraw == 0 && timeout != 50 {
			continue
		}
		if redraw > 0 {
			redraw--
		}
		render()
	}
	return err
}
