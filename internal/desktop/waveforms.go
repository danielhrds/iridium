package desktop

import (
	"cmp"
	"context"
	"math"
	"slices"
	"time"
	"unsafe"

	"video-editor/internal/editing"
	"video-editor/internal/ffmpeg"
	"video-editor/internal/mediatools"
	"video-editor/internal/waveform"
)

const (
	waveformCacheBytes = 5 << 20
	waveformTileBytes  = int(unsafe.Sizeof(waveform.Tile{}))
	waveformTileLimit  = 4 << 20
	waveformCacheTiles = waveformTileLimit / waveformTileBytes
	waveformViewTiles  = waveformCacheTiles / 2
	waveformBatchTiles = 4
	// Reserve space for both the current and growing backing slice, live
	// decoded results, cache keys and the worker's bounded I/O buffers.
	waveformColumnLimit    = (waveformCacheBytes - waveformTileLimit) / 4
	waveformMaxColumns     = waveformColumnLimit / int(unsafe.Sizeof(waveformColumn{}))
	waveformDecodeReserve  = 2 * waveformBatchTiles * waveformTileBytes
	waveformDisplayFloorDB = -72
)

func waveformDisplayLevel(sample int16) float32 {
	if sample == 0 {
		return 0
	}
	db := 20 * math.Log10(math.Abs(float64(sample))/32768)
	return float32(max(0, 1-db/waveformDisplayFloorDB))
}

func waveformDisplayLevelU16(sample uint16) float32 {
	if sample == 0 {
		return 0
	}
	db := 20 * math.Log10(float64(sample)/32768)
	return float32(max(0, 1-db/waveformDisplayFloorDB))
}

// waveformBatchRect matches host_wave_rect in native_windows.h (20 bytes) so
// all waveform columns render in a single cgo call via ImDrawList::PrimRectUV.
type waveformBatchRect struct {
	X0, Y0, X1, Y1 float32
	Col            uint32
}

type waveformKey struct {
	media         timelineMediaKey
	stream, level int
	index         int64
}

type waveformRequest struct {
	key            waveformKey
	rate, channels int
}

type waveformBatch struct {
	ctx      context.Context
	source   uint64
	path     string
	duration time.Duration
	requests []waveformRequest
}

type waveformResult struct {
	source uint64
	key    waveformKey
	tile   *waveform.Tile
}

type waveformWorker struct {
	requests chan waveformBatch
	results  chan waveformResult
	done     chan struct{}
	cancel   context.CancelFunc
}

func newWaveformWorker(executable string, wake func()) *waveformWorker {
	w := &waveformWorker{requests: make(chan waveformBatch, 1), results: make(chan waveformResult, waveformBatchTiles), done: make(chan struct{})}
	go w.run(executable, wake)
	return w
}

func (w *waveformWorker) stop() {
	if w.cancel != nil {
		w.cancel()
		w.cancel = nil
	}
}

func (w *waveformWorker) replace(batch waveformBatch) {
	w.stop()
	if len(batch.requests) == 0 {
		return
	}
	batch.ctx, w.cancel = context.WithCancel(context.Background())
	select {
	case <-w.requests:
	default:
	}
	w.requests <- batch
}

func (w *waveformWorker) close() {
	w.stop()
	close(w.requests)
}

func (w *waveformWorker) run(configuredPath string, wake func()) {
	defer close(w.done)
	var executable string
	for batch := range w.requests {
		timer := time.NewTimer(90 * time.Millisecond)
		select {
		case <-batch.ctx.Done():
			timer.Stop()
			continue
		case <-timer.C:
		}
		if executable == "" {
			ctx, cancel := context.WithTimeout(batch.ctx, 8*time.Second)
			binary, err := mediatools.DiscoverFFmpeg(ctx, configuredPath)
			cancel()
			if err == nil {
				executable = binary.Path
			}
		}
		for remaining := batch.requests; len(remaining) > 0 && batch.ctx.Err() == nil; {
			request := remaining[0]
			span := waveform.BaseSpan << request.key.level
			count := 1
			maxBatch := max(1, int(waveform.BaseSpan*waveformBatchTiles/span))
			for count < min(len(remaining), maxBatch) {
				next := remaining[count].key
				if next.stream != request.key.stream || next.level != request.key.level || next.index != request.key.index+int64(count) {
					break
				}
				count++
			}
			start := time.Duration(request.key.index) * span
			length := min(batch.duration-start, span*time.Duration(count))
			var tiles []*waveform.Tile
			if executable != "" && length > 0 {
				ctx, cancel := context.WithTimeout(batch.ctx, 25*time.Second)
				tiles, _ = ffmpeg.ReadWaveform(ctx, executable, batch.path, request.key.stream, request.rate, request.channels, start, length, span, count)
				cancel()
			}
			if batch.ctx.Err() != nil {
				break
			}
			for index, item := range remaining[:count] {
				var tile *waveform.Tile
				if len(tiles) != 0 {
					tile = tiles[index]
				}
				select {
				case <-batch.ctx.Done():
				case w.results <- waveformResult{source: batch.source, key: item.key, tile: tile}:
					wake()
				}
			}
			remaining = remaining[count:]
		}
	}
}

