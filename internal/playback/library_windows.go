package playback

/*
#include <stdlib.h>
#include "native_windows.h"
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"
	"unsafe"
)

var ErrLibraryClosed = errors.New("libmpv library is closed")

type Library struct {
	path         string
	mu           sync.Mutex
	module       uintptr
	resolvedPath string
	loading      chan struct{}
	users        int
	closed       bool
	// opened, verified and loaded are how long opening, verifying (opening included) and mapping
	// the DLL took when it was loaded.
	opened, verified, loaded time.Duration
}

func NewLibrary(path string) *Library { return &Library{path: path} }

// Preload verifies and maps the shared library in the background so a player created after
// window initialization does not wait for disk I/O. The module stays mapped until Close.
func (library *Library) Preload(ctx context.Context) {
	if _, err := library.acquire(ctx); err == nil {
		_ = library.release()
	}
}

func (library *Library) acquire(ctx context.Context) (string, error) {
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		library.mu.Lock()
		if library.closed {
			library.mu.Unlock()
			return "", ErrLibraryClosed
		}
		if library.module != 0 {
			library.users++
			path := library.resolvedPath
			library.mu.Unlock()
			return path, nil
		}
		if library.loading != nil {
			ready := library.loading
			library.mu.Unlock()
			select {
			case <-ready:
				continue
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		library.loading = make(chan struct{})
		library.mu.Unlock()

		path, err := libraryPath(library.path)
		started := time.Now()
		var opened time.Duration
		if err == nil {
			var file *os.File
			file, err = openLibraryFile(path)
			opened = time.Since(started)
			if err == nil {
				err = verifyLibraryFile(ctx, file)
				file.Close()
			}
		}
		verified := time.Since(started)
		var module uintptr
		if err == nil {
			module, err = loadLibrary(path)
		}
		loaded := time.Since(started) - verified
		if err == nil {
			err = ctx.Err()
		}
		library.mu.Lock()
		if library.closed {
			err = errors.Join(err, ErrLibraryClosed)
		}
		if err == nil {
			library.module = module
			library.resolvedPath = path
			library.opened, library.verified, library.loaded = opened, verified, loaded
			library.users++
			module = 0
		}
		close(library.loading)
		library.loading = nil
		library.mu.Unlock()
		if module != 0 {
			err = errors.Join(err, releaseLibrary(module))
		}
		return path, err
	}
}

// loadTimes reports how long opening, verifying and loading the DLL took when it was loaded.
func (library *Library) loadTimes() (opened, verified, loaded time.Duration) {
	library.mu.Lock()
	defer library.mu.Unlock()
	return library.opened, library.verified, library.loaded
}

func (library *Library) release() error {
	library.mu.Lock()
	library.users--
	module := library.takeClosedModule()
	library.mu.Unlock()
	return releaseLibrary(module)
}

func (library *Library) Close() error {
	library.mu.Lock()
	library.closed = true
	module := library.takeClosedModule()
	library.mu.Unlock()
	return releaseLibrary(module)
}

func (library *Library) takeClosedModule() uintptr {
	if !library.closed || library.users != 0 {
		return 0
	}
	module := library.module
	library.module = 0
	return module
}

func loadLibrary(path string) (uintptr, error) {
	name := C.CString(path)
	defer C.free(unsafe.Pointer(name))
	var message [256]C.char
	module := uintptr(C.video_library_open(name, &message[0], C.int(len(message))))
	if module == 0 {
		return 0, errors.New(C.GoString(&message[0]))
	}
	return module, nil
}

func releaseLibrary(module uintptr) error {
	if code := C.video_library_close(C.uintptr_t(module)); code != 0 {
		return fmt.Errorf("close libmpv library: Win32 %d", code)
	}
	return nil
}
