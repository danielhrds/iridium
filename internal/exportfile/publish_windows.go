package exportfile

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

var moveFileEx = syscall.NewLazyDLL("kernel32.dll").NewProc("MoveFileExW")

func publish(candidate, destination string) error {
	from, err := extendedPath(candidate)
	if err != nil {
		return err
	}
	to, err := extendedPath(destination)
	if err != nil {
		return err
	}
	// Zero flags forbid both replacement and a cross-volume copy fallback.
	moved, _, err := moveFileEx.Call(uintptr(unsafe.Pointer(from)), uintptr(unsafe.Pointer(to)), 0)
	if moved == 0 {
		return &os.LinkError{Op: "move", Old: candidate, New: destination, Err: err}
	}
	return nil
}

func extendedPath(path string) (*uint16, error) {
	path, err := extendedName(path)
	if err != nil {
		return nil, err
	}
	return syscall.UTF16PtrFromString(path)
}

func extendedName(path string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(path, `\\?\`) && !strings.HasPrefix(path, `\\.\`) {
		if strings.HasPrefix(path, `\\`) {
			path = `\\?\UNC\` + path[2:]
		} else {
			path = `\\?\` + path
		}
	}
	return path, nil
}
