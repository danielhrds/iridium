//go:build linux || darwin || freebsd || openbsd || netbsd || dragonfly

package preferences

import (
	"os"
	"syscall"
)

func openSettings(path string) (*os.File, error) { return os.Open(path) }

func lockStore(path string) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}
