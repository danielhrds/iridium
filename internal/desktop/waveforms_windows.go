package desktop

/*
#include "native_windows.h"
*/
import "C"

import (
	"math"
	"slices"
	"time"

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

func (w *waveformControls) draw(v *Preview, rows timelineAudioRows, left, width, scale float32, project func(time.Duration) float32) {
	if w.view.span == 0 || len(w.cache) == 0 {
		return
	}
	u := &v.timeline
	geometry := waveformGeometry{
		view:         w.view,
		width:        width,
		rowHeight:    rows.height,
		rowGap:       rows.gap,
		scale:        scale,
		dataRevision: w.dataRevision,
	}
	if w.geometry != geometry {
		w.geometry = geometry
		w.columns = w.columns[:0]
		clipGap := 2 * scale
		for index := u.first; index < u.last; index++ {
			clip := u.index.At(index)
			x1 := max(left, project(clip.Start)) - left
			x2 := min(left+width, project(clip.End)-clipGap) - left
			w.projectClip(v, index, clip, rows, u.audioTracks, x1, x2, scale)
		}
		w.rebuildBatch()
	}
	drawWaveformBatch(left, rows.top, w.batch)
}

func (w *waveformControls) rebuildBatch() {
	maxRects := len(w.columns) * 2
	if cap(w.batch) < maxRects {
		w.batch = make([]waveformBatchRect, 0, min(2*waveformMaxColumns, max(512, maxRects)))
	}
	w.batch = w.batch[:0]
	for _, col := range w.columns {
		w.batch = append(w.batch, waveformBatchRect{
			X0: col.left, Y0: col.top, X1: col.right, Y1: col.bottom, Col: col.peakCol,
		})
		if col.rmsBottom-col.rmsTop >= 0.5 && col.rmsCol != 0 {
			w.batch = append(w.batch, waveformBatchRect{
				X0: col.left, Y0: col.rmsTop, X1: col.right, Y1: col.rmsBottom, Col: col.rmsCol,
			})
		}
	}
}

func (w *waveformControls) projectClip(v *Preview, clipIndex int, clip editing.TimelineClip, rows timelineAudioRows, tracks []timelineAudioTrack, x1, x2, scale float32) {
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
	topPad := min(14*scale, rows.height*0.25)
	botPad := min(2*scale, rows.height*0.08)
	waveH := max(2, rows.height-topPad-botPad)
	halfH := waveH * 0.48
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
			stream := tracks[row].stream
			if v.segments.list.AudioDetached(clipIndex, stream) {
				continue
			}
			peak, ok := w.peak(stream, from, to)
			if !ok {
				continue
			}
			waveRGB, _ := trackWaveAndBody(row, false)
			rowY := float32(row) * (rows.height + rows.gap)
			center := rowY + topPad + waveH*0.5
			hi := waveformDisplayLevel(peak.High)
			lo := waveformDisplayLevel(peak.Low)
			if hi == 0 && lo == 0 {
				w.addColumn(waveformColumn{
					left: left, right: right,
					top: center - 0.5, bottom: center + 0.5,
					peakCol: themeU32(waveRGB, 0.30),
				})
				continue
			}
			pTop := center - max(0.5, hi*halfH)
			pBot := center + max(0.5, lo*halfH)
			rms := min(max(hi, lo), waveformDisplayLevelU16(peak.RMS))
			rHalf := rms * halfH
			rTop := max(pTop, center-rHalf)
			rBot := min(pBot, center+rHalf)
			w.addColumn(waveformColumn{
				left: left, right: right,
				top: pTop, bottom: pBot,
				rmsTop: rTop, rmsBottom: rBot,
				peakCol: themeU32(waveRGB, 0.45),
				rmsCol:  themeU32(waveRGB, 1.0),
			})
		}
		left = right
	}
}
