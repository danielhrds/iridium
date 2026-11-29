package desktop

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"video-editor/internal/source"
	"video-editor/internal/waveform"
)

func TestThumbnailCacheDefersUnderMemoryPressure(t *testing.T) {
	cache := thumbnailControls{
		source:     timelineCacheSource{privateLimit: timelinePrivateH264},
		localLimit: 8 << 20, privateLimit: 21 << 20, view: 3,
		textures: make(map[thumbnailKey]thumbnailTexture),
	}
	old, recent, visible := cache.key(time.Second), cache.key(2*time.Second), cache.key(3*time.Second)
	cache.textures[old] = thumbnailTexture{lastUsed: 1}
	cache.textures[recent] = thumbnailTexture{lastUsed: 2}
	cache.textures[visible] = thumbnailTexture{lastUsed: cache.view}
	usage := func(_ bool) (uint64, uint64, bool) {
		return 360 << 20, timelineLocalLimit - 1, true
	}
	if got := cache.reserve(1, usage); got != 0 {
		t.Fatalf("reserved %d uploads before the driver returned memory", got)
	}
	if _, ok := cache.textures[old]; ok || len(cache.textures) != 2 {
		t.Fatalf("pressure did not evict the least recently used invisible entry")
	}
	if _, ok := cache.textures[visible]; !ok {
		t.Fatal("pressure removed a visible texture")
	}
	if got := cache.available(timelinePrivateH264-1, timelineLocalLimit-2*thumbnailLocalBytes); got != 0 {
		t.Fatalf("admission ignored private commit: %d", got)
	}
	if got := cache.available(360<<20, timelineLocalLimit-2*thumbnailLocalBytes); got != 2 {
		t.Fatalf("admission did not resume with room for two textures: %d", got)
	}
}

func TestThumbnailByteLimits(t *testing.T) {
	for _, count := range []int{DefaultThumbnailCacheCapacity, MaxThumbnailCacheCapacity} {
		local, private := uint64(8<<20), uint64(21<<20)
		if count == MaxThumbnailCacheCapacity {
			local, private = 32<<20, 81<<20
		}
		cache := thumbnailControls{
			source:     timelineCacheSource{privateLimit: timelinePrivateH264},
			localLimit: local, privateLimit: private, view: 2,
			textures: make(map[thumbnailKey]thumbnailTexture),
		}
		for i := range count {
			cache.textures[cache.key(time.Duration(i))] = thumbnailTexture{lastUsed: 1}
		}
		if cache.available(0, 0) != 0 {
			t.Fatalf("cache with %d entries did not reach its byte limits", count)
		}
		usage := func(bool) (uint64, uint64, bool) { return 0, 0, true }
		if cache.reserve(1, usage) != 1 || len(cache.textures) != count-1 {
			t.Fatalf("cache with %d entries did not reserve space before uploading", count)
		}
	}
}

func TestTimelineCacheKeysReuseOnlyTheSameFileVersion(t *testing.T) {
	dir := t.TempDir()
	mediaKey := func(path string, generation uint64) timelineMediaKey {
		t.Helper()
		identity, err := source.FileIdentity(context.Background(), path)
		if err != nil {
			t.Fatal(err)
		}
		return inspectTimelineCacheSource(source.State{Identity: identity, Generation: generation}).key
	}
	put := func(path, data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	firstPath, otherPath := filepath.Join(dir, "first"), filepath.Join(dir, "other")
	put(firstPath, "test media")
	put(otherPath, "test media")
	first, other := mediaKey(firstPath, 1), mediaKey(otherPath, 2)

	cache := thumbnailControls{source: timelineCacheSource{key: first, videoStream: 1}}
	at := cache.key(time.Second)
	cache.source.key = other
	if cache.key(time.Second) == at {
		t.Fatal("different videos shared the same thumbnail timestamp")
	}
	cache.source.key = mediaKey(firstPath, 3)
	if cache.key(time.Second) != at {
		t.Fatal("reopening an unchanged file invalidated the thumbnail")
	}

	w := waveformControls{media: first, cache: make(map[waveformKey]cachedWaveform), tick: 1}
	tile := new(waveform.Tile)
	tile.Add(0, 1200)
	tile.Build()
	w.store(waveformKey{media: first, stream: 1}, tile, w.tick)
	w.media = other
	if _, ok := w.peak(1, 0, time.Millisecond); ok {
		t.Fatal("different media reused an audio tile")
	}
	w.media = mediaKey(firstPath, 3)
	if peak, ok := w.peak(1, 0, time.Millisecond); !ok || peak.High != 1200 {
		t.Fatalf("unchanged source did not retain its tile: %+v", peak)
	}

	put(firstPath, "replacement test media")
	w.media = mediaKey(firstPath, 4)
	cache.source.key = w.media
	if _, ok := w.peak(1, 0, time.Millisecond); ok || cache.key(time.Second) == at {
		t.Fatal("replacing media at the same path reused cached samples")
	}
}
