package desktop

/*
#include "native_windows.h"
*/
import "C"

import (
	"math"
	"slices"
	"time"
	"unsafe"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/ffmpeg"
)

const (
	thumbnailPixelBytes = ffmpeg.ThumbnailWidth * ffmpeg.ThumbnailHeight * 4
	// Account for GPU allocation granularity and driver private commit on the reference adapter.
	thumbnailLocalBytes   = 64 << 10
	thumbnailPrivateBytes = 160 << 10
	// Two queued frames and one producer fit here with room for keys and worker state.
	thumbnailHostBytes = 1 << 20
	thumbAtlasCols     = 8
)

type thumbnailKey struct {
	media  timelineMediaKey
	stream int
	at     time.Duration
}

type thumbnailTexture struct {
	slot     int
	u0, v0   float32
	u1, v1   float32
	lastUsed uint64
}

type thumbnailControls struct {
	worker       *thumbnailWorker
	generation   uint64
	view         uint64
	source       timelineCacheSource
	localLimit   uint64
	privateLimit uint64
	visible      []time.Duration
	textures     map[thumbnailKey]thumbnailTexture

	atlasID   C.uintptr_t
	atlasRef  *imgui.TextureRef
	atlasCols int
	atlasRows int
	freeSlots []int
}

func (t *thumbnailControls) atlasCapacity() int {
	capacity := DefaultThumbnailCacheCapacity
	if t.localLimit >= thumbnailLocalBytes {
		capacity = int(t.localLimit / thumbnailLocalBytes)
	}
	return max(maxTimelineThumbnails, min(capacity, MaxThumbnailCacheCapacity))
}

func (t *thumbnailControls) ensureAtlas(wantSlots int) bool {
	cols := thumbAtlasCols
	maxRows := (t.atlasCapacity() + cols - 1) / cols
	minRows := max(4, (wantSlots+cols-1)/cols) // Start at 8×4 (32 cells = 1.76 MiB)
	if t.atlasRef != nil && t.atlasID != 0 && t.atlasRows*t.atlasCols >= wantSlots {
		return true
	}
	targetRows := 4
	if t.atlasRows > 0 {
		targetRows = t.atlasRows * 2
	}
	for targetRows < minRows {
		targetRows *= 2
	}
	targetRows = min(maxRows, targetRows)
	if t.atlasRef != nil && t.atlasID != 0 && targetRows <= t.atlasRows {
		return true
	}
	id := C.host_thumb_atlas_init(C.int(cols), C.int(targetRows), ffmpeg.ThumbnailWidth, ffmpeg.ThumbnailHeight)
	if id == 0 {
		return t.atlasRef != nil && t.atlasID != 0
	}
	oldTotal := t.atlasCols * t.atlasRows
	t.atlasID = id
	if t.atlasRef == nil {
		t.atlasRef = imgui.NewTextureRefTextureID(imgui.TextureID(id))
	} else {
		t.atlasRef.SetTexID(imgui.TextureID(id))
	}
	t.atlasCols = cols
	t.atlasRows = targetRows
	newTotal := cols * targetRows
	// Rescale UVs for existing entries after vertical atlas growth.
	for k, tex := range t.textures {
		u0, v0, u1, v1 := t.slotUVs(tex.slot)
		tex.u0, tex.v0, tex.u1, tex.v1 = u0, v0, u1, v1
		t.textures[k] = tex
	}
	for s := newTotal - 1; s >= oldTotal; s-- {
		t.freeSlots = append(t.freeSlots, s)
	}
	return true
}

func (t *thumbnailControls) slotUVs(slot int) (u0, v0, u1, v1 float32) {
	col := slot % t.atlasCols
	row := slot / t.atlasCols
	texW := float32(t.atlasCols * ffmpeg.ThumbnailWidth)
	texH := float32(t.atlasRows * ffmpeg.ThumbnailHeight)
	// Half-texel inset prevents bilinear filtering from bleeding across atlas cells.
	u0 = (float32(col*ffmpeg.ThumbnailWidth) + 0.5) / texW
	v0 = (float32(row*ffmpeg.ThumbnailHeight) + 0.5) / texH
	u1 = (float32((col+1)*ffmpeg.ThumbnailWidth) - 0.5) / texW
	v1 = (float32((row+1)*ffmpeg.ThumbnailHeight) - 0.5) / texH
	return u0, v0, u1, v1
}

func (t *thumbnailControls) hide() {
	if len(t.visible) == 0 {
		return
	}
	t.view++
	t.visible = t.visible[:0]
	t.worker.stopBatch()
}