func waveformTileIndexes(timeline *editing.Timeline, start, span time.Duration, limit int) (int, []int64) {
	first, last := timeline.Visible(start, start+span)
	indexes := make(map[int64]struct{}, limit)
	for level := 0; ; level++ {
		clear(indexes)
		tileSpan := waveform.BaseSpan << level
		for index := first; index < last && len(indexes) <= limit; index++ {
			clip := timeline.At(index)
			in := clip.SourceStart + (max(start, clip.Start) - clip.Start)
			out := clip.SourceEnd - (clip.End - min(start+span, clip.End))
			for tile, final := int64(in/tileSpan), int64((out-1)/tileSpan); tile <= final && len(indexes) <= limit; tile++ {
				indexes[tile] = struct{}{}
			}
		}
		if len(indexes) <= limit || tileSpan > time.Duration(math.MaxInt64)/2 {
			sorted := make([]int64, 0, len(indexes))
			for index := range indexes {
				sorted = append(sorted, index)
			}
			slices.Sort(sorted)
			return level, sorted[:min(len(sorted), limit)]
		}
	}
}

type waveformView struct {
	start, span      time.Duration
	source, revision uint64
	audioRevision    uint64
	first, last      int
}

type cachedWaveform struct {
	tile *waveform.Tile
	used uint64
}

type waveformControls struct {
	worker       *waveformWorker
	view         waveformView
	media        timelineMediaKey
	wanted       []waveformRequest
	cache        map[waveformKey]cachedWaveform
	tick         uint64
	level        int
	coarsest     int
	dataRevision uint64
	geometry     waveformGeometry
	columns      []waveformColumn
	batch        []waveformBatchRect
}

type waveformGeometry struct {
	view                     waveformView
	width, rowHeight, rowGap float32
	scale                    float32
	dataRevision             uint64
}

type waveformColumn struct {
	left, right, top, bottom float32
	rmsTop, rmsBottom        float32
	peakCol, rmsCol          uint32
}

func (w *waveformControls) hide() {
	if w.view.span != 0 {
		w.view = waveformView{}
		w.wanted = w.wanted[:0]
		w.worker.stop()
	}
}

func (w *waveformControls) clear() {
	w.hide()
	clear(w.cache)
	w.coarsest = 0
	w.geometry = waveformGeometry{}
	w.columns = nil
	w.batch = nil
}

func (w *waveformControls) collect(source uint64, room func() uint64) {
	var space uint64
	var measured bool
	for range cap(w.worker.results) {
		select {
		case result := <-w.worker.results:
			if result.source != source || result.key.media != w.media {
				continue
			}
			if _, exists := w.cache[result.key]; exists {
				continue
			}
			if _, wanted := slices.BinarySearchFunc(w.wanted, result.key, compareWaveformRequest); !wanted {
				continue
			}
			if result.tile != nil {
				if !measured {
					space = room()
					measured = true
				}
				if space < uint64(waveformTileBytes) {
					w.worker.stop()
					continue
				}
				space -= uint64(waveformTileBytes)
			}
			w.store(result.key, result.tile, w.tick)
		default:
			return
		}
	}
}

func (w *waveformControls) store(key waveformKey, tile *waveform.Tile, used uint64) bool {
	if _, exists := w.cache[key]; !exists && len(w.cache) >= waveformCacheTiles && !w.evict() {
		return false
	}
	w.cache[key] = cachedWaveform{tile: tile, used: used}
	if tile != nil {
		w.dataRevision++
		w.coarsest = max(w.coarsest, key.level)
	}
	return true
}

func (w *waveformControls) cachedOrJoined(key waveformKey) bool {
	if _, exists := w.cache[key]; exists {
		return true
	}
	if key.level == 0 {
		return false
	}
	child := waveformKey{media: key.media, stream: key.stream, level: key.level - 1, index: 2 * key.index}
	left := w.cache[child].tile
	child.index++
	right := w.cache[child].tile
	if left == nil || right == nil {
		return false
	}
	return w.store(key, waveform.Join(left, right), w.tick)
}

func compareWaveformRequest(request waveformRequest, key waveformKey) int {
	if order := cmp.Compare(request.key.stream, key.stream); order != 0 {
		return order
	}
	if order := cmp.Compare(request.key.level, key.level); order != 0 {
		return order
	}
	return cmp.Compare(request.key.index, key.index)
}

func (w *waveformControls) evict() bool {
	var oldest waveformKey
	var age uint64 = w.tick
	for key, entry := range w.cache {
		if entry.used < age {
			oldest, age = key, entry.used
		}
	}
	if age == w.tick {
		return false
	}
	delete(w.cache, oldest)
	return true
}

func (w *waveformControls) addColumn(column waveformColumn) {
	if len(w.columns) == waveformMaxColumns {
		return
	}
	if len(w.columns) == cap(w.columns) {
		grown := make([]waveformColumn, len(w.columns), min(waveformMaxColumns, max(256, 2*cap(w.columns))))
		copy(grown, w.columns)
		w.columns = grown
	}
	w.columns = append(w.columns, column)
}

func (w *waveformControls) peak(stream int, start, end time.Duration) (waveform.Peak, bool) {
	var peak waveform.Peak
	var found bool
	span := waveform.BaseSpan << w.level
	for start < end {
		index, offset := int64(start/span), start%span
		length := min(end-start, span-offset)
		for level := w.level; level <= w.coarsest; level++ {
			tile := w.cache[waveformKey{media: w.media, stream: stream, level: level, index: index}].tile
			if tile != nil {
				step := (waveform.BaseSpan << level) / waveform.Bins
				offset := start % (waveform.BaseSpan << level)
				part := tile.Range(int(offset/step), int((offset+length-1)/step)+1)
				if !found {
					peak, found = part, true
				} else {
					peak = peak.Merge(part)
				}
				break
			}
			index /= 2
		}
		start += length
	}
	return peak, found
}
