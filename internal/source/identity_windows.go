package source

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// FileIdentity describes a file version without reading its contents.
func FileIdentity(ctx context.Context, path string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("source must be a regular file")
	}
	var identity syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(syscall.Handle(file.Fd()), &identity); err != nil {
		return "", fmt.Errorf("identify source: %w", err)
	}
	return fmt.Sprintf("%q|%08x:%08x%08x|%08x%08x|%08x%08x",
		filepath.Clean(path), identity.VolumeSerialNumber, identity.FileIndexHigh, identity.FileIndexLow,
		identity.FileSizeHigh, identity.FileSizeLow, identity.LastWriteTime.HighDateTime, identity.LastWriteTime.LowDateTime), nil
}
