package exportfile

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestResolveDestination(t *testing.T) {
	dir := t.TempDir()
	existing := filepath.Join(dir, "existing.mp4")
	if err := os.WriteFile(existing, []byte("preserve existing data"), 0600); err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(dir, "folder.mp4")
	if err := os.Mkdir(directory, 0700); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, path string
		cause      error
	}{
		{"empty", "", nil},
		{"wrong extension", filepath.Join(dir, "output.mkv"), nil},
		{"existing file", existing, os.ErrExist},
		{"existing directory", directory, os.ErrExist},
		{"missing folder", filepath.Join(dir, "missing", "output.mp4"), os.ErrNotExist},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := ResolveDestination(test.path, ".mp4"); err == nil || (test.cause != nil && !errors.Is(err, test.cause)) {
				t.Fatalf("expected rejection with cause %v, got %v", test.cause, err)
			}
		})
	}
	path := filepath.Join(dir, "export espaço 試験.MP4")
	if resolved, err := ResolveDestination(path, ".mp4"); err != nil || resolved != path {
		t.Fatalf("destination: %q, %v", resolved, err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("destination was created during inspection: %v", err)
	}
	if data, err := os.ReadFile(existing); err != nil || string(data) != "preserve existing data" {
		t.Fatalf("existing data changed: %q, %v", data, err)
	}
}

func TestPublishPreservesFilesOnFailure(t *testing.T) {
	for _, kind := range []string{"existing file", "existing directory", "missing folder", "missing candidate"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			candidate := filepath.Join(dir, "candidate.mp4")
			destination := filepath.Join(dir, "output.mp4")
			if kind != "missing candidate" {
				if err := os.WriteFile(candidate, []byte("completed candidate"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			switch kind {
			case "existing file":
				if err := os.WriteFile(destination, []byte("existing export"), 0600); err != nil {
					t.Fatal(err)
				}
			case "existing directory":
				if err := os.Mkdir(destination, 0700); err != nil {
					t.Fatal(err)
				}
			case "missing folder":
				destination = filepath.Join(dir, "missing", "output.mp4")
			}
			if err := Publish(candidate, destination); err == nil {
				t.Fatal("unsafe publication succeeded")
			}
			if kind != "missing candidate" {
				if data, err := os.ReadFile(candidate); err != nil || string(data) != "completed candidate" {
					t.Fatalf("failed publication changed candidate: %q, %v", data, err)
				}
			}
			switch kind {
			case "existing file":
				if data, err := os.ReadFile(destination); err != nil || string(data) != "existing export" {
					t.Fatalf("existing output changed: %q, %v", data, err)
				}
			case "existing directory":
				if info, err := os.Stat(destination); err != nil || !info.IsDir() {
					t.Fatalf("existing directory changed: %v", err)
				}
			default:
				if _, err := os.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("partial output was published: %v", err)
				}
			}
		})
	}
}

func TestConcurrentPublicationHasOneWinner(t *testing.T) {
	dir := t.TempDir()
	destination := filepath.Join(dir, "export espaço 試験.mp4")
	type outcome struct {
		candidate string
		identity  os.FileInfo
		err       error
	}
	start := make(chan struct{})
	results := make(chan outcome, 2)
	for _, name := range []string{"first.mp4", "second.mp4"} {
		candidate := filepath.Join(dir, name)
		if err := os.WriteFile(candidate, []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		file, err := os.Open(candidate)
		if err != nil {
			t.Fatal(err)
		}
		identity, statErr := file.Stat()
		if err := errors.Join(statErr, file.Close()); err != nil {
			t.Fatal(err)
		}
		go func() {
			<-start
			results <- outcome{candidate, identity, Publish(candidate, destination)}
		}()
	}
	close(start)
	winners := 0
	for range 2 {
		result := <-results
		if result.err == nil {
			winners++
			info, err := os.Stat(destination)
			if err != nil || !os.SameFile(result.identity, info) {
				t.Errorf("publication did not preserve the candidate's identity: %v", err)
			}
			if data, err := os.ReadFile(destination); err != nil || string(data) != filepath.Base(result.candidate) {
				t.Errorf("published data changed: %q, %v", data, err)
			}
		} else {
			if !errors.Is(result.err, os.ErrExist) {
				t.Errorf("expected destination collision, got %v", result.err)
			}
			if data, err := os.ReadFile(result.candidate); err != nil || string(data) != filepath.Base(result.candidate) {
				t.Errorf("losing candidate changed: %q, %v", data, err)
			}
		}
	}
	if winners != 1 {
		t.Fatalf("expected one completed export, got %d", winners)
	}
}
