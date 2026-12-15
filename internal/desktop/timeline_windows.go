package desktop

import (
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/editing"
	"video-editor/internal/ffmpeg"
)

const timelineScrubRefineDelay = 100 * time.Millisecond

type timelineControls struct {
	index             editing.Timeline
	viewport          timelineViewport
	dragging          bool
	scrubMovedAt      time.Time
	scrubRefined      bool
	scrubRefinedPos   time.Duration
	scrubTimer        *time.Timer
	focused           bool
	wholeSelected     bool
	escapeHandled     bool
	revision          uint64
	mark              timelineMark
	markDrag          timelineMarkDrag
	trimDrag          timelineTrimDrag
	first             int
	last              int
	rulerMin          imgui.Vec2
	rulerMax          imgui.Vec2
	videoTop          float32
	videoBottom       float32
	importedTop       float32
	importedRowH      float32
	slots             []thumbnailSlot
	audioGeneration   uint64
	audioPath         string
	audioTracks       []timelineAudioTrack
	cacheSource       timelineCacheSource
	audioAligned      bool
	audioMonitor      int
	soloActive        bool
	soloStream        int
	monitorBeforeSolo int
	previewAudio      previewAudioRevision
	audioRequest      uint64
	audioMenu         audioClipMenu
	detachMenu        detachAudioMenu

	// Inline range editor popup state.
	rangeEditIn  string
	rangeEditOut string
	rangeEditErr string

	// Cached strings to avoid per-frame allocations.
	cachedSrcPath  string
	cachedSrcBase  string
	cachedRngAct   bool
	cachedRngStart time.Duration
	cachedRngEnd   time.Duration
	cachedRngText  string
}

func (v *Preview) syncTimeline() {
	v.syncImportedAudio()
	u := &v.timeline
	u.index.Sync(&v.segments.list, v.selection.rangeValue.duration)
	if revision := v.segments.list.Revision(); u.revision != revision || u.mark.end > u.index.Duration() {
		u.revision = revision
		u.mark, u.markDrag, u.trimDrag = timelineMark{}, timelineMarkDrag{}, timelineTrimDrag{}
		u.wholeSelected = false
	}
}

func (v *Preview) seekTimeline(position time.Duration) {
	if v.controlsAvailable() {
		playing := v.timelinePlaying()
		v.seekTimelineAt(position, playing)
		if playing {
			v.movePlayStart(position)
		}
	}
}

func (v *Preview) seekTimelineAt(position time.Duration, resume bool) {
	if position >= v.timeline.index.Duration() && v.timelineDuration() > v.timeline.index.Duration() {
		v.setAudioTail(position, resume, time.Now())
		return
	}
	source, clip, ok := v.timeline.index.SourceTime(position)
	if ok {
		v.seekTimelineSource(source, clip, resume)
	}
}

func (v *Preview) clearTimelineScrubRefine() {
	u := &v.timeline
	if u.scrubTimer != nil {
		u.scrubTimer.Stop()
		u.scrubTimer = nil
	}
	u.scrubMovedAt, u.scrubRefined, u.scrubRefinedPos = time.Time{}, false, 0
}

func (v *Preview) finishTimelineScrub(source time.Duration, clip int) {
	u := &v.timeline
	u.dragging, v.scrubbing = false, false
	refined := u.scrubRefined && u.scrubRefinedPos == source
	v.clearTimelineScrubRefine()
	if v.seekResume {
		// Releasing a scrub made during playback moves the start point to the release position.
		if v.inAudioTail() && clip < 0 {
			v.movePlayStart(v.importedAudio.tail.position)
		} else {
			v.movePlayStartToSource(source)
		}
	}
	if v.inAudioTail() && clip < 0 {
		v.setAudioTail(v.importedAudio.tail.position, v.seekResume, time.Now())
		return
	}
	atEnd := clip >= 0 && source == u.index.At(clip).SourceEnd
	if refined && !v.inAudioTail() && (v.segments.list.WholeSource() && v.timelineDuration() == u.index.Duration() || !v.seekResume && !atEnd) {
		v.updateTransport()
		return
	}
	v.seekTimelineSource(source, clip, v.seekResume)
}

func (v *Preview) seekTimelineSource(source time.Duration, clip int, resume bool) {
	if !v.controlsAvailable() {
		v.seekResume = false
		return
	}
	atEnd := clip >= 0 && source == v.timeline.index.At(clip).SourceEnd
	if v.segments.list.WholeSource() && v.timelineDuration() == v.timeline.index.Duration() && !v.inAudioTail() {
		v.Seek(source)
		return
	}
	v.seekResume = false
	if resume && clip >= 0 && !atEnd && v.startSequenceClip(clip, source) {
		return
	}
	if resume {
		v.player.SetPaused(true)
	}
	if v.Seek(source) != 0 && atEnd {
		v.sequence = sequencePlayback{revision: v.segments.list.Revision(), ended: true}
	}
}