func (t *thumbnailControls) reset() {
	t.hide()
	t.generation++
}

func (t *thumbnailControls) clear() {
	t.reset()
	clear(t.textures)
	if t.atlasRef != nil {
		t.atlasRef.Destroy()
		t.atlasRef = nil
	}
	if t.atlasID != 0 {
		C.host_thumb_atlas_release()
		t.atlasID = 0
	}
	t.atlasCols, t.atlasRows = 0, 0
	t.freeSlots = nil
}

func (t *thumbnailControls) key(at time.Duration) thumbnailKey {
	return thumbnailKey{media: t.source.key, stream: t.source.videoStream, at: at}
}

func (t *thumbnailControls) collect() {
	var pending [thumbnailResultSlots]thumbnailResult
	count := 0
	for range cap(t.worker.results) {
		select {
		case result := <-t.worker.results:
			if result.source != t.generation || len(result.pixels) != thumbnailPixelBytes || !slices.Contains(t.visible, result.at) {
				continue
			}
			if _, exists := t.textures[t.key(result.at)]; !exists {
				pending[count] = result
				count++
			}
		default:
		}
	}
	if count == 0 {
		return
	}
	allowed := t.reserve(count, timelineCacheUsage)
	if allowed > 0 && !t.ensureAtlas(len(t.textures)+allowed) {
		allowed = 0
	}
	for _, result := range pending[:allowed] {
		key := t.key(result.at)
		if _, exists := t.textures[key]; exists {
			continue
		}
		if len(t.freeSlots) == 0 && !t.evict() {
			break
		}
		if len(t.freeSlots) == 0 {
			break
		}
		slot := t.freeSlots[len(t.freeSlots)-1]
		t.freeSlots = t.freeSlots[:len(t.freeSlots)-1]
		if C.host_thumb_atlas_upload(C.int(slot), ffmpeg.ThumbnailWidth, ffmpeg.ThumbnailHeight, (*C.uchar)(unsafe.Pointer(&result.pixels[0]))) != 0 {
			u0, v0, u1, v1 := t.slotUVs(slot)
			t.textures[key] = thumbnailTexture{slot: slot, u0: u0, v0: v0, u1: u1, v1: v1, lastUsed: t.view}
		} else {
			t.freeSlots = append(t.freeSlots, slot)
		}
	}
	if allowed < count {
		t.worker.stopBatch()
	}
}

func (t *thumbnailControls) available(private, local uint64) int {
	entries := uint64(len(t.textures))
	return int(min(
		cacheRoom(entries*thumbnailLocalBytes, t.localLimit)/thumbnailLocalBytes,
		cacheRoom(thumbnailHostBytes+entries*thumbnailPrivateBytes, t.privateLimit)/thumbnailPrivateBytes,
		cacheRoom(local, timelineLocalLimit)/thumbnailLocalBytes,
		cacheRoom(private, t.source.privateLimit)/thumbnailPrivateBytes,
	))
}

func (t *thumbnailControls) reserve(want int, usage func(bool) (uint64, uint64, bool)) int {
	private, local, ok := usage(true)
	if !ok {
		return 0
	}
	available := t.available(private, local)
	needed := max(want-available,
		int(overageSlots(private, t.source.privateLimit, thumbnailPrivateBytes)),
		int(overageSlots(local, timelineLocalLimit, thumbnailLocalBytes)))
	evicted := false
	for n := 0; n < needed && t.evict(); n++ {
		evicted = true
	}
	if evicted {
		// Release does not guarantee immediate residency or private commit changes.
		private, local, ok = usage(true)
		if !ok {
			return 0
		}
		available = t.available(private, local)
	}
	return min(want, available)
}

func overageSlots(usage, limit, size uint64) uint64 {
	overage := max(usage, limit) - limit
	return (overage + size - 1) / size
}

func (t *thumbnailControls) evict() bool {
	var oldestKey thumbnailKey
	var oldest thumbnailTexture
	found := false
	for key, texture := range t.textures {
		if texture.lastUsed == t.view {
			continue
		}
		if !found || texture.lastUsed < oldest.lastUsed {
			oldestKey, oldest = key, texture
			found = true
		}
	}
	if found {
		if t.atlasRef != nil {
			t.freeSlots = append(t.freeSlots, oldest.slot)
		}
		delete(t.textures, oldestKey)
	}
	return found
}

