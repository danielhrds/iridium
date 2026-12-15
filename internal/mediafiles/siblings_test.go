package mediafiles

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestSiblingsOrderByModificationTime(t *testing.T) {
	dir := t.TempDir()
	base := time.Date(2026, 12, 9, 21, 0, 0, 0, time.UTC)
	write := func(name string, offset time.Duration) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, base, base.Add(offset)); err != nil {
			t.Fatal(err)
		}
		return path
	}
	newest := write("a-newest.mp4", 3*time.Minute)
	oldest := write("z-oldest.MKV", 0)
	tieB := write("b-tie.mov", time.Minute)
	tieA := write("a-tie.webm", time.Minute)
	write("notes.txt", 2*time.Minute)
	if err := os.Mkdir(filepath.Join(dir, "folder.mp4"), 0o700); err != nil {
		t.Fatal(err)
	}

	got, index, err := Siblings(tieB)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{oldest, tieA, tieB, newest}
	if !slices.Equal(got, want) {
		t.Fatalf("siblings = %v, want %v", got, want)
	}
	if index != 2 {
		t.Fatalf("index = %d, want 2", index)
	}
	if _, index, _ := Siblings(filepath.Join(dir, "missing.mp4")); index != -1 {
		t.Fatalf("missing file index = %d", index)
	}
}

func TestIsVideo(t *testing.T) {
	for path, want := range map[string]bool{"a.MP4": true, "b.mkv": true, "c.txt": false, "d": false, "e.irid": false} {
		if IsVideo(path) != want {
			t.Errorf("IsVideo(%q) = %t", path, !want)
		}
	}
}