func (v *Preview) DrawTimeline() {
	v.syncTimeline()
	u := &v.timeline
	u.escapeHandled = false
	s := uiScale()
	duration := v.timelineDuration()
	span := u.viewport.span(duration)
	available := v.controlsAvailable() && v.state.Seekable && duration > 0 && u.index.Err() == nil
	focused := windowFocused() && v.picker == nil && !v.wantDialog

	// 1. 32 px top toolbar (Split, Remove range, Range + Play, Zoom slider + Fit to window).
	span = v.drawTimelineToolbar(s, duration, span, available)

	// 2. Optional slim notice strip (proxy hint or error — 0 px when clean).
	v.drawTimelineNotices(s)

	// 3. Reserve slim 8 px bottom pan bar only when zoomed.
	panBarH := float32(0)
	if duration > span && span > 0 {
		panBarH = 10 * s
	}

	avail := imgui.ContentRegionAvail()
	bodyH := max(1, avail.Y-panBarH)
	imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, imgui.Vec2{})
	imgui.PushStyleColorVec4(imgui.ColChildBg, themeVec4(themeColBg, 1))
	childOpen := imgui.BeginChildStrV("##timeline_body", imgui.Vec2{X: max(1, avail.X), Y: bodyH}, 0, imgui.WindowFlagsNoScrollWithMouse)
	imgui.PopStyleColor()
	imgui.PopStyleVar()

	if childOpen {
		origin := imgui.CursorScreenPos()
		width := max(1, imgui.ContentRegionAvail().X)
		headerW := min(width*0.35, 160*s)
		left := origin.X + headerW
		trackWidth := max(1, width-headerW)

		laneGap := max(1, float32(math.Round(float64(1*s))))
		rulerH := float32(math.Round(float64(24 * s)))
		videoH := float32(math.Round(float64(60 * s)))
		audioH := float32(math.Round(float64(64 * s)))
		importedH := float32(math.Round(float64(40 * s)))

		rulerTop := origin.Y
		rulerBottom := rulerTop + rulerH
		videoTop := rulerBottom + laneGap
		videoBottom := videoTop + videoH
		audioTop := videoBottom + laneGap
		audio := timelineAudioRows{top: audioTop, height: audioH, gap: laneGap}
		importedTop := audio.y(len(u.audioTracks))
		importedStride := importedH + laneGap
		contentH := importedTop + float32(len(v.importedAudio.tracks))*importedStride - origin.Y
		surfaceH := max(bodyH, contentH)

		u.rulerMin = imgui.Vec2{X: left, Y: rulerTop}
		u.rulerMax = imgui.Vec2{X: left + trackWidth, Y: rulerBottom}
		u.videoTop, u.videoBottom = videoTop, videoBottom
		u.importedTop, u.importedRowH = importedTop, importedH

		imgui.InvisibleButton("##timeline surface", imgui.Vec2{X: width, Y: surfaceH})
		hovered, active := imgui.IsItemHovered(), imgui.IsItemActive()
		activated := imgui.IsItemActivated()
		if hovered && imgui.IsMouseClickedBoolV(imgui.MouseButtonRight, false) {
			imgui.SetWindowFocus()
		}
		u.focused = imgui.IsWindowFocusedV(imgui.FocusedFlagsRootAndChildWindows)
		visible := imgui.IsItemVisible()
		mouse := imgui.MousePos()

		// Wheel: Ctrl+wheel zooms anchored at cursor; Shift+wheel or horizontal wheel pans;
		// plain wheel scrolls vertically if scrollable, else pans horizontally.
		if hovered {
			imgui.SetItemKeyOwner(imgui.KeyMouseWheelY)
			imgui.SetItemKeyOwner(imgui.KeyMouseWheelX)
			io := imgui.CurrentIO()
			wheel, horizontal := io.MouseWheel(), io.MouseWheelH()
			if focused && (wheel != 0 || horizontal != 0) {
				if available && io.KeyCtrl() && wheel != 0 {
					u.viewport.setZoom(u.viewport.zoom*math.Pow(1.25, float64(wheel)), float64((mouse.X-left)/trackWidth), duration)
					span = u.viewport.span(duration)
				} else if available && (io.KeyShift() || horizontal != 0 || imgui.ScrollMaxY() <= 0) {
					u.viewport.start -= time.Duration(float64(span) * float64(wheel+horizontal) / 5)
					span = u.viewport.span(duration)
				} else if wheel != 0 && imgui.ScrollMaxY() > 0 {
					imgui.SetScrollYFloat(max(0, min(imgui.ScrollMaxY(), imgui.ScrollY()-wheel*audioH*0.5)))
				}
			}
		}

		project := func(pos time.Duration) float32 {
			if span <= 0 {
				return left
			}
			return left + float32(float64(pos-u.viewport.start)/float64(span))*trackWidth
		}
		mousePosDur := u.viewport.position(float64((mouse.X-left)/trackWidth), duration)

		v.handleTimelineAudio(audio, mouse, left, s, mousePosDur, hovered && available && focused, activated)
		v.handleVideoAudioDetach(mouse, videoTop, videoBottom, left, mousePosDur, hovered && available && focused)
		v.handleImportedAudio(importedTop, importedH, laneGap, mouse, left, s, mousePosDur, hovered, activated, available && focused && !v.exportBusy(), project)

		edge, clipIndex := selectionNone, -1
		hoverEdge, hoverClip := selectionNone, -1
		if (hovered || activated) && available && focused && mouse.X >= left {
			radius := 8 * s
			if mouse.Y >= videoTop && mouse.Y < videoBottom {
				if _, index, ok := u.index.SourceTime(mousePosDur); ok {
					clipIndex = index
					clip := u.index.At(index)
					x1, x2 := project(clip.Start), project(clip.End)
					edge = timelineEdgeAt(mouse.X, x1, x2, min(radius, (x2-x1)/3))
					hoverEdge, hoverClip = edge, index
				}
			} else if mouse.Y >= rulerTop && mouse.Y < rulerBottom && u.mark.active() {
				edge = timelineEdgeAt(mouse.X, project(u.mark.start), project(u.mark.end), 6*s)
			}
		}

		if available && focused && mouse.X >= left {
			if hovered && mouse.Y >= rulerTop && mouse.Y < rulerBottom && imgui.IsMouseDoubleClicked(imgui.MouseButtonLeft) {
				u.mark = timelineMark{}
			}
			if activated {
				if mouse.Y >= rulerTop && mouse.Y < importedTop {
					v.importedAudio.selected = 0
				}
				switch {
				case mouse.Y >= rulerTop && mouse.Y < rulerBottom:
					if edge != selectionNone {
						u.beginMark(min(mousePosDur, u.index.Duration()), edge)
					} else if imgui.CurrentIO().KeyShift() {
						u.beginMark(min(mousePosDur, u.index.Duration()), selectionNone)
					} else {
						v.seekTarget = v.cursorPosition()
						v.seekResume = v.seekResume || v.timelinePlaying()
						v.clearSequencePlayback()
						v.clearTimelineScrubRefine()
						v.scrubbing, u.dragging = true, true
						v.player.SetPaused(true)
					}
				case mouse.Y >= videoTop && mouse.Y < videoBottom && clipIndex >= 0:
					if edge != selectionNone {
						u.beginTrim(mousePosDur, clipIndex, edge)
					} else if v.segments.list.WholeSource() {
						u.wholeSelected = true
					} else {
						v.loadSegment(clipIndex)
						v.followSelectionEdge(selectionIn)
					}
				case mouse.Y >= audioTop && mouse.Y < importedTop:
					if _, idx, ok := u.index.SourceTime(mousePosDur); ok {
						if v.segments.list.WholeSource() {
							u.wholeSelected = true
						} else {
							v.loadSegment(idx)
						}
					}
				}
			}
		}

		if v.updateTimelineGesture(min(mousePosDur, u.index.Duration()), active, available && focused) {
			duration = v.timelineDuration()
			span = u.viewport.span(duration)
		}
		if edge != selectionNone || (u.markDrag.active && u.markDrag.edge != selectionNone) || u.trimDrag.edge != selectionNone {
			imgui.SetMouseCursor(imgui.MouseCursorResizeEW)
		}

		if u.dragging {
			srcPos, clip, mapped := u.index.SourceTime(mousePosDur)
			tail := mousePosDur >= u.index.Duration() && duration > u.index.Duration()
			if available && focused && active && imgui.IsMouseDown(imgui.MouseButtonLeft) {
				if tail {
					v.clearTimelineScrubRefine()
					v.importedAudio.tail = audioTail{active: true, position: mousePosDur}
				} else if mapped && (v.inAudioTail() || srcPos != v.seekTarget && imgui.IsMouseDragging(imgui.MouseButtonLeft)) {
					v.importedAudio.tail = audioTail{}
					if id := v.player.SeekApproximate(srcPos); id != 0 {
						v.trackSeek(id, srcPos)
						v.clearTimelineScrubRefine()
						u.scrubMovedAt = time.Now()
						u.scrubTimer = time.AfterFunc(timelineScrubRefineDelay, requestRedraw)
					}
				} else if mapped && !u.scrubRefined && !u.scrubMovedAt.IsZero() && time.Since(u.scrubMovedAt) >= timelineScrubRefineDelay {
					if v.Seek(srcPos) != 0 {
						if u.scrubTimer != nil {
							u.scrubTimer.Stop()
							u.scrubTimer = nil
						}
						u.scrubRefined = true
						u.scrubRefinedPos = srcPos
					}
				}
			} else if available && focused && tail && imgui.IsMouseReleased(imgui.MouseButtonLeft) {
				v.importedAudio.tail = audioTail{active: true, position: mousePosDur}
				v.finishTimelineScrub(0, -1)
			} else if available && focused && mapped && imgui.IsMouseReleased(imgui.MouseButtonLeft) {
				v.finishTimelineScrub(srcPos, clip)
			} else {
				v.finishTimelineScrub(v.seekTarget, -1)
			}
		}

		draw := imgui.WindowDrawList()
		draw.PushClipRectV(origin, imgui.Vec2{X: origin.X + width, Y: origin.Y + surfaceH}, true)
		draw.AddRectFilled(origin, imgui.Vec2{X: origin.X + width, Y: origin.Y + surfaceH}, themeU32(themeColBg, 1))

		// Track header column (140 px, right border 1 px #262928).
		draw.AddLine(imgui.Vec2{X: left - 1, Y: origin.Y}, imgui.Vec2{X: left - 1, Y: origin.Y + surfaceH}, themeU32(themeColLineSoft, 1))

		// V1 header (60 px).
		vChipH := videoH * 0.55
		vChipY := videoTop + (videoH-vChipH)*0.5
		draw.AddRectFilledV(imgui.Vec2{X: origin.X + 10*s, Y: vChipY}, imgui.Vec2{X: origin.X + 13*s, Y: vChipY + vChipH}, themeU32(themeColV1Chip, 1), 1.5*s, 0)
		pushThemeFont(themeFontMono, 10)
		v1Sz := imgui.CalcTextSize("V1")
		draw.AddTextVec2(imgui.Vec2{X: origin.X + 21*s, Y: videoTop + (videoH-v1Sz.Y)*0.5}, themeU32(themeColTextFaint, 1), "V1")
		popThemeFont()
		pushThemeFont(themeFontUI, 12)
		draw.AddTextVec2(imgui.Vec2{X: origin.X + 21*s + v1Sz.X + 6*s, Y: videoTop + (videoH-imgui.TextLineHeight())*0.5}, themeU32(themeColText, 1), "Video")
		popThemeFont()

		// A1..An headers (64 px each) & waveform prep.
		if len(u.audioTracks) > 0 {
			audio.clip(draw.ClipRectMin().Y, draw.ClipRectMax().Y, len(u.audioTracks))
			if audio.first < audio.last {
				v.drawTimelineAudioHeaders(draw, audio, origin.X, left, s, mouse, hovered && focused)
			}
		}
		v.updateTimelineWaveforms(audio, span)

		// M1..Mn headers (40 px each).
		if len(v.importedAudio.tracks) > 0 {
			v.drawImportedAudioHeaders(draw, importedTop, importedH, laneGap, origin.X, left, s, mouse, hovered && focused)
		}

		// Right tracks pane clipped to [left, left+trackWidth].
		draw.PushClipRectV(imgui.Vec2{X: left, Y: origin.Y}, imgui.Vec2{X: left + trackWidth, Y: origin.Y + surfaceH}, true)

		// 24 px Ruler with adaptive 9/6/3 px ticks and 4 px #9FA5A2 range bar at bottom.
		v.drawTimelineRuler(draw, left, trackWidth, rulerTop, rulerBottom, s, span, project)

		// Video clips (60 px) with continuous single-atlas thumbnail mosaic.
		u.first, u.last = u.index.Visible(u.viewport.start, u.viewport.start+span)
		u.slots = u.slots[:0]
		const thumbAspect = float32(ffmpeg.ThumbnailWidth) / float32(ffmpeg.ThumbnailHeight)
		tileW := max(1, videoH*thumbAspect)
		if available && visible && videoBottom > draw.ClipRectMin().Y && videoTop < draw.ClipRectMax().Y {
			u.slots = timelineThumbnailSlots(u.slots, &u.index, u.viewport.start, span, max(1, int(math.Ceil(float64(trackWidth/tileW)))))
		}
		v.updateTimelineThumbnails(u.slots)

		srcBase := v.cachedSourceBaseName()
		clipGap := 2 * s
		slots := u.slots
		for index := u.first; index < u.last; index++ {
			clip := u.index.At(index)
			x1 := max(left, project(clip.Start))
			x2 := min(left+trackWidth, project(clip.End)-clipGap)
			if x2 <= x1 {
				x2 = min(left+trackWidth, x1+2)
			}
			pMin := imgui.Vec2{X: x1, Y: videoTop}
			pMax := imgui.Vec2{X: x2, Y: videoBottom}
			draw.AddRectFilledV(pMin, pMax, themeU32(0x0B0C0C, 1), 1*s, 0)

			draw.PushClipRectV(pMin, pMax, true)
			for len(slots) > 0 && slots[0].clip < index {
				slots = slots[1:]
			}
			covered := x1
			for len(slots) > 0 && slots[0].clip == index {
				slot := slots[0]
				sx1 := max(x1, project(slot.start))
				sx2 := min(x2, project(slot.end))
				if sx1 > covered+0.5 {
					v.thumbnails.drawMosaicTile(draw, thumbnailSlot{clip: index, source: clip.SourceStart}, covered, sx1, videoTop, videoBottom)
				}
				v.thumbnails.drawMosaicTile(draw, slot, sx1, sx2, videoTop, videoBottom)
				if sx2 > covered {
					covered = sx2
				}
				slots = slots[1:]
			}
			if covered < x2-0.5 {
				v.thumbnails.drawMosaicTile(draw, thumbnailSlot{clip: index, source: clip.SourceEnd}, covered, x2, videoTop, videoBottom)
			}

			// Top dark gradient + clip name overlay.
			gradBot := min(videoBottom, videoTop+18*s)
			draw.AddRectFilledMultiColor(pMin, imgui.Vec2{X: x2, Y: gradBot},
				themeU32(0x000000, 0.55), themeU32(0x000000, 0.55), 0, 0)
			if x2-x1 > 28*s {
				pushThemeFont(themeFontSmall, 10)
				label := srcBase
				if x2-x1 > 120*s {
					label = srcBase + " · " + shortRulerClock(clip.SourceStart) + " – " + shortRulerClock(clip.SourceEnd)
				}
				draw.AddTextVec2(imgui.Vec2{X: x1 + 6*s, Y: videoTop + 2*s}, 0xffffffff, label)
				popThemeFont()
			}

			// 6 px translucent white trim hover handle on hovered/active edge.
			activeTrimEdge := selectionNone
			if u.trimDrag.edge != selectionNone && u.trimDrag.index == index {
				activeTrimEdge = u.trimDrag.edge
			} else if hoverClip == index && hoverEdge != selectionNone {
				activeTrimEdge = hoverEdge
			}
			if activeTrimEdge == selectionIn {
				draw.AddRectFilled(pMin, imgui.Vec2{X: min(x2, x1+6*s), Y: videoBottom}, themeU32(0xFFFFFF, 0.70))
			} else if activeTrimEdge == selectionOut {
				draw.AddRectFilled(imgui.Vec2{X: max(x1, x2-6*s), Y: videoTop}, pMax, themeU32(0xFFFFFF, 0.70))
			}
			draw.PopClipRect()

			selected := (v.segments.list.WholeSource() && u.wholeSelected) || (!v.segments.list.WholeSource() && index == v.segments.selected)
			if selected {
				draw.AddRectV(imgui.Vec2{X: x1 + 1, Y: videoTop + 1}, imgui.Vec2{X: x2 - 1, Y: videoBottom - 1}, themeU32(themeColAccent, 1), 1*s, 2*s, 0)
			}
		}

		// Embedded audio clip bodies -> 1 batched Peak+RMS waveform draw call -> overlays (gain/title/mute/badge).
		v.drawTimelineAudioClipBodies(draw, audio, left, left+trackWidth, s, project)
		v.waveforms.draw(v, audio, left, trackWidth, s, project)
		v.drawTimelineAudioClipOverlays(draw, audio, left, left+trackWidth, s, project)

		// Imported audio clips (M1..Mn).
		if len(v.importedAudio.tracks) > 0 {
			v.drawImportedAudioClips(draw, importedTop, importedH, laneGap, left, left+trackWidth, s, project)
		}

		// Trim guide line.
		if drag := u.trimDrag; drag.edge != selectionNone {
			at := drag.clip.Start
			if drag.edge == selectionIn {
				at += drag.target - drag.clip.SourceStart
			} else {
				at = drag.clip.End + (drag.target - drag.clip.SourceEnd)
			}
			x := project(at)
			draw.AddLineArgs(imgui.Vec2{X: x, Y: videoTop}, imgui.Vec2{X: x, Y: videoBottom}, 0xffffffff, 2)
		}

		// Translucent marked range overlay across all tracks below ruler.
		if u.mark.active() {
			inX := max(left, project(u.mark.start))
			outX := min(left+trackWidth, project(u.mark.end))
			if outX > inX {
				draw.AddRectFilled(imgui.Vec2{X: inX, Y: rulerBottom}, imgui.Vec2{X: outX, Y: origin.Y + surfaceH}, themeU32(0xFFFFFF, 0.045))
				borderCol := themeU32(0xFFFFFF, 0.22)
				draw.AddLine(imgui.Vec2{X: inX, Y: rulerBottom}, imgui.Vec2{X: inX, Y: origin.Y + surfaceH}, borderCol)
				draw.AddLine(imgui.Vec2{X: outX, Y: rulerBottom}, imgui.Vec2{X: outX, Y: origin.Y + surfaceH}, borderCol)
			}
		}

		draw.PopClipRect() // right tracks pane

		// While playing, a dashed marker shows where Play/stop will return.
		if v.showPlayStart() {
			if sx := project(v.playStart.at); sx >= left-1 && sx <= left+trackWidth+1 {
				drawPlayStartMarker(draw, sx, rulerTop, origin.Y+surfaceH)
			}
		}

		// Emerald playhead: 1 px vertical line + 13×14 px pentagonal head at top of ruler.
		// Drawn outside the strict [left, left+trackWidth] clip so t=0 shows the full symmetrical head.
		playPos, onTimeline := v.editorTimelinePosition()
		if onTimeline {
			px := float32(math.Round(float64(project(playPos))))
			if px >= left-1 && px <= left+trackWidth+1 {
				accentCol := themeU32(themeColAccent, 1)
				draw.AddLine(imgui.Vec2{X: px, Y: rulerTop}, imgui.Vec2{X: px, Y: origin.Y + surfaceH}, accentCol)
				hw := 6.5 * s
				rectH := 9 * s
				tipH := 14 * s
				draw.AddRectFilled(imgui.Vec2{X: px - hw, Y: rulerTop}, imgui.Vec2{X: px + hw, Y: rulerTop + rectH}, accentCol)
				draw.AddTriangleFilled(
					imgui.Vec2{X: px - hw, Y: rulerTop + rectH},
					imgui.Vec2{X: px + hw, Y: rulerTop + rectH},
					imgui.Vec2{X: px, Y: rulerTop + tipH},
					accentCol,
				)
			}
		}

		draw.PopClipRect() // full timeline surface

		// Contextual tooltips.
		if hovered {
			switch {
			case u.trimDrag.edge != selectionNone:
				imgui.SetTooltip("Source " + boundaryTimecode(u.trimDrag.target))
			case mouse.X >= left && mouse.Y >= rulerTop && mouse.Y < rulerBottom:
				imgui.SetTooltip("Drag ruler to seek. Shift+drag to mark range. Double-click to clear range.")
			case mouse.Y >= audioTop && mouse.Y < importedTop:
				row := audio.rowAt(mouse.Y)
				if row >= 0 && row < len(u.audioTracks) && imgui.BeginTooltip() {
					imgui.TextUnformatted(u.audioTracks[row].detail)
					if mouse.X < left {
						imgui.TextUnformatted("M: mute track · S: solo track · Right-click for gain/detach.")
					} else {
						imgui.TextUnformatted("Right-click to adjust clip gain, mute, or detach.")
					}
					imgui.EndTooltip()
				}
			case mouse.X >= left && mouse.Y >= videoTop && mouse.Y < videoBottom:
				imgui.SetTooltip("Click to select clip · Drag an edge to trim · S splits at playhead.")
			}
		}

		// Empty / error state overlays inside track lane if needed.
		if u.index.Err() != nil {
			imgui.SetCursorScreenPos(imgui.Vec2{X: left + 12*s, Y: videoTop + 20*s})
			imgui.TextColored(themeVec4(themeColWarn, 1), u.index.Err().Error())
		} else if v.segments.list.Empty() && duration == 0 {
			imgui.SetCursorScreenPos(imgui.Vec2{X: left + 12*s, Y: videoTop + 20*s})
			imgui.TextColored(themeVec4(themeColTextDim, 1), "Timeline is empty. Open a video or undo deletion.")
		}
	}
	imgui.EndChild()

	// 4. Slim custom horizontal pan bar (only visible when zoomed).
	if panBarH > 0 {
		v.drawTimelinePanBar(s, duration, span, panBarH)
	}
}

