package exportfile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func ResolveDestination(path, extension string) (string, error) {
	path, err := resolvePath(path, extension)
	if err != nil {
		return "", err
	}
	if _, err := os.Lstat(path); err == nil {
		return "", destinationExists(path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("inspect export destination: %w", err)
	}
	return path, nil
}

func resolvePath(path, extension string) (string, error) {
	if path == "" {
		return "", errors.New("choose an export destination")
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve export destination: %w", err)
	}
	if !filepath.IsLocal(filepath.Base(path)) {
		return "", errors.New("destination must be an ordinary filename")
	}
	if !strings.EqualFold(filepath.Ext(path), extension) {
		return "", fmt.Errorf("destination extension must be %s", extension)
	}
	parent, err := os.Stat(filepath.Dir(path))
	if err != nil {
		return "", fmt.Errorf("inspect destination folder: %w", err)
	}
	if !parent.IsDir() {
		return "", errors.New("destination parent must be a folder")
	}
	return path, nil
}

func destinationExists(path string) error {
	return fmt.Errorf("destination %q already exists; choose a new filename: %w", path, os.ErrExist)
}

// The candidate must be a validated temporary output on the destination volume.
func Publish(candidate, destination string) error {
	if err := publish(candidate, destination); err != nil {
		return fmt.Errorf("cannot publish export without overwriting: %w", err)
	}
	return nil
}
