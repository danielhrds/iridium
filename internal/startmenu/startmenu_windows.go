// Package startmenu adds an Iridium shortcut to the current user's Start menu, which also makes
// Windows Search find the app. It only writes in the per-user Programs folder; nothing needs
// elevation.
package startmenu

/*
#cgo CXXFLAGS: -std=c++17
#cgo LDFLAGS: -lole32 -lshell32 -lshlwapi -luuid
#include "startmenu_windows.h"
*/
import "C"

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

// shortcutName is the file name, and so the name shown in the Start menu and in search results.
const shortcutName = "Iridium.lnk"

// ErrForeign reports a file with the shortcut's name that this package did not create.
var ErrForeign = errors.New("a different shortcut named Iridium is already in the Start menu")

// Status reports whether the Start menu has Iridium's shortcut, and whether it starts exe.
func Status(exe string) (installed, current bool, err error) {
	directory, err := folder()
	if err != nil {
		return false, false, err
	}
	return status(directory, exe)
}

// Add creates the shortcut for exe, or points an existing Iridium shortcut at exe.
func Add(exe string) error {
	directory, err := folder()
	if err != nil {
		return err
	}
	return add(directory, exe)
}

// Remove deletes Iridium's shortcut. A file with the same name that it did not create is kept.
func Remove() error {
	directory, err := folder()
	if err != nil {
		return err
	}
	return remove(directory)
}

func folder() (string, error) {
	var path *C.wchar_t
	var length C.size_t
	result := C.startmenu_folder(&path, &length)
	defer C.startmenu_free(path)
	if err := shellError("find the Start menu folder", result); err != nil {
		return "", err
	}
	directory := syscall.UTF16ToString(unsafe.Slice((*uint16)(unsafe.Pointer(path)), int(length)))
	if !filepath.IsAbs(directory) {
		return "", errors.New("Windows returned an invalid Start menu folder")
	}
	return directory, nil
}

// read returns the target of the owned shortcut at path. It returns os.ErrNotExist when there is
// no file and ErrForeign when the file is not a shortcut this package wrote.
func read(path string) (string, error) {
	file, err := wide(path)
	if err != nil {
		return "", err
	}
	var target [4096]uint16
	result := C.startmenu_read(file, (*C.wchar_t)(unsafe.Pointer(&target[0])), C.size_t(len(target)))
	if result == 1 {
		return "", ErrForeign
	}
	if err := shellError("read the Start menu shortcut", result); err != nil {
		return "", err
	}
	return syscall.UTF16ToString(target[:]), nil
}

func status(directory, exe string) (installed, current bool, err error) {
	target, err := read(filepath.Join(directory, shortcutName))
	switch {
	case errors.Is(err, os.ErrNotExist):
		return false, false, nil
	case errors.Is(err, ErrForeign):
		return false, false, nil
	case err != nil:
		return false, false, err
	}
	return true, strings.EqualFold(filepath.Clean(target), filepath.Clean(exe)), nil
}

func add(directory, exe string) error {
	if !filepath.IsAbs(exe) {
		return errors.New("the executable path must be absolute")
	}
	path := filepath.Join(directory, shortcutName)
	if _, err := read(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return err
	}
	// Build the link in an isolated sibling directory, then move it into place in one step.
	temporary, err := os.MkdirTemp(directory, ".iridium-*")
	if err != nil {
		return err
	}
	defer os.Remove(temporary)
	candidate := filepath.Join(temporary, shortcutName)
	defer os.Remove(candidate)
	file, err := wide(candidate)
	if err != nil {
		return err
	}
	target, err := wide(exe)
	if err != nil {
		return err
	}
	working, err := wide(filepath.Dir(exe))
	if err != nil {
		return err
	}
	if err := shellError("create the Start menu shortcut", C.startmenu_write(file, target, working)); err != nil {
		return err
	}
	return os.Rename(candidate, path)
}

func remove(directory string) error {
	file, err := wide(filepath.Join(directory, shortcutName))
	if err != nil {
		return err
	}
	result := C.startmenu_remove(file)
	if result == 1 {
		return ErrForeign
	}
	return shellError("remove the Start menu shortcut", result)
}

func wide(value string) (*C.wchar_t, error) {
	p, err := syscall.UTF16PtrFromString(value)
	return (*C.wchar_t)(unsafe.Pointer(p)), err
}

func shellError(action string, result C.long) error {
	code := uint32(result)
	if code&0x80000000 == 0 {
		return nil
	}
	if code&0xffff0000 == 0x80070000 {
		return fmt.Errorf("%s: %w", action, syscall.Errno(code&0xffff))
	}
	return fmt.Errorf("%s: HRESULT 0x%08x", action, code)
}