func (v *Preview) drawTimelineToolbar(s float32, duration, span time.Duration, available bool) time.Duration {
	u := &v.timeline
	barH := 32 * s
	minB, maxB := drawPanelHeaderBar(barH)
	dl := imgui.WindowDrawList()
	btnH := 24 * s
	btnY := minB.Y + (barH-btnH)*0.5
	x := minB.X + 8*s

	canEdit := available && !v.exportBusy()

	// Split button: [scissors] Split S
	imgui.BeginDisabledV(!canEdit)
	splitW := drawTimelineActionBtn(dl, "###timeline_split", iconScissors, "Split", "S", x, btnY, btnH, s, func() {
		v.splitTimelineAtPlayhead()
	})
	x += splitW + 4*s

	// Remove range button: [trash] Remove range Del
	removeW := drawTimelineActionBtn(dl, "###timeline_remove", iconTrash, "Remove range", "Del", x, btnY, btnH, s, func() {
		v.removeMarkedTimelineRange()
	})
	imgui.EndDisabled()
	x += removeW + 6*s

	// 1×16 #2E3130 vertical divider.
	dl.AddRectFilled(imgui.Vec2{X: x, Y: minB.Y + (barH-16*s)*0.5}, imgui.Vec2{X: x + 1, Y: minB.Y + (barH+16*s)*0.5}, themeU32(themeColOutline, 1))
	x += 1 + 8*s

	// Range label + mono value (double-click edits) + ▶ Play button.
	rngStart, rngEnd := time.Duration(0), duration
	if u.mark.active() {
		rngStart, rngEnd = u.mark.start, u.mark.end
	}
	if u.cachedRngText == "" || u.cachedRngAct != u.mark.active() || u.cachedRngStart != rngStart || u.cachedRngEnd != rngEnd {
		u.cachedRngAct, u.cachedRngStart, u.cachedRngEnd = u.mark.active(), rngStart, rngEnd
		u.cachedRngText = shortTimelineDuration(rngStart) + " – " + shortTimelineDuration(rngEnd)
	}

	// Compute right cluster width first so left range block never collides with zoom controls.
	pushThemeFont(themeFontSmall, 11)
	fitW := imgui.CalcTextSize("Fit to window").X + 16*s
	popThemeFont()
	sliderW := 110 * s
	rightClusterW := 18*s + 6*s + sliderW + 8*s + fitW + 8*s
	rightLimit := maxB.X - rightClusterW - 8*s

	if x+60*s < rightLimit {
		pushThemeFont(themeFontSmall, 11)
		lblSz := imgui.CalcTextSize("Range")
		dl.AddTextVec2(imgui.Vec2{X: x, Y: minB.Y + (barH-lblSz.Y)*0.5}, themeU32(themeColTextDim, 1), "Range")
		popThemeFont()
		x += lblSz.X + 6*s

		pushThemeFont(themeFontMono, 11)
		rngSz := imgui.CalcTextSize(u.cachedRngText)
		popThemeFont()
		if x+rngSz.X < rightLimit {
			imgui.SetCursorScreenPos(imgui.Vec2{X: x, Y: btnY})
			imgui.InvisibleButton("###timeline_range_btn", imgui.Vec2{X: rngSz.X + 6*s, Y: btnH})
			if imgui.IsItemHovered() {
				imgui.SetTooltip("Double-click to edit range In / Out")
				if available && imgui.IsMouseDoubleClicked(imgui.MouseButtonLeft) {
					u.rangeEditIn = boundaryTimecode(rngStart)
					u.rangeEditOut = boundaryTimecode(rngEnd)
					u.rangeEditErr = ""
					imgui.OpenPopupStr("##timeline_range_edit")
				}
			}
			rngCol := themeU32(themeColTextDim, 1)
			if u.mark.active() {
				rngCol = themeU32(themeColText, 1)
			}
			pushThemeFont(themeFontMono, 11)
			dl.AddTextVec2(imgui.Vec2{X: x + 3*s, Y: minB.Y + (barH-rngSz.Y)*0.5}, rngCol, u.cachedRngText)
			popThemeFont()
			x += rngSz.X + 10*s

			if imgui.BeginPopup("##timeline_range_edit") {
				imgui.TextUnformatted("Edit timeline range")
				imgui.SetNextItemWidth(140 * s)
				imgui.InputTextWithHint("In", "HH:MM:SS.mmm", &u.rangeEditIn, 0, nil)
				imgui.SetNextItemWidth(140 * s)
				imgui.InputTextWithHint("Out", "HH:MM:SS.mmm", &u.rangeEditOut, 0, nil)
				if u.rangeEditErr != "" {
					imgui.TextColored(themeVec4(themeColWarn, 1), u.rangeEditErr)
				}
				if imgui.Button("Apply") {
					inVal, err1 := parseTimecode(u.rangeEditIn)
					outVal, err2 := parseTimecode(u.rangeEditOut)
					switch {
					case err1 != nil:
						u.rangeEditErr = err1.Error()
					case err2 != nil:
						u.rangeEditErr = err2.Error()
					case outVal <= inVal || outVal > u.index.Duration():
						u.rangeEditErr = "Enter valid In < Out inside the timeline"
					default:
						u.mark = timelineMark{start: inVal, end: outVal}
						imgui.CloseCurrentPopup()
					}
				}
				imgui.SameLine()
				if imgui.Button("Clear") {
					u.mark = timelineMark{}
					imgui.CloseCurrentPopup()
				}
				imgui.EndPopup()
			}

			pushThemeFont(themeFontSmall, 11)
			playLbl := "Play"
			playTxtSz := imgui.CalcTextSize(playLbl)
			triW := 6 * s
			playW := 8*s + triW + 5*s + playTxtSz.X + 8*s
			if x+playW < rightLimit {
				imgui.BeginDisabledV(!available)
				imgui.SetCursorScreenPos(imgui.Vec2{X: x, Y: btnY})
				pressed := imgui.InvisibleButton("###timeline_play_range", imgui.Vec2{X: playW, Y: btnH})
				hov := imgui.IsItemHovered()
				held := imgui.IsItemActive()
				if held {
					dl.AddRectFilledV(imgui.Vec2{X: x, Y: btnY}, imgui.Vec2{X: x + playW, Y: btnY + btnH}, themeU32(themeColButtonActive, 1), 3*s, 0)
				} else if hov {
					dl.AddRectFilledV(imgui.Vec2{X: x, Y: btnY}, imgui.Vec2{X: x + playW, Y: btnY + btnH}, themeU32(themeColField, 1), 3*s, 0)
				}
				fg := themeU32(themeColTextMuted, 1)
				if hov {
					fg = themeU32(themeColText, 1)
				}
				cy := btnY + btnH*0.5
				dl.AddTriangleFilled(
					imgui.Vec2{X: x + 8*s, Y: cy - 3.5*s},
					imgui.Vec2{X: x + 8*s + triW, Y: cy},
					imgui.Vec2{X: x + 8*s, Y: cy + 3.5*s},
					fg,
				)
				dl.AddTextVec2(imgui.Vec2{X: x + 8*s + triW + 5*s, Y: btnY + (btnH-playTxtSz.Y)*0.5}, fg, playLbl)
				if pressed {
					v.playMarkedTimelineRange()
				}
				imgui.EndDisabled()
			}
			popThemeFont()
		}
	}

	// Right cluster: [Zoom icon] [110 px neutral slider] [Fit to window]
	rx := maxB.X - 8*s - fitW
	imgui.BeginDisabledV(duration <= 0)
	pushThemeFont(themeFontSmall, 11)
	imgui.SetCursorScreenPos(imgui.Vec2{X: rx, Y: btnY})
	if imgui.ButtonV("Fit to window###timeline_fit", imgui.Vec2{X: fitW, Y: btnH}) {
		u.viewport = timelineViewport{zoom: 1}
		span = u.viewport.span(duration)
	}
	popThemeFont()

	rx -= 8*s + sliderW
	maxZoom := max(1.0, float64(duration)/float64(time.Millisecond))
	zoomFrac := float32(0)
	if maxZoom > 1 && u.viewport.zoom > 1 {
		zoomFrac = float32(math.Log(u.viewport.zoom) / math.Log(maxZoom))
	}
	imgui.SetCursorScreenPos(imgui.Vec2{X: rx, Y: minB.Y + (barH-16*s)*0.5})
	if drawNeutralSlider("###timeline_zoom", &zoomFrac, 0, 1, sliderW, 10*s, 0) && maxZoom > 1 {
		nextZoom := math.Pow(maxZoom, float64(zoomFrac))
		u.viewport.setZoom(nextZoom, 0.5, duration)
		span = u.viewport.span(duration)
	}

	rx -= 6*s + 14*s
	iconSz := imgui.CalcTextSize(iconZoomIn)
	dl.AddTextVec2(imgui.Vec2{X: rx, Y: minB.Y + (barH-iconSz.Y)*0.5}, themeU32(themeColTextDim, 1), iconZoomIn)
	imgui.EndDisabled()

	imgui.SetCursorScreenPos(imgui.Vec2{X: minB.X, Y: maxB.Y})
	return span
}

