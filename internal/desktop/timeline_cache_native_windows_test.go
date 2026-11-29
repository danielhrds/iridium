//go:build native_smoke

package desktop

import (
	"testing"
	"time"
)

func TestDeviceLossRebuildsTimelineThumbnails(t *testing.T) {
	defer smokeFailGraphics("")
	closeHost, err := openSmokeHost()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := closeHost(); err != nil {
			t.Error(err)
		}
	})
	v := newPreview(nil)
	t.Cleanup(func() {
		if err := v.close(); err != nil {
			t.Error(err)
		}
	})
	cache := &v.thumbnails
	cache.worker = newThumbnailWorker("", func() {})
	cache.textures = make(map[thumbnailKey]thumbnailTexture)
	cache.localLimit, cache.privateLimit = 8<<20, 21<<20
	// The race runtime contributes to process commit. The separate pressure
	// test covers the production RAM guard with fixed input readings.
	cache.source.privateLimit = ^uint64(0)
	const at = time.Second
	var pixels [thumbnailPixelBytes]byte
	queue := func(source uint64) {
		cache.worker.results <- thumbnailResult{source: source, at: at, pixels: pixels[:]}
	}
	cache.visible = []time.Duration{at}
	generation := cache.generation
	queue(generation)
	cache.collect()
	if len(cache.textures) != 1 {
		private, local, ok := timelineCacheUsage(true)
		t.Fatalf("the first upload did not create a thumbnail: private=%d local=%d usage=%t", private, local, ok)
	}
	smokeFailGraphics("Present")
	loss, ok := smokePresentDrawn().(deviceLostError)
	if !ok || !v.handleDeviceLoss(loss) {
		t.Fatal("the injected device loss did not reopen the host")
	}
	if len(cache.textures) != 0 || cache.generation == generation {
		t.Fatal("recovery retained old device textures or the old generation")
	}
	cache.visible = []time.Duration{at}
	queue(generation)
	cache.collect()
	if len(cache.textures) != 0 {
		t.Fatal("a stale result uploaded after device loss")
	}
	queue(cache.generation)
	cache.collect()
	if len(cache.textures) != 1 {
		t.Fatal("the recreated device could not admit a thumbnail")
	}
	v.presented()
}
