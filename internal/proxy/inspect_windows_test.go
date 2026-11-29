package proxy

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"video-editor/internal/probe"
	"video-editor/internal/source"
)

func TestProxySourceIdentityTracksFileVersion(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "source.mp4")
	replacement := filepath.Join(dir, "replacement.mp4")
	initialTime := time.Unix(1_700_000_000, 0)
	write := func(path string, modified time.Time) {
		t.Helper()
		if err := os.WriteFile(path, []byte("sample"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, modified, modified); err != nil {
			t.Fatal(err)
		}
	}
	identity := func(path string) string {
		t.Helper()
		id, err := source.FileIdentity(context.Background(), path)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}

	write(path, initialTime)
	original := identity(path)
	if identity(path) != original {
		t.Fatal("reading file metadata changed the identity")
	}
	later := initialTime.Add(time.Hour)
	write(path, later)
	modified := identity(path)
	if modified == original {
		t.Fatal("a new modification date reused the identity")
	}
	write(replacement, later)
	if err := os.Rename(replacement, path); err != nil {
		t.Fatal(err)
	}
	if identity(path) == modified {
		t.Fatal("a different file with the same path, size and modification time reused the identity")
	}
}

func TestProxyPacketTimelineMatchesPresentationOrder(t *testing.T) {
	const frames = 630
	source := func(visit func(string) error) error {
		if err := visit("pts=-1|dts=-1|flags=_D_"); err != nil {
			return err
		}
		// B-frames can be demuxed after a frame with a later PTS.
		for start := 0; start < frames; start += 3 {
			for _, tick := range []int{start, start + 2, start + 1} {
				if err := visit(fmt.Sprintf("pts=%d|dts=N/A|flags=___", tick)); err != nil {
					return err
				}
			}
		}
		return nil
	}
	proxy := func(change string) func(func(string) error) error {
		return func(visit func(string) error) error {
			for tick := range frames {
				if change == "missing" && tick == 50 {
					continue
				}
				pts, dts, flags := tick*2, tick*2, "___"
				if tick%15 == 0 {
					flags = "K__"
				}
				if tick == 45 {
					switch change {
					case "gop":
						flags = "___"
					case "reordered":
						dts--
					}
				}
				if err := visit(fmt.Sprintf("pts=%d|dts=%d|flags=%s", pts, dts, flags)); err != nil {
					return err
				}
			}
			return nil
		}
	}
	before, err := videoPacketTimeline(probe.Rational{Numerator: 2, Denominator: 120}, 0, source)
	if err != nil || before.Count != frames {
		t.Fatalf("source timeline: %+v, %v", before, err)
	}
	timeBase := probe.Rational{Numerator: 1, Denominator: 120}
	after, err := videoPacketTimeline(timeBase, 15, proxy(""))
	if err != nil || before != after {
		t.Fatalf("proxy timeline: %+v, %v", after, err)
	}
	missing, err := videoPacketTimeline(timeBase, 0, proxy("missing"))
	if err != nil || before == missing {
		t.Fatalf("a missing packet was not caught by timeline comparison: %+v, %v", missing, err)
	}
	for _, change := range []string{"gop", "reordered"} {
		if _, err := videoPacketTimeline(timeBase, 15, proxy(change)); err == nil {
			t.Errorf("accepted proxy with %s problem", change)
		}
	}
}