func drawTimelineActionBtn(dl *imgui.DrawList, id, icon, label, keyHint string, x, y, h, s float32, onClick func()) float32 {
	iconSz := imgui.CalcTextSize(icon)
	pushThemeFont(themeFontUI, 12)
	lblSz := imgui.CalcTextSize(label)
	popThemeFont()
	pushThemeFont(themeFontMono, 10)
	keySz := imgui.CalcTextSize(keyHint)
	popThemeFont()

	padX := 8 * s
	w := padX + iconSz.X + 6*s + lblSz.X + 6*s + keySz.X + padX
	pos := imgui.Vec2{X: x, Y: y}
	pMax := imgui.Vec2{X: x + w, Y: y + h}
	imgui.SetCursorScreenPos(pos)
	if imgui.InvisibleButton(id, imgui.Vec2{X: w, Y: h}) {
		onClick()
	}
	hov := imgui.IsItemHovered()
	held := imgui.IsItemActive()
	if held {
		dl.AddRectFilledV(pos, pMax, themeU32(themeColButtonActive, 1), 3*s, 0)
	} else if hov {
		dl.AddRectFilledV(pos, pMax, themeU32(themeColField, 1), 3*s, 0)
	}
	cx := x + padX
	textCol := themeU32(themeColText, 1)
	dl.AddTextVec2(imgui.Vec2{X: cx, Y: y + (h-iconSz.Y)*0.5}, textCol, icon)
	cx += iconSz.X + 6*s
	pushThemeFont(themeFontUI, 12)
	dl.AddTextVec2(imgui.Vec2{X: cx, Y: y + (h-lblSz.Y)*0.5}, textCol, label)
	popThemeFont()
	cx += lblSz.X + 6*s
	pushThemeFont(themeFontMono, 10)
	dl.AddTextVec2(imgui.Vec2{X: cx, Y: y + (h-keySz.Y)*0.5}, themeU32(themeColTextFaint, 1), keyHint)
	popThemeFont()
	return w
}

