package desktop

/*
#include "native_windows.h"
*/
import "C"

import (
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
)

type thumbnailKey struct {
	media  timelineMediaKey
	stream int
	at     time.Duration
}

type thumbnailTexture struct {
	id       C.uintptr_t
	ref      *imgui.TextureRef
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
}

func (t thumbnailTexture) release() {
	if t.ref != nil {
		t.ref.Destroy()
		C.host_thumbnail_release(t.id)
	}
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
	for key, texture := range t.textures {
		texture.release()
		delete(t.textures, key)
	}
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
	for _, result := range pending[:allowed] {
		key := t.key(result.at)
		if _, exists := t.textures[key]; exists {
			continue
		}
		id := C.host_thumbnail_create(ffmpeg.ThumbnailWidth, ffmpeg.ThumbnailHeight, (*C.uchar)(unsafe.Pointer(&result.pixels[0])))
		if id != 0 {
			t.textures[key] = thumbnailTexture{id: id, ref: imgui.NewTextureRefTextureID(imgui.TextureID(id)), lastUsed: t.view}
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
		oldest.release()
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

func (t *thumbnailControls) draw(draw *imgui.DrawList, slot thumbnailSlot, x1, x2, top, bottom float32) {
	texture := t.textures[t.key(slot.source)]
	if texture.ref == nil {
		return
	}
	const aspect = float32(ffmpeg.ThumbnailWidth) / ffmpeg.ThumbnailHeight
	width := min(x2-x1, (bottom-top)*aspect)
	if width <= 0 {
		return
	}
	height := width / aspect
	x := x1 + (x2-x1-width)/2
	y := top + (bottom-top-height)/2
	draw.AddImageV(*texture.ref, imgui.Vec2{X: x, Y: y}, imgui.Vec2{X: x + width, Y: y + height}, imgui.Vec2{}, imgui.Vec2{X: 1, Y: 1}, 0xffffffff)
}
