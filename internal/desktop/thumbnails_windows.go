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
	"video-editor/internal/probe"
	"video-editor/internal/videofilter"
)

type thumbnailTexture struct {
	id       C.uintptr_t
	ref      *imgui.TextureRef
	lastUsed uint64
}

type thumbnailControls struct {
	worker     *thumbnailWorker
	generation uint64
	view       uint64
	capacity   int
	visible    []time.Duration
	textures   map[time.Duration]thumbnailTexture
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

func (t *thumbnailControls) clear() {
	t.hide()
	t.generation++
	for at, texture := range t.textures {
		texture.release()
		delete(t.textures, at)
	}
}

func (t *thumbnailControls) collect() {
	for range cap(t.worker.results) {
		select {
		case result := <-t.worker.results:
			if result.source != t.generation || len(result.pixels) != ffmpeg.ThumbnailWidth*ffmpeg.ThumbnailHeight*4 {
				continue
			}
			if _, exists := t.textures[result.at]; exists {
				continue
			}
			visible := slices.Contains(t.visible, result.at)
			if !visible && len(t.textures) == t.capacity {
				continue
			}
			id := C.host_thumbnail_create(ffmpeg.ThumbnailWidth, ffmpeg.ThumbnailHeight, (*C.uchar)(unsafe.Pointer(&result.pixels[0])))
			if id == 0 {
				continue
			}
			if len(t.textures) == t.capacity {
				t.evict()
			}
			lastUsed := t.view - 1
			if visible {
				lastUsed = t.view
			}
			t.textures[result.at] = thumbnailTexture{id: id, ref: imgui.NewTextureRefTextureID(imgui.TextureID(id)), lastUsed: lastUsed}
		default:
			return
		}
	}
}

func (t *thumbnailControls) evict() {
	var oldestAt time.Duration
	var oldest thumbnailTexture
	for at, texture := range t.textures {
		if texture.lastUsed == t.view {
			continue
		}
		if oldest.ref == nil || texture.lastUsed < oldest.lastUsed || texture.lastUsed == oldest.lastUsed && at < oldestAt {
			oldestAt, oldest = at, texture
		}
	}
	// Capacity covers all visible slots, so a full cache always has room
	// to replace an offscreen texture when another visible slot is missing.
	oldest.release()
	delete(t.textures, oldestAt)
}

func (v *Preview) updateTimelineThumbnails(slots []thumbnailSlot) {
	t := &v.thumbnails
	if len(slots) == 0 {
		t.hide()
		return
	}
	if t.worker == nil {
		t.worker = newThumbnailWorker(v.options.FFmpegPath, func() { C.host_wake() })
		t.capacity = v.options.ThumbnailCacheCapacity
		if t.capacity == 0 {
			t.capacity = DefaultThumbnailCacheCapacity
		}
		t.capacity = max(maxTimelineThumbnails, min(t.capacity, MaxThumbnailCacheCapacity))
		t.textures = make(map[time.Duration]thumbnailTexture)
	}
	var times [maxTimelineThumbnails]time.Duration
	for i, slot := range slots {
		times[i] = slot.source
	}
	wanted := times[:len(slots)]
	changed := !slices.Equal(t.visible, wanted)
	if changed {
		t.view++
		t.visible = append(t.visible[:0], wanted...)
		for _, at := range wanted {
			if texture, ok := t.textures[at]; ok {
				texture.lastUsed = t.view
				t.textures[at] = texture
			}
		}
	}
	t.collect()
	if changed {
		var missing []time.Duration
		for _, at := range wanted {
			if _, ok := t.textures[at]; !ok {
				missing = append(missing, at)
			}
		}
		if len(missing) == 0 {
			t.worker.stopBatch()
			return
		}
		source := v.Source()
		var stream *probe.Stream
		for i := range source.Metadata.Streams {
			candidate := &source.Metadata.Streams[i]
			if candidate.Index < 0 || candidate.Video == nil || candidate.Video.AttachedPicture {
				continue
			}
			if stream == nil || candidate.Default {
				stream = candidate
			}
			if candidate.Default {
				break
			}
		}
		if source.Loading || source.Error != "" || stream == nil {
			t.hide()
			return
		}
		t.worker.replace(t.generation, source.Metadata.Path, stream.Index, videofilter.RGBInputFilter(*stream.Video), missing)
	}
}

func (t *thumbnailControls) draw(draw *imgui.DrawList, slot thumbnailSlot, x1, x2, top, bottom float32) {
	texture := t.textures[slot.source]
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