func (v *Preview) drawTimelineNotices(s float32) {
	label, _, showProxy, _ := v.proxyHintLabels()
	hasErr := v.importedAudio.previewError != "" || v.importedAudio.errorText != "" || v.state.AudioError != ""
	if !showProxy && !hasErr {
		return
	}
	barH := 24 * s
	pos := imgui.CursorScreenPos()
	w := max(1, imgui.ContentRegionAvail().X)
	dl := imgui.WindowDrawList()
	dl.AddRectFilled(pos, imgui.Vec2{X: pos.X + w, Y: pos.Y + barH}, themeU32(0x181A19, 1))
	dl.AddLine(imgui.Vec2{X: pos.X, Y: pos.Y + barH - 1}, imgui.Vec2{X: pos.X + w, Y: pos.Y + barH - 1}, themeU32(themeColLine, 1))
	x := pos.X + 10*s
	pushThemeFont(themeFontSmall, 11)
	if showProxy {
		sz := imgui.CalcTextSize(label)
		dl.AddTextVec2(imgui.Vec2{X: x, Y: pos.Y + (barH-sz.Y)*0.5}, themeU32(themeColTextMuted, 1), label)
		x += sz.X + 10*s
		genW := imgui.CalcTextSize("Generate proxy…").X + 14*s
		imgui.SetCursorScreenPos(imgui.Vec2{X: x, Y: pos.Y + 2*s})
		if imgui.ButtonV("Generate proxy…###timeline_gen_proxy", imgui.Vec2{X: genW, Y: barH - 4*s}) {
			v.prepareProxy()
		}
		x += genW + 6*s
		disW := imgui.CalcTextSize("Dismiss").X + 12*s
		imgui.SetCursorScreenPos(imgui.Vec2{X: x, Y: pos.Y + 2*s})
		if drawTransparentButton("###timeline_dismiss_proxy", "Dismiss", imgui.Vec2{X: disW, Y: barH - 4*s}, themeU32(themeColTextDim, 1), false) {
			v.proxy.hintDismissed = true
		}
	} else {
		msg := v.importedAudio.previewError
		if msg == "" {
			msg = v.importedAudio.errorText
		}
		if msg == "" {
			msg = v.state.AudioError
		}
		sz := imgui.CalcTextSize(msg)
		dl.AddTextVec2(imgui.Vec2{X: x, Y: pos.Y + (barH-sz.Y)*0.5}, themeU32(themeColWarn, 1), msg)
	}
	popThemeFont()
	imgui.SetCursorScreenPos(imgui.Vec2{X: pos.X, Y: pos.Y + barH})
}

