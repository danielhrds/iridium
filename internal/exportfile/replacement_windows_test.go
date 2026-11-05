package exportfile

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestOverwritePublishesOnlyAfterValidation(t *testing.T) {
	dir := t.TempDir()
	path, candidate := filepath.Join(dir, "exportação.mp4"), filepath.Join(dir, "verified.mp4")
	writeOutputFixture(t, path, "old data")
	approval, err := CaptureReplacement(path)
	if err != nil {
		t.Fatal(err)
	}
	target, err := (Target{Path: path, Policy: Overwrite, Replacement: approval}).Check(".mp4")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if result, err := target.Publish(ctx, candidate); result != "" || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled overwrite = %q, %v", result, err)
	}
	requireOutputContents(t, path, "old data")
	if result, err := target.Publish(context.Background(), candidate); result != "" || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing candidate = %q, %v", result, err)
	}
	requireOutputContents(t, path, "old data")
	// Moving the file aside and restoring it can change its NTFS change time.
	if target.Replacement, err = CaptureReplacement(path); err != nil {
		t.Fatal(err)
	}
	writeOutputFixture(t, candidate, "new data")
	if result, err := target.Publish(context.Background(), candidate); result != path || err != nil {
		t.Fatalf("validated overwrite = %q, %v", result, err)
	}
	requireOutputContents(t, path, "new data")
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatalf("overwrite left temporary files: %v, %v", entries, err)
	}
}

func TestOverwriteRejectsChangedDestination(t *testing.T) {
	for _, replace := range []bool{false, true} {
		dir := t.TempDir()
		path, candidate := filepath.Join(dir, "existing.mp4"), filepath.Join(dir, "verified.mp4")
		writeOutputFixture(t, path, "old data")
		before, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		approval, err := CaptureReplacement(path)
		if err != nil {
			t.Fatal(err)
		}
		if replace {
			if err := os.Rename(path, filepath.Join(dir, "moved.mp4")); err != nil {
				t.Fatal(err)
			}
		}
		writeOutputFixture(t, path, "new file")
		if err := os.Chtimes(path, before.ModTime(), before.ModTime()); err != nil {
			t.Fatal(err)
		}
		writeOutputFixture(t, candidate, "exported")
		target := Target{Path: path, Policy: Overwrite, Replacement: approval}
		if result, err := target.Publish(context.Background(), candidate); result != "" || err == nil {
			t.Fatalf("changed destination was replaced: %q, %v", result, err)
		}
		requireOutputContents(t, path, "new file")
		requireOutputContents(t, candidate, "exported")
	}
}

func TestOverwriteProtectsSourceAndHardLinks(t *testing.T) {
	dir := t.TempDir()
	source, alias := filepath.Join(dir, "input.mp4"), filepath.Join(dir, "alias.mp4")
	writeOutputFixture(t, source, "source video")
	if _, err := CaptureReplacement(source, source); err == nil {
		t.Fatal("source file was approved for replacement")
	}
	if err := os.Link(source, alias); err != nil {
		t.Fatal(err)
	}
	if _, err := CaptureReplacement(alias, source); err == nil {
		t.Fatal("hard link to source was approved for replacement")
	}
	requireOutputContents(t, source, "source video")
	requireOutputContents(t, alias, "source video")
}
