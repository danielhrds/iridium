package exportfile

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestWindowsDestinationNames(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"NUL", "CON", "video.mp4:stream.mp4"} {
		if _, err := ResolveDestination(filepath.Join(dir, name), ".mp4"); err == nil || !strings.Contains(err.Error(), "ordinary filename") {
			t.Errorf("expected filename rejection for %s: %v", name, err)
		}
	}
}

func TestWindowsPublicationWithLongPaths(t *testing.T) {
	dir := t.TempDir()
	for len(dir) < 300 {
		dir = filepath.Join(dir, strings.Repeat("folder", 10))
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	candidate := filepath.Join(dir, "candidate.mp4")
	if err := os.WriteFile(candidate, []byte("complete export"), 0600); err != nil {
		t.Fatal(err)
	}
	destination, err := ResolveDestination(filepath.Join(dir, "export espaço 試験.mp4"), ".mp4")
	if err != nil {
		t.Fatal(err)
	}
	if err := Publish(candidate, destination); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(destination); err != nil || string(data) != "complete export" {
		t.Fatalf("published data: %q, %v", data, err)
	}
	if _, err := os.Lstat(candidate); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("candidate was not moved: %v", err)
	}
}

func TestWindowsPublicationSharingFailure(t *testing.T) {
	dir := t.TempDir()
	candidate := filepath.Join(dir, "candidate.mp4")
	destination := filepath.Join(dir, "output.mp4")
	if err := os.WriteFile(candidate, []byte("complete export"), 0600); err != nil {
		t.Fatal(err)
	}
	path, err := syscall.UTF16PtrFromString(candidate)
	if err != nil {
		t.Fatal(err)
	}
	file, err := syscall.CreateFile(path, syscall.GENERIC_READ, syscall.FILE_SHARE_READ, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	publicationErr := Publish(candidate, destination)
	closeErr := syscall.CloseHandle(file)
	const errorSharingViolation syscall.Errno = 32
	if !errors.Is(publicationErr, errorSharingViolation) {
		t.Fatalf("expected sharing failure: %v", publicationErr)
	}
	if closeErr != nil {
		t.Fatal(closeErr)
	}
	if _, err := os.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed publication left an output: %v", err)
	}
	if err := Publish(candidate, destination); err != nil {
		t.Fatalf("could not publish after releasing file: %v", err)
	}
}
