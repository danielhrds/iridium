package desktop

/*
#cgo CPPFLAGS: -I${SRCDIR}/../../.cache/native/cimgui-go/cwrappers/imgui -I${SRCDIR}/../../.cache/native/cimgui-go/cwrappers/imgui/backends -DIMGUI_USE_WCHAR32 -DIMGUI_DISABLE_OBSOLETE_FUNCTIONS
#cgo CXXFLAGS: -std=c++17 -O2
#cgo LDFLAGS: -ld3d11 -ldxgi -ld3dcompiler -ldwmapi -ldwrite -lgdi32 -limm32 -luser32 -lole32 -lshell32 -luuid -static-libgcc -static-libstdc++
#include <stdlib.h>
#include "native_windows.h"
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/playback"
	"video-editor/internal/preferences"
)

var running atomic.Bool
var resizeFrame func()

//export desktop_resize_frame
func desktop_resize_frame() {
	if resizeFrame != nil {
		resizeFrame()
	}
}

type deviceLostError struct{ message string }

func (e deviceLostError) Error() string { return e.message }

func nativeError() error {
	message := C.GoString(C.host_error())
	if C.host_graphics_lost() != 0 {
		return deviceLostError{message: message}
	}
	return errors.New(message)
}
func windowFocused() bool { return C.host_focused() != 0 }
func requestRedraw()      { C.host_wake() }

// ReportFatal shows err in a blocking dialog because GUI-subsystem builds have no visible stderr.
func ReportFatal(err error) {
	message := C.CString(err.Error())
	defer C.free(unsafe.Pointer(message))
	C.host_fatal_message(message)
}

// Run owns Win32, ImGui and D3D11 calls on one OS thread until the window closes.
// draw constructs Go widgets on that thread and must not block on I/O or player work.
func Run(draw func()) (err error) {
	return run(nil, func(*Preview) { draw() })
}

func RunVideo(options VideoOptions, draw func(*Preview)) error {
	return run(&options, draw)
}

func run(options *VideoOptions, draw func(*Preview)) (err error) {
	if !running.CompareAndSwap(false, true) {
		return errors.New("desktop host is already running")
	}
	defer running.Store(false)
	var windowAt time.Time
	if os.Getenv("VIDEO_EDITOR_DIAGNOSTICS") == "1" {
		windowAt = time.Now()
	}
	if options != nil && options.PreferencesPath != "" {
		options.preferences = preferences.Open(options.PreferencesPath, requestRedraw)
		defer func() {
			options.preferences.Close()
			select {
			case <-options.preferences.Done():
				state := options.preferences.Snapshot()
				if state.Processed > 0 && state.Error != "" {
					err = errors.Join(err, fmt.Errorf("save preferences: %s", state.Error))
				}
			case <-time.After(5 * time.Second):
				err = errors.Join(err, errors.New("preferences did not finish saving"))
			}
		}()
	}
	var preloadCancel context.CancelFunc
	var preloadDone chan struct{}
	var preloadedLibrary *playback.Library
	if options != nil && options.MediaPath != "" && options.sharedLibrary == nil {
		// Overlap libmpv verification/mapping with D3D11/ImGui window startup.
		var preloadCtx context.Context
		preloadCtx, preloadCancel = context.WithCancel(context.Background())
		preloadDone = make(chan struct{})
		preloadedLibrary = playback.NewLibrary(options.LibraryPath)
		options.sharedLibrary = preloadedLibrary
		go func() {
			defer close(preloadDone)
			preloadedLibrary.Preload(preloadCtx)
		}()
	}
	defer func() {
		if preloadCancel != nil {
			preloadCancel()
			<-preloadDone
		}
		if preloadedLibrary != nil {
			err = errors.Join(err, preloadedLibrary.Close())
		}
	}()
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
	if err := loadEmbeddedFonts(); err != nil {
		return err
	}
	mediaAt := time.Time{}
	if !windowAt.IsZero() && options != nil && options.MediaPath != "" {
		mediaAt = time.Now()
	}
	preview := newPreview(options)
	// Preview now owns preloadedLibrary and closes it in preview.close().
	preloadedLibrary = nil
	if !windowAt.IsZero() {
		preview.startDiagnostics()
		preview.diagnostic.windowAt, preview.diagnostic.mediaAt = windowAt, mediaAt
	}
	defer func() { err = errors.Join(err, preview.close()) }()
	defer func() {
		if preloadCancel != nil {
			preloadCancel()
			<-preloadDone
			preloadCancel = nil
		}
	}()
	rendering := false
	frameAvailable := true
	render := func() {
		if err != nil || rendering {
			return
		}
		rendering = true
		defer func() { rendering = false }()
		trace := preview.compositionTrace()
		if trace != nil {
			trace.frame = previewCompositionFrame{}
			trace.checkpoint = trace.now()
		}
		frame := C.host_new_frame()
		if trace != nil {
			trace.frame.SetupNS = trace.advance()
		}
		if pending := preview.deviceRecovery; pending != nil && frame > 0 && !frameAvailable {
			pending.deadline = time.Now().Add(deviceRecoveryTimeout)
		}
		frameAvailable = frame > 0
		if frame < 0 {
			err = nativeError()
			return
		}
		preview.update(!frameAvailable)
		if lost, ok := preview.failure.(deviceLostError); ok {
			err = lost
			return
		}
		if pending := preview.deviceRecovery; pending != nil {
			err = errors.Join(pending.err, preview.failure)
			if err != nil {
				return
			}
		}
		if !frameAvailable {
			if C.host_graphics_lost() != 0 {
				err = nativeError()
			}
			return
		}
		if trace != nil {
			trace.frame.UpdateNS = trace.advance()
		}
		preview.beginFrame()
		draw(preview)
		if preview.diagnostic.open || preview.diagnostic.toggle {
			preview.drawDiagnostics()
		}
		preview.drawProxyConfirmation()
		preview.drawExitPrompt()
		if trace != nil {
			trace.frame.WidgetsNS = trace.advance()
		}
		imgui.Render()
		if trace != nil {
			trace.frame.ImGuiNS = trace.advance()
		}
		C.host_draw()
		if trace != nil {
			trace.frame.SubmitNS = trace.advance()
		}
		presented := C.host_present()
		if trace != nil {
			trace.frame.PresentNS = trace.advance()
			trace.frame.PresentedNS = trace.checkpoint
		}
		if presented == 0 {
			err = nativeError()
		} else {
			preview.presented()
			if trace != nil {
				if previewCompositionEnabled && trace == previewComposition && preview.diagnostic.trace != nil {
					started := trace.now()
					preview.recordDiagnostics(trace.frame)
					trace.frame.DiagnosticNS = time.Duration(trace.now() - started)
				}
				trace.record(trace.frame)
			}
		}
	}
	resizeFrame = func() {
		if err != nil || rendering {
			return
		}
		switch C.host_try_frame(0) {
		case -1:
			err = nativeError()
		case 1:
			render()
		}
	}
	defer func() { resizeFrame = nil }()
	redraw := 3
	for !preview.exit.approved {
		if err != nil {
			var lost deviceLostError
			if preview.deviceRecovery == nil && !errors.As(err, &lost) {
				break
			}
			reopened := preview.handleDeviceLoss(err)
			err = nil
			if !reopened {
				break
			}
			redraw = 3
			continue
		}
		var recoveryWait time.Duration
		if pending := preview.deviceRecovery; pending != nil && frameAvailable {
			recoveryWait = time.Until(pending.deadline)
			if recoveryWait <= 0 {
				err = errors.New("timed out restoring the preview after graphics device loss")
				continue
			}
		}
		preview.pickFile()
		if preview.redrawNextFrame {
			preview.redrawNextFrame = false
			redraw = max(redraw, 1)
		}
		// ImGui may spread one OS input burst over more than three frames.
		if redraw == 0 && frameAvailable && context.InputEventsQueue().Size > 0 {
			redraw = 1
		}
		timeout := C.uint(C.HOST_WAIT_INFINITE)
		timerFrame := false
		if redraw == 0 {
			timeout = C.host_wait_timeout()
			if (frameAvailable && preview.repeatingTransportKey()) || preview.importedAudio.tail.playing() {
				timeout = min(timeout, 50)
			}
			timerFrame = timeout != C.HOST_WAIT_INFINITE
		}
		if recoveryWait > 0 {
			timeout = min(timeout, C.uint((recoveryWait+time.Millisecond-1)/time.Millisecond))
		}
		var pending C.int
		if redraw != 0 {
			pending = 1
		}
		events := C.host_wait_events(timeout, pending)
		if err != nil {
			continue
		}
		if events == -2 {
			err = nativeError()
			continue
		}
		if events == -1 || C.host_take_close_request() != 0 && preview.requestClose() {
			break
		}
		if events&C.HOST_MESSAGES != 0 {
			redraw = 3
		}
		if events&C.HOST_DIAGNOSTICS != 0 {
			preview.diagnostic.toggle = true
		}
		if redraw == 0 && !timerFrame {
			continue
		}
		if events&C.HOST_FRAME_AVAILABLE == 0 {
			redraw = max(redraw, 1)
			continue
		}
		if redraw > 0 {
			redraw--
		}
		render()
	}
	return err
}
