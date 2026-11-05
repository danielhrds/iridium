package exportfile

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestOverwritePublishesOnlyAfterValidation(t *testing.T) {
	dir := t.TempDir()
	path, candidate := filepath.Join(dir, "exportação.mp4"), filepath.Join(dir, "verified.mp4")
	writeOutputFixture(t, path, "old data")
	approval, err := CaptureReplacement(context.Background(), path)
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
	if target.Replacement, err = CaptureReplacement(context.Background(), path); err != nil {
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
		approval, err := CaptureReplacement(context.Background(), path)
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

func TestOverwriteRejectsChangedContentsWithMatchingMetadata(t *testing.T) {
	dir := t.TempDir()
	path, candidate := filepath.Join(dir, "existing.mp4"), filepath.Join(dir, "verified.mp4")
	old, changed := strings.Repeat("x", 1<<20), strings.Repeat("x", 1<<20-1)+"y"
	writeOutputFixture(t, path, old)
	approval, err := CaptureReplacement(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	writeOutputFixture(t, path, changed)
	file, version, err := openReplacement(path, fileReadAttributes, syscall.FILE_SHARE_READ)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	// Simulate equal metadata independently of Windows timestamp resolution.
	approval.version = version
	target, err := (Target{Path: path, Policy: Overwrite, Replacement: approval}).Check(".mp4")
	if err != nil {
		t.Fatalf("metadata alone should accept this fixture: %v", err)
	}
	writeOutputFixture(t, candidate, "exported")
	if result, err := target.Publish(context.Background(), candidate); result != "" || err == nil || !strings.Contains(err.Error(), "changed after selection") {
		t.Fatalf("modified contents were accepted: %q, %v", result, err)
	}
	requireOutputContents(t, path, changed)
	requireOutputContents(t, candidate, "exported")
}

type cancelOnRead struct {
	io.Reader
	cancel context.CancelFunc
}

func (r cancelOnRead) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	r.cancel()
	return n, err
}

func TestOverwriteDigestStopsBetweenReads(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reader := strings.NewReader(strings.Repeat("x", 1<<20))
	size := reader.Len()
	if _, err := replacementDigest(ctx, cancelOnRead{reader, cancel}, uint64(size)); !errors.Is(err, context.Canceled) {
		t.Fatalf("destination read did not report cancellation: %v", err)
	}
	if reader.Len() <= 0 || reader.Len() >= size {
		t.Fatalf("destination read did not stop after a partial read: %d bytes left", reader.Len())
	}
}

func TestOverwriteProtectsSourceAndHardLinks(t *testing.T) {
	dir := t.TempDir()
	source, alias := filepath.Join(dir, "input.mp4"), filepath.Join(dir, "alias.mp4")
	writeOutputFixture(t, source, "source video")
	if _, err := CaptureReplacement(context.Background(), source, source); err == nil {
		t.Fatal("source file was approved for replacement")
	}
	if err := os.Link(source, alias); err != nil {
		t.Fatal(err)
	}
	if _, err := CaptureReplacement(context.Background(), alias, source); err == nil {
		t.Fatal("hard link to source was approved for replacement")
	}
	requireOutputContents(t, source, "source video")
	requireOutputContents(t, alias, "source video")
}
