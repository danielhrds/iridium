package proxy

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestProxyCacheExpiryBudgetAndLease(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	entry := func(name string, age time.Duration) string {
		t.Helper()
		path := filepath.Join(dir, strings.Repeat(name, 64)+".mp4")
		if err := os.WriteFile(path, []byte("data"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
		return path
	}
	interrupted := filepath.Join(dir, "video-editor-123")
	if err := os.Mkdir(interrupted, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(interrupted, "proxy.mp4"), []byte("partial"), 0600); err != nil {
		t.Fatal(err)
	}
	expired := entry("a", 15*24*time.Hour)
	old := entry("b", time.Hour)
	leased := entry("c", 0)
	foreign := filepath.Join(dir, "original.mp4")
	if err := os.WriteFile(foreign, []byte("source"), 0600); err != nil {
		t.Fatal(err)
	}
	lease, err := takeLease(leased, "hevc_amf")
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	stats, err := sweep(context.Background(), dir, 4, false)
	if err != nil || stats.Used != 4 || stats.Removed != 8 {
		t.Fatalf("eviction: %+v, %v", stats, err)
	}
	for _, path := range []string{expired, old, interrupted} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("%s was not evicted: %v", path, err)
		}
	}
	stats, err = Clear(context.Background(), dir)
	if err != nil || stats.InUse != 4 || stats.Removed != 0 {
		t.Fatalf("clear with lease: %+v, %v", stats, err)
	}
	lease.Close()
	stats, err = Clear(context.Background(), dir)
	if err != nil || stats.InUse != 0 || stats.Removed != 4 {
		t.Fatalf("clear after release: %+v, %v", stats, err)
	}
	if _, err := os.Stat(foreign); err != nil {
		t.Fatal(err)
	}
}

func TestProxyKeyIncludesProfileAndContent(t *testing.T) {
	balanced, responsive := recipes(15)[0], recipes(8)[0]
	a := key("source", "ffmpeg", 15, balanced)
	if a == key("different", "ffmpeg", 15, balanced) || a == key("source", "ffmpeg", 8, responsive) {
		t.Fatal("proxy key reused across different content or profile")
	}
	if key("source", "ffmpeg", 15, recipes(15)[3]) == key("source", "ffmpeg", 8, recipes(8)[3]) {
		t.Fatal("fallback reused across profiles")
	}
}
