package playback

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMissingLibrary(t *testing.T) {
	p := New(Options{LibraryPath: filepath.Join(t.TempDir(), "missing.dll")})
	defer p.Shutdown()
	select {
	case <-p.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("missing-library worker did not finish")
	}
	if s := p.Snapshot(); s.Ready || !strings.Contains(s.Error, "provide -mpv") {
		t.Fatalf("not actionable: %+v", s)
	}
	p.Start()
	p.Stop()
	p.Shutdown()
}
func TestVerifyLibraryRejectsMismatchAndCancellation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "libmpv-2.dll")
	if err := os.WriteFile(path, []byte("wrong runtime"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := verifyLibrary(context.Background(), path); err == nil || !strings.Contains(err.Error(), "pinned") {
		t.Fatalf("wrong library accepted: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := verifyLibrary(ctx, path); err != context.Canceled {
		t.Fatalf("expected cancellation: %v", err)
	}
}
