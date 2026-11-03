//go:build native_smoke

package desktop

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestConcurrentSeekBurstKeepsFinalTarget(t *testing.T) {
	video := os.Getenv("VIDEO_EDITOR_SMOKE_VIDEO")
	if video == "" {
		t.Skip("set VIDEO_EDITOR_SMOKE_VIDEO")
	}
	h := newTransportHarness(t, video)
	v := h.v
	h.wait(func() bool { return v.controlsAvailable() && !v.state.Paused })
	v.player.SetPaused(true)
	h.wait(func() bool { return v.state.Paused })
	duration := v.state.Duration
	var requests sync.WaitGroup
	for worker := range 4 {
		requests.Go(func() {
			for n := range 500 {
				v.player.SeekApproximate(duration / 50 * time.Duration((n+worker)%50))
			}
		})
	}
	done := make(chan struct{})
	go func() { requests.Wait(); close(done) }()
	draws := h.draws
	h.wait(func() bool {
		select {
		case <-done:
			return true
		default:
			return false
		}
	})
	before := v.frames
	target := duration / 3
	id := v.Seek(target)
	h.move(id, before)
	if absTime(v.state.Position-target) > 25*time.Millisecond || !v.state.Paused {
		t.Fatalf("burst lost final target: %+v", v.state)
	}
	until := time.Now().Add(150 * time.Millisecond)
	for time.Now().Before(until) {
		h.step()
		if absTime(v.state.Position-target) > 25*time.Millisecond || v.state.CompletedMove != id {
			t.Fatal("late completion overwrote the final target")
		}
	}
	t.Logf("2,000 approximate seeks followed by a precise seek; UI draws=%d; final=%s; decoder=%s", h.draws-draws, v.state.Position, v.state.Decoder)
}

func TestRapidSourceRequestsKeepLatestGeneration(t *testing.T) {
	h := selectionHarness(t)
	v := h.v
	first := v.player
	replacement := filepath.Join("..", "..", ".cache", "media-fixtures", "fnd07-final", "first", "mpeg4-24.mkv")
	last := silentTransportVideo(t, replacement)
	obsolete := filepath.Join(t.TempDir(), "obsolete.mp4")
	for n := range 100 {
		v.Open(obsolete)
		if n%2 == 0 {
			v.Open(last)
		}
	}
	v.Open(last)
	generation := v.Source().Generation
	if v.pendingPath != last || v.player != first || !v.retiring {
		t.Fatal("load burst created intermediate players or lost the final path")
	}
	if first.Seek(time.Second) != 0 || first.PlayRange(0, time.Second) != 0 {
		t.Fatal("retired player accepted transport commands")
	}
	h.wait(func() bool { return v.controlsAvailable() && v.state.Width == 160 && !v.Source().Loading })
	if v.player == first || v.Source().Path != last || v.Source().Generation != generation || v.Source().Error != "" || v.Source().Metadata.Path != last || v.state.CompletedMove != 0 || v.state.ControlError != "" {
		t.Fatalf("stale state survived source replacement: playback=%+v, source=%+v", v.state, v.Source())
	}
	select {
	case <-first.Done():
	default:
		t.Fatal("retired worker still running")
	}
	t.Logf("151 replacement requests retained only the final media generation %d; retired commands rejected", generation)
	previous := v.player
	v.Open(obsolete)
	h.wait(func() bool { return v.player != previous && v.player != nil })
	abandoned := v.player
	v.Open(last)
	h.wait(func() bool { return v.controlsAvailable() && v.state.Width == 160 && !v.Source().Loading })
	if v.player == abandoned || v.Source().Generation != generation+2 || v.Source().Error != "" || v.state.Error != "" {
		t.Fatal("initializing source published stale failure or media state")
	}
	select {
	case <-abandoned.Done():
	default:
		t.Fatal("superseded initialization remained alive")
	}
	t.Log("source superseded during player initialization; late failure did not overwrite the new source")
}