func (v *Preview) drawTimelineRuler(draw *imgui.DrawList, left, trackWidth, top, bottom, s float32, span time.Duration, project func(time.Duration) float32) {
	u := &v.timeline
	draw.AddLine(imgui.Vec2{X: left, Y: bottom - 1}, imgui.Vec2{X: left + trackWidth, Y: bottom - 1}, themeU32(themeColLineSoft, 1))
	if span <= 0 {
		return
	}
	minSpacingPx := 84 * s
	minMajor := max(time.Duration(1), time.Duration(float64(span)*float64(minSpacingPx/max(1, trackWidth))))
	majorStep := timelineRulerStep(minMajor)
	end := u.viewport.start + span
	firstMajor := u.viewport.start / majorStep * majorStep
	tickCol := themeU32(themeColTick, 1)
	labelCol := themeU32(themeColTextDim, 1)

	pushThemeFont(themeFontMono, 10)
	for major := firstMajor; major <= end; {
		for sub := range 6 {
			tick := major + time.Duration(sub)*majorStep/6
			if tick > end {
				break
			}
			x := float32(math.Round(float64(project(tick))))
			var h float32
			switch {
			case sub == 0:
				h = 9 * s
				label := shortRulerClock(tick)
				if majorStep < time.Second {
					label = shortTimelineDuration(tick)
				}
				lw := imgui.CalcTextSize(label).X
				if x >= left-1 && x+3*s+lw <= left+trackWidth {
					draw.AddTextVec2(imgui.Vec2{X: x + 3*s, Y: top + 3*s}, labelCol, label)
				}
			case sub%2 == 0:
				h = 6 * s
			default:
				h = 3 * s
			}
			if x >= left && x <= left+trackWidth {
				draw.AddLine(imgui.Vec2{X: x, Y: bottom - h}, imgui.Vec2{X: x, Y: bottom}, tickCol)
			}
		}
		if majorStep > end-major {
			break
		}
		major += majorStep
	}
	popThemeFont()

	// 4 px #9FA5A2 marked range bar at the bottom of the 24 px ruler.
	if u.mark.active() {
		inX := max(left, project(u.mark.start))
		outX := min(left+trackWidth, project(u.mark.end))
		if outX > inX {
			draw.AddRectFilled(imgui.Vec2{X: inX, Y: bottom - 4*s}, imgui.Vec2{X: outX, Y: bottom}, themeU32(themeColTextMuted, 1))
		}
	}
}