func (v *Preview) updateTimelineThumbnails(slots []thumbnailSlot) {
	t := &v.thumbnails
	source := v.timeline.cacheSource
	if len(slots) == 0 || source.path == "" || source.videoStream < 0 {
		t.hide()
		return
	}
	if t.worker == nil {
		t.worker = newThumbnailWorker(v.options.FFmpegPath, func() { C.host_wake() })
		capacity := v.options.ThumbnailCacheCapacity
		if capacity == 0 {
			capacity = DefaultThumbnailCacheCapacity
		}
		capacity = max(maxTimelineThumbnails, min(capacity, MaxThumbnailCacheCapacity))
		t.localLimit = uint64(capacity) * thumbnailLocalBytes
		t.privateLimit = thumbnailHostBytes + uint64(capacity)*thumbnailPrivateBytes
		t.textures = make(map[thumbnailKey]thumbnailTexture, capacity)
	}
	var times [maxTimelineThumbnails]time.Duration
	wanted := times[:0]
	for _, slot := range slots {
		if !slices.Contains(wanted, slot.source) {
			wanted = append(wanted, slot.source)
		}
	}
	changed := source != t.source || !slices.Equal(t.visible, wanted)
	if changed {
		t.source = source
		t.view++
		t.visible = append(t.visible[:0], wanted...)
		for _, at := range wanted {
			key := t.key(at)
			if texture, ok := t.textures[key]; ok {
				texture.lastUsed = t.view
				t.textures[key] = texture
			}
		}
	}
	t.collect()
	if changed {
		var missing []time.Duration
		for _, at := range wanted {
			if _, ok := t.textures[t.key(at)]; !ok {
				missing = append(missing, at)
			}
		}
		if t.reserve(min(1, len(missing)), timelineCacheUsage) == 0 {
			t.worker.stopBatch()
			return
		}
		t.worker.replace(t.generation, source.path, source.videoStream, source.inputFilter, missing)
	}
}

func (t *thumbnailControls) findNearest(at time.Duration) (thumbnailTexture, bool) {
	if t.atlasRef == nil || len(t.textures) == 0 {
		return thumbnailTexture{}, false
	}
	if exact, ok := t.textures[t.key(at)]; ok {
		return exact, true
	}
	var best thumbnailTexture
	bestDist := time.Duration(math.MaxInt64)
	found := false
	for k, tex := range t.textures {
		if k.media != t.source.key || k.stream != t.source.videoStream {
			continue
		}
		d := at - k.at
		if d < 0 {
			d = -d
		}
		if d < bestDist {
			bestDist = d
			best = tex
			found = true
		}
	}
	return best, found
}

func (t *thumbnailControls) drawMosaicTile(draw *imgui.DrawList, slot thumbnailSlot, x1, x2, top, bottom float32) {
	if x2 <= x1 || bottom <= top || t.atlasRef == nil {
		return
	}
	tex, ok := t.findNearest(slot.source)
	if !ok {
		return
	}
	const aspect = float32(ffmpeg.ThumbnailWidth) / ffmpeg.ThumbnailHeight
	tileW := max(1, (bottom-top)*aspect)
	sepCol := themeU32(0x000000, 0.6)
	for x := x1; x < x2; x += tileW {
		w := min(tileW, x2-x)
		frac := min(1, w/tileW)
		uEnd := tex.u0 + (tex.u1-tex.u0)*frac
		draw.AddImageV(*t.atlasRef, imgui.Vec2{X: x, Y: top}, imgui.Vec2{X: x + w, Y: bottom},
			imgui.Vec2{X: tex.u0, Y: tex.v0}, imgui.Vec2{X: uEnd, Y: tex.v1}, 0xffffffff)
		if x+w < x2 {
			draw.AddLine(imgui.Vec2{X: x + w, Y: top}, imgui.Vec2{X: x + w, Y: bottom}, sepCol)
		}
	}
	draw.AddLine(imgui.Vec2{X: x2, Y: top}, imgui.Vec2{X: x2, Y: bottom}, sepCol)
}

// drawNearest draws the cached thumbnail nearest to source time `at` into [pMin,pMax]
// (used for 36×20 clip thumbnails in the Inspector).
func (t *thumbnailControls) drawNearest(draw *imgui.DrawList, at time.Duration, pMin, pMax imgui.Vec2) {
	tex, ok := t.findNearest(at)
	if !ok {
		return
	}
	draw.AddImageV(*t.atlasRef, pMin, pMax, imgui.Vec2{X: tex.u0, Y: tex.v0}, imgui.Vec2{X: tex.u1, Y: tex.v1}, 0xffffffff)
}
