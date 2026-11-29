package desktop

import (
	"math"
	"slices"
	"testing"
	"time"

	"video-editor/internal/editing"
	"video-editor/internal/waveform"
)

func TestWaveformDisplayLevelShowsQuietSignals(t *testing.T) {
	for _, test := range []struct {
		sample int16
		want   float32
	}{
		{0, 0},
		{8, 0},
		{33, 1.0 / 6},
		{131, 1.0 / 3},
		{-3277, 1 - 20.0/72},
		{-32768, 1},
	} {
		if got := waveformDisplayLevel(test.sample); math.Abs(float64(got-test.want)) > .005 {
			t.Fatalf("sample %d: got %.3f, want %.3f", test.sample, got, test.want)
		}
	}
}

func TestWaveformTileIndexesFollowEditedViewport(t *testing.T) {
	const duration = 5 * time.Minute
	var segments editing.Segments
	for _, bounds := range [][2]time.Duration{{65, 77}, {0, 8}, {20, 50}} {
		if err := segments.Add(bounds[0]*time.Second, bounds[1]*time.Second, duration); err != nil {
			t.Fatal(err)
		}
	}
	var timeline editing.Timeline
	timeline.Sync(&segments, duration)
	for _, test := range []struct {
		start, span  time.Duration
		limit, level int
		indexes      []int64
	}{
		{0, 20, 8, 0, []int64{0, 4}},
		{12, 8, 8, 0, []int64{0}},
		{20, 30, 8, 0, []int64{1, 2, 3}},
		{0, 50, 2, 2, []int64{0, 1}},
	} {
		level, indexes := waveformTileIndexes(&timeline, test.start*time.Second, test.span*time.Second, test.limit)
		if level != test.level || !slices.Equal(indexes, test.indexes) {
			t.Fatalf("view [%d,%d): level %d, tiles %v, want %d / %v", test.start, test.start+test.span, level, indexes, test.level, test.indexes)
		}
	}
}

func TestWaveformCacheReusesLevelsAndBoundsRetention(t *testing.T) {
	w := waveformControls{cache: make(map[waveformKey]cachedWaveform), tick: 2}
	left, right := new(waveform.Tile), new(waveform.Tile)
	left.Add(0, 1234)
	right.Add(0, -5678)
	left.Build()
	right.Build()
	w.store(waveformKey{stream: 1}, left, w.tick)
	w.store(waveformKey{stream: 1, index: 1}, right, w.tick)
	parent := waveformKey{stream: 1, level: 1}
	if !w.cachedOrJoined(parent) {
		t.Fatal("cached children did not produce their coarser tile")
	}
	w.level = 0
	delete(w.cache, waveformKey{stream: 1, index: 1})
	peak, ok := w.peak(1, waveform.BaseSpan, waveform.BaseSpan+time.Millisecond)
	if !ok || peak.Low != -5678 {
		t.Fatalf("coarse fallback returned %+v, available %t", peak, ok)
	}
	for index := range waveformCacheTiles {
		w.store(waveformKey{stream: 2, index: int64(index)}, nil, 1)
	}
	if len(w.cache) != waveformCacheTiles || w.cache[parent].tile == nil || w.cache[waveformKey{stream: 1}].tile != left {
		t.Fatal("cache exceeded its limit or evicted a current tile")
	}
	w.worker = &waveformWorker{results: make(chan waveformResult, 1)}
	stale := waveformKey{stream: 8}
	w.worker.results <- waveformResult{source: 3, key: stale, tile: left}
	w.collect(4, func() uint64 { return waveformCacheBytes })
	if _, exists := w.cache[stale]; exists {
		t.Fatal("a result from a previous source entered the cache")
	}
	w.worker.results <- waveformResult{source: 4, key: stale, tile: left}
	w.collect(4, func() uint64 { return waveformCacheBytes })
	if _, exists := w.cache[stale]; exists {
		t.Fatal("an offscreen result entered the cache")
	}
	for range waveformMaxColumns + 1 {
		w.addColumn(waveformColumn{})
	}
	if len(w.columns) != waveformMaxColumns || cap(w.columns) != waveformMaxColumns {
		t.Fatal("waveform projection exceeded the byte capacity")
	}
}
