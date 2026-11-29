package desktop

/*
#include "native_windows.h"
*/
import "C"

import (
	"math"
	"slices"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/editing"
)

func (v *Preview) updateTimelineWaveforms(rows timelineAudioRows, span time.Duration) {
	w, u := &v.waveforms, &v.timeline
	if rows.first >= rows.last || span <= 0 || !v.controlsAvailable() {
		w.hide()
		return
	}
	view := waveformView{start: u.viewport.start, span: span, source: u.audioGeneration, revision: u.revision, audioRevision: v.segments.list.AudioRevision(), first: rows.first, last: rows.last}
	room := func() uint64 {
		private, _, ok := timelineCacheUsage(false)
		if !ok {
			return 0
		}
		return cacheRoom(private, u.cacheSource.privateLimit)
	}
	if w.worker == nil {
		w.worker = newWaveformWorker(v.options.FFmpegPath, func() { C.host_wake() })
		w.cache = make(map[waveformKey]cachedWaveform, waveformCacheTiles)
	}
	if w.view == view {
		w.collect(view.source, room)
		return
	}
	w.view = view
	w.media = u.cacheSource.key
	tracks := u.audioTracks[rows.first:min(rows.last, rows.first+waveformViewTiles)]
	level, indexes := waveformTileIndexes(&u.index, view.start, view.span, waveformViewTiles/len(tracks))
	w.level = level
	wanted := make([]waveformRequest, 0, len(tracks)*len(indexes))
	for _, track := range tracks {
		first, last := u.index.Visible(view.start, view.start+view.span)
		if !v.segments.list.HasLinkedAudio(track.stream, first, last) {
			continue
		}
		if track.rate <= 0 || track.channels <= 0 {
			continue
		}
		for _, index := range indexes {
			wanted = append(wanted, waveformRequest{key: waveformKey{media: w.media, stream: track.stream, level: level, index: index}, rate: track.rate, channels: track.channels})
		}
	}
	slices.SortFunc(wanted, func(a, b waveformRequest) int { return compareWaveformRequest(a, b.key) })
	if slices.Equal(w.wanted, wanted) {
		w.collect(view.source, room)
		return
	}
	w.wanted = wanted
	w.tick++
	for _, request := range wanted {
		if entry, exists := w.cache[request.key]; exists {
			entry.used = w.tick
			w.cache[request.key] = entry
		}
	}
	w.collect(view.source, room)
	missing := make([]waveformRequest, 0, len(wanted))
	for _, request := range wanted {
		if !w.cachedOrJoined(request.key) {
			missing = append(missing, request)
		}
	}
	if len(missing) != 0 && room() < uint64(waveformDecodeReserve) {
		w.worker.stop()
		return
	}
	w.worker.replace(waveformBatch{
		source: view.source, path: u.audioPath, duration: v.selection.rangeValue.duration, requests: missing,
	})
}

func (w *waveformControls) draw(draw *imgui.DrawList, u *timelineControls, rows timelineAudioRows, left, width float32, project func(time.Duration) float32) {
	if w.view.span == 0 || len(w.cache) == 0 {
		return
	}
	geometry := waveformGeometry{view: w.view, width: width, rowHeight: rows.height, dataRevision: w.dataRevision}
	if w.geometry != geometry {
		w.geometry = geometry
		w.columns = w.columns[:0]
		for index := u.first; index < u.last; index++ {
			clip := u.index.At(index)
			x1 := max(left, project(clip.Start)) + 1 - left
			x2 := min(left+width, project(clip.End)) - 1 - left
			w.projectClip(clip, rows, u.audioTracks, x1, x2)
		}
	}
	signal := imgui.ColorU32Col(imgui.ColText)
	baseline := imgui.ColorU32Col(imgui.ColTextDisabled)
	for _, column := range w.columns {
		color := signal
		if column.bottom-column.top <= 1 {
			color = baseline
		}
		draw.AddRectFilled(imgui.Vec2{X: left + column.left, Y: rows.top + column.top},
			imgui.Vec2{X: left + column.right, Y: rows.top + column.bottom}, color)
	}
}

func (w *waveformControls) projectClip(clip editing.TimelineClip, rows timelineAudioRows, tracks []timelineAudioTrack, x1, x2 float32) {
	if x2 <= x1 {
		return
	}
	start := clip.SourceStart + max(0, w.view.start-clip.Start)
	end := clip.SourceEnd - max(0, clip.End-(w.view.start+w.view.span))
	length := end - start
	if length <= 0 {
		return
	}
	columns := max(1, int(math.Ceil(float64(x2-x1)/2)))
	height := (rows.height - 8) / 2
	columnWidth := (x2 - x1) / float32(columns)
	left := x1
	for column := range columns {
		if len(w.columns) == waveformMaxColumns {
			return
		}
		from := start + time.Duration(float64(length)*float64(column)/float64(columns))
		to := start + time.Duration(float64(length)*float64(column+1)/float64(columns))
		if from >= end {
			break
		}
		to = min(end, max(from+1, to))
		right := x1 + columnWidth*float32(column+1)
		for row := rows.first; row < rows.last; row++ {
			peak, ok := w.peak(tracks[row].stream, from, to)
			if !ok {
				continue
			}
			center := (float32(row) + .5) * rows.height
			top := center - max(.5, waveformDisplayLevel(peak.High)*height)
			bottom := center + max(.5, waveformDisplayLevel(peak.Low)*height)
			w.addColumn(waveformColumn{left: left, right: right, top: top, bottom: bottom})
		}
		left = right
	}
}
