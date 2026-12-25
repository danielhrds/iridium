package desktop

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestOpenTimesClosedEarly closes the app before the first frame and the metadata: the slow
// open must still be logged, with the missing stages and the close time.
func TestOpenTimesClosedEarly(t *testing.T) {
	dir := t.TempDir()
	video := filepath.Join(dir, "clip.mp4")
	if err := os.WriteFile(video, make([]byte, 128<<10), 0o644); err != nil {
		t.Fatal(err)
	}
	o := newOpenTimes(filepath.Join(dir, "settings.json"))
	o.window = time.Now()
	o.noteOpen(video)
	o.ready = o.open.Add(40 * time.Millisecond)
	o.wait()
	data, err := os.ReadFile(filepath.Join(dir, "open-times.log"))
	if err != nil {
		t.Fatal(err)
	}
	line := string(data)
	for _, want := range []string{"open→mpv ready 40ms", "open→first frame -", "open→metadata -", "clip.mp4\n"} {
		if !strings.Contains(line, want) {
			t.Fatalf("missing %q in %q", want, line)
		}
	}
	if !strings.HasPrefix(line, o.closed.Format("2006-01-02 15:04:05")) {
		t.Fatalf("line without a frame is not dated by the close: %q", line)
	}
	if strings.Contains(line, "open→closed -") || strings.Count(line, "\n") != 1 {
		t.Fatalf("closed measurement not recorded once: %q", line)
	}
	o.wait()
	if again, _ := os.ReadFile(filepath.Join(dir, "open-times.log")); string(again) != line {
		t.Fatalf("second close wrote again: %q", again)
	}
}

// TestOpenTimesExplainsMissingVideo checks that a line without a picture says why.
func TestOpenTimesExplainsMissingVideo(t *testing.T) {
	dir := t.TempDir()
	o := newOpenTimes(filepath.Join(dir, "settings.json"))
	o.noteOpen(filepath.Join(dir, "gone.mp4"))
	o.noteFailure(errors.New("cannot find\nthe file"))
	o.noteFailure(errors.New("later error"))
	o.wait()
	data, err := os.ReadFile(filepath.Join(dir, "open-times.log"))
	if err != nil {
		t.Fatal(err)
	}
	want := "error (cannot find the file)  gone.mp4\n"
	if line := string(data); !strings.HasSuffix(line, want) || strings.Count(line, "\n") != 1 {
		t.Fatalf("got %q, want suffix %q", line, want)
	}
}