func (v *Preview) drawTimelinePanBar(s float32, duration, span time.Duration, h float32) {
	u := &v.timeline
	pos := imgui.CursorScreenPos()
	w := max(1, imgui.ContentRegionAvail().X)
	headerW := min(w*0.35, 160*s)
	barX := pos.X + headerW
	barW := max(1, w-headerW)
	dl := imgui.WindowDrawList()
	dl.AddRectFilled(pos, imgui.Vec2{X: pos.X + w, Y: pos.Y + h}, themeU32(themeColBg, 1))
	dl.AddLine(imgui.Vec2{X: pos.X, Y: pos.Y}, imgui.Vec2{X: pos.X + w, Y: pos.Y}, themeU32(themeColLine, 1))

	thumbW := max(24*s, barW*float32(float64(span)/float64(duration)))
	maxStart := duration - span
	frac := float32(0)
	if maxStart > 0 {
		frac = float32(float64(u.viewport.start) / float64(maxStart))
	}
	thumbX := barX + (barW-thumbW)*frac
	imgui.SetCursorScreenPos(imgui.Vec2{X: barX, Y: pos.Y})
	imgui.InvisibleButton("###timeline_pan_bar", imgui.Vec2{X: barW, Y: h})
	if imgui.IsItemActive() && barW > thumbW && maxStart > 0 {
		t := (imgui.MousePos().X - barX - thumbW*0.5) / (barW - thumbW)
		t = max(0, min(1, t))
		u.viewport.start = time.Duration(float64(maxStart) * float64(t))
	}
	thumbCol := themeU32(themeColOutline, 1)
	if imgui.IsItemHovered() || imgui.IsItemActive() {
		thumbCol = themeU32(themeColTextFaint, 1)
	}
	dl.AddRectFilledV(imgui.Vec2{X: thumbX, Y: pos.Y + 2*s}, imgui.Vec2{X: thumbX + thumbW, Y: pos.Y + h - 2*s}, thumbCol, 3*s, 0)
}

func (v *Preview) cachedSourceBaseName() string {
	u := &v.timeline
	srcPath := v.Source().Path
	if srcPath == "" {
		return "Clip"
	}
	if u.cachedSrcPath != srcPath {
		u.cachedSrcPath = srcPath
		base := filepath.Base(srcPath)
		u.cachedSrcBase = strings.TrimSuffix(base, filepath.Ext(base))
		if u.cachedSrcBase == "" {
			u.cachedSrcBase = base
		}
	}
	return u.cachedSrcBase
}

var niceRulerSteps = [...]time.Duration{
	100 * time.Millisecond,
	200 * time.Millisecond,
	500 * time.Millisecond,
	1 * time.Second,
	2 * time.Second,
	5 * time.Second,
	10 * time.Second,
	15 * time.Second,
	30 * time.Second,
	1 * time.Minute,
	2 * time.Minute,
	5 * time.Minute,
	10 * time.Minute,
	15 * time.Minute,
	30 * time.Minute,
	1 * time.Hour,
}

func timelineRulerStep(minimum time.Duration) time.Duration {
	for _, step := range niceRulerSteps {
		if step >= minimum {
			return step
		}
	}
	return timelineTickStep(minimum)
}

func shortRulerClock(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	totalSec := int(d / time.Second)
	h := totalSec / 3600
	m := (totalSec % 3600) / 60
	sec := totalSec % 60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, sec)
	}
	return fmt.Sprintf("%d:%02d", m, sec)
}
