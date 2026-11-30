package desktop

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/domain"
	"video-editor/internal/playback"
	"video-editor/internal/source"
)

type timelineAudioTrack struct {
	stream         int
	rate, channels int
	shortName      string
	label, detail  string
}

const monitorAllAudio = -1

type previewAudioRevision struct {
	clips, audio uint64
	monitor      int
}

type audioClipMenu struct {
	source, revision uint64
	clip, stream     int
	gain             int32
}

var cachedGainBadges = func() [25]string {
	var out [25]string
	for i := 1; i < len(out); i++ {
		out[i] = fmt.Sprintf("+%d dB", i)
	}
	return out
}()

func audioGainBadgeText(gainDB int) string {
	if gainDB > 0 && gainDB < len(cachedGainBadges) {
		return cachedGainBadges[gainDB]
	}
	return audioGainLabel(gainDB)
}

func (u *timelineControls) syncAudioTracks(state source.State) {
	if state.Loading || u.audioGeneration == state.Generation {
		return
	}
	u.audioGeneration = state.Generation
	u.cacheSource = inspectTimelineCacheSource(state)
	u.audioPath = state.Path
	u.audioTracks = u.audioTracks[:0]
	u.audioAligned = true
	u.soloActive = false
	var firstStart *time.Duration
	for _, stream := range state.Metadata.Streams {
		if stream.Audio == nil {
			continue
		}
		if len(u.audioTracks) == 0 {
			firstStart = stream.StartTime
		}
		u.audioAligned = u.audioAligned && firstStart != nil && stream.StartTime != nil && *stream.StartTime == *firstStart
		name := strings.Join(strings.Fields(stream.Title), " ")
		if name == "" {
			name = fmt.Sprintf("Audio #%d", stream.Index)
		}
		track := timelineAudioTrack{
			stream:    stream.Index,
			channels:  stream.Audio.Channels,
			shortName: name,
			label:     fmt.Sprintf("A%d  %s", len(u.audioTracks)+1, name),
			detail:    name + "\n" + streamDescription(stream),
		}
		if stream.Audio.SampleRate != nil {
			track.rate = int(*stream.Audio.SampleRate)
		}
		u.audioTracks = append(u.audioTracks, track)
	}
}

func (v *Preview) syncPreviewAudio() {
	u, segments := &v.timeline, &v.segments.list
	if u.soloActive && u.audioMonitor != u.soloStream+1 {
		u.soloActive = false
	}
	if len(u.audioTracks) == 0 || !v.state.Loaded || v.closing || v.retiring || v.failure != nil {
		return
	}
	revision := previewAudioRevision{clips: segments.Revision(), audio: segments.AudioRevision(), monitor: u.audioMonitor}
	if revision == u.previewAudio {
		return
	}
	if revision.monitor == 0 && u.audioRequest == 0 && !segments.HasAudioEdits() {
		u.previewAudio = revision
		return
	}
	u.previewAudio = revision
	edit := playback.AudioEdit{MonitorAll: u.audioMonitor == monitorAllAudio, Monitor: u.audioMonitor - 1}
	hasClipEdits := segments.HasClipAudioEdits()
	for _, audio := range u.audioTracks {
		track := playback.AudioTrackEdit{
			Stream: audio.stream, Rate: audio.rate,
			Muted: segments.TrackMuted(audio.stream) || segments.AudioDetached(-1, audio.stream), GainDB: segments.AudioGainDB(-1, audio.stream),
		}
		if hasClipEdits && (!edit.MonitorAll || !track.Muted) {
			for index := range segments.Len() {
				muted, gain := segments.ClipMuted(index, audio.stream) || segments.AudioDetached(index, audio.stream), segments.AudioGainDB(index, audio.stream)
				if muted || gain != 0 {
					start, end := segments.At(index)
					if muted {
						gain = 0
					}
					track.Ranges = append(track.Ranges, playback.AudioInterval{Start: start, End: end, Muted: muted, GainDB: gain})
				}
			}
			slices.SortFunc(track.Ranges, func(a, b playback.AudioInterval) int { return cmp.Compare(a.Start, b.Start) })
			merged := track.Ranges[:0]
			for _, span := range track.Ranges {
				if len(merged) > 0 {
					last := &merged[len(merged)-1]
					if last.End == span.Start && last.Muted == span.Muted && last.GainDB == span.GainDB {
						last.End = span.End
						continue
					}
				}
				merged = append(merged, span)
			}
			track.Ranges = merged
		}
		edit.Tracks = append(edit.Tracks, track)
	}
	u.audioRequest = v.player.SetAudioEdit(edit)
}

func (v *Preview) toggleTimelineAudioMute(clip, stream int) {
	if v.exportBusy() || !v.segments.list.ToggleAudioMute(clip, stream) {
		return
	}
	v.audioEditChanged()
}

func (v *Preview) toggleTimelineAudioSolo(stream int) {
	u := &v.timeline
	if u.soloActive && u.soloStream == stream {
		u.soloActive = false
		u.audioMonitor = u.monitorBeforeSolo
	} else {
		if !u.soloActive {
			u.monitorBeforeSolo = u.audioMonitor
		}
		u.soloActive = true
		u.soloStream = stream
		u.audioMonitor = stream + 1
	}
	v.syncPreviewAudio()
}

func (v *Preview) setTimelineAudioGain(clip, stream, gain int) bool {
	if v.exportBusy() || !v.segments.list.SetAudioGainDB(clip, stream, gain) {
		return false
	}
	v.audioEditChanged()
	return true
}

func (v *Preview) audioEditChanged() {
	v.resetCutAnalysis()
	v.resetTrim()
	v.encodeSettingsChanged()
	v.syncPreviewAudio()
}

func (v *Preview) openAudioClipMenu(clip, stream int) {
	u := &v.timeline
	u.audioMenu = audioClipMenu{
		source: u.audioGeneration, revision: u.revision, clip: clip, stream: stream,
		gain: int32(v.segments.list.AudioGainDB(clip, stream)),
	}
	imgui.OpenPopupStr("##audio clip settings")
}

func (v *Preview) handleTimelineAudio(rows timelineAudioRows, mouse imgui.Vec2, left, scale float32, position time.Duration, hovered, activated bool) {
	u := &v.timeline
	if hovered && mouse.Y >= rows.top {
		row := rows.rowAt(mouse.Y)
		if row >= 0 && row < len(u.audioTracks) {
			stream := u.audioTracks[row].stream
			rowY := rows.y(row)
			btnW, btnH := 14*scale, 18*scale
			btnY := rowY + (rows.height-btnH)*0.5
			soloX := left - 8*scale - btnW
			muteX := soloX - 2*scale - btnW
			if mouse.X < left {
				if activated && mouse.Y >= btnY && mouse.Y <= btnY+btnH {
					if mouse.X >= muteX && mouse.X <= muteX+btnW && v.sourceAudioLinked(-1, stream) {
						v.toggleTimelineAudioMute(-1, stream)
					} else if mouse.X >= soloX && mouse.X <= soloX+btnW {
						v.toggleTimelineAudioSolo(stream)
					}
				} else if imgui.IsMouseClickedBoolV(imgui.MouseButtonRight, false) {
					v.openAudioClipMenu(-1, stream)
				}
			} else if imgui.IsMouseClickedBoolV(imgui.MouseButtonRight, false) {
				if _, clip, ok := u.index.SourceTime(position); ok {
					if v.segments.list.WholeSource() {
						clip = -1
					}
					v.openAudioClipMenu(clip, stream)
				}
			}
		}
	}
	if imgui.BeginPopup("##audio clip settings") {
		menu, segments := &u.audioMenu, &v.segments.list
		if len(u.audioTracks) == 0 || menu.source != u.audioGeneration || menu.revision != u.revision {
			imgui.CloseCurrentPopup()
		} else {
			label := "Mute this audio clip"
			if menu.clip == -1 {
				label = "Mute track"
				if segments.TrackMuted(menu.stream) {
					label = "Unmute track"
				}
			} else if segments.ClipMuted(menu.clip, menu.stream) {
				label = "Unmute this audio clip"
			}
			imgui.BeginDisabledV(v.exportBusy())
			linked := v.sourceAudioLinked(menu.clip, menu.stream)
			if linked {
				if imgui.MenuItemBool("Detach audio") {
					v.detachSourceAudio(menu.clip, menu.stream)
					imgui.CloseCurrentPopup()
				}
			} else {
				imgui.TextDisabled("Audio detached")
			}
			imgui.BeginDisabledV(!linked)
			if imgui.MenuItemBool(label) {
				v.toggleTimelineAudioMute(menu.clip, menu.stream)
			}
			imgui.Separator()
			title := "Track gain"
			if menu.clip >= 0 {
				title = "Clip gain"
			}
			imgui.TextUnformatted(title)
			imgui.SetNextItemWidth(imgui.FrameHeight() * 10)
			imgui.SliderIntV("##gain", &menu.gain, domain.MinAudioGainDB, domain.MaxAudioGainDB, "%d dB", imgui.SliderFlagsAlwaysClamp)
			if menu.clip >= 0 {
				total := segments.AudioGainDB(-1, menu.stream) + int(menu.gain)
				imgui.TextUnformatted("With track gain: " + audioGainLabel(total))
			}
			imgui.TextDisabled("Boosts above 0 dB can clip.")
			if imgui.Button("Apply gain") && v.setTimelineAudioGain(menu.clip, menu.stream, int(menu.gain)) {
				imgui.CloseCurrentPopup()
			}
			imgui.SameLine()
			if imgui.Button("Reset to 0 dB") {
				menu.gain = 0
			}
			imgui.EndDisabled()
			imgui.EndDisabled()
		}
		imgui.EndPopup()
	}
}

func audioGainLabel(gain int) string {
	if gain == 0 {
		return "0 dB"
	}
	return fmt.Sprintf("%+d dB", gain)
}

type timelineAudioRows struct {
	top, height, gap float32
	first, last      int
}

func (rows timelineAudioRows) stride() float32 {
	return rows.height + rows.gap
}

func (rows timelineAudioRows) y(index int) float32 {
	return rows.top + float32(index)*rows.stride()
}

func (rows timelineAudioRows) rowAt(y float32) int {
	if y < rows.top {
		return -1
	}
	return int((y - rows.top) / max(1, rows.stride()))
}

func (rows *timelineAudioRows) clip(minY, maxY float32, count int) {
	stride := max(1, rows.stride())
	rows.first = min(count, max(0, int(math.Floor(float64((minY-rows.top)/stride)))))
	rows.last = min(count, max(rows.first, int(math.Ceil(float64((maxY-rows.top)/stride)))))
}

func (v *Preview) drawTimelineAudioHeaders(draw *imgui.DrawList, rows timelineAudioRows, x, left, scale float32, mouse imgui.Vec2, hovered bool) {
	u := &v.timeline
	btnW, btnH := 14*scale, 18*scale
	soloX := left - 8*scale - btnW
	muteX := soloX - 2*scale - btnW
	for index := rows.first; index < rows.last; index++ {
		track := u.audioTracks[index]
		y := rows.y(index)
		waveRGB, _ := trackWaveAndBody(index, false)
		chipH := rows.height * 0.55
		chipY := y + (rows.height-chipH)*0.5
		draw.AddRectFilledV(imgui.Vec2{X: x + 10*scale, Y: chipY}, imgui.Vec2{X: x + 13*scale, Y: chipY + chipH}, themeU32(waveRGB, 1), 1.5*scale, 0)

		pushThemeFont(themeFontMono, 10)
		idText := fmt.Sprintf("A%d", index+1)
		idSz := imgui.CalcTextSize(idText)
		draw.AddTextVec2(imgui.Vec2{X: x + 21*scale, Y: y + (rows.height-idSz.Y)*0.5}, themeU32(themeColTextFaint, 1), idText)
		popThemeFont()

		nameLeft := x + 21*scale + idSz.X + 6*scale
		nameRight := muteX - 4*scale
		pushThemeFont(themeFontUI, 12)
		if nameRight > nameLeft+4 {
			draw.PushClipRectV(imgui.Vec2{X: nameLeft, Y: y}, imgui.Vec2{X: nameRight, Y: y + rows.height}, true)
			nameCol := themeU32(themeColText, 1)
			if !v.sourceAudioLinked(-1, track.stream) {
				nameCol = themeU32(themeColTextDim, 1)
			}
			draw.AddTextVec2(imgui.Vec2{X: nameLeft, Y: y + (rows.height-imgui.TextLineHeight())*0.5}, nameCol, track.shortName)
			draw.PopClipRect()
		}
		popThemeFont()

		btnY := y + (rows.height-btnH)*0.5
		muted := v.segments.list.TrackMuted(track.stream)
		solo := u.soloActive && u.soloStream == track.stream
		mHov := hovered && mouse.X >= muteX && mouse.X <= muteX+btnW && mouse.Y >= btnY && mouse.Y <= btnY+btnH
		sHov := hovered && mouse.X >= soloX && mouse.X <= soloX+btnW && mouse.Y >= btnY && mouse.Y <= btnY+btnH

		drawTrackHeaderToggle(draw, muteX, btnY, btnW, btnH, scale, "M", muted, mHov, false)
		drawTrackHeaderToggle(draw, soloX, btnY, btnW, btnH, scale, "S", solo, sHov, true)
	}
}

func drawTrackHeaderToggle(draw *imgui.DrawList, x, y, w, h, scale float32, label string, active, hovered, accent bool) {
	pMin := imgui.Vec2{X: x, Y: y}
	pMax := imgui.Vec2{X: x + w, Y: y + h}
	col := themeU32(themeColTextFaint, 1)
	if active {
		if accent {
			draw.AddRectFilledV(pMin, pMax, themeU32(themeColAccent, 1), 2*scale, 0)
			col = themeU32(themeColAccentText, 1)
		} else {
			draw.AddRectFilledV(pMin, pMax, themeU32(themeColButtonActive, 1), 2*scale, 0)
			col = themeU32(themeColText, 1)
		}
	} else if hovered {
		draw.AddRectFilledV(pMin, pMax, themeU32(themeColField, 1), 2*scale, 0)
		col = themeU32(themeColText, 1)
	}
	pushThemeFont(themeFontMono, 10)
	sz := imgui.CalcTextSize(label)
	draw.AddTextVec2(imgui.Vec2{X: x + (w-sz.X)*0.5, Y: y + (h-sz.Y)*0.5}, col, label)
	popThemeFont()
}

func drawAudioMuteHatch(draw *imgui.DrawList, minP, maxP imgui.Vec2, scale float32) {
	if maxP.X <= minP.X || maxP.Y <= minP.Y {
		return
	}
	draw.PushClipRectV(minP, maxP, true)
	draw.AddRectFilled(minP, maxP, themeU32(0x000000, 0.42))
	h := maxP.Y - minP.Y
	step := max(4, 8*scale)
	stripeW := max(2, 4*scale)
	stripeCol := themeU32(0x000000, 0.28)
	for x := minP.X; x < maxP.X+h; x += step {
		draw.AddLineArgs(imgui.Vec2{X: x, Y: minP.Y}, imgui.Vec2{X: x - h, Y: maxP.Y}, stripeCol, stripeW)
	}
	if maxP.X-minP.X >= 36*scale {
		pushThemeFont(themeFontSmall, 10)
		sz := imgui.CalcTextSize("muted")
		draw.AddTextVec2(imgui.Vec2{X: minP.X + (maxP.X-minP.X-sz.X)*0.5, Y: minP.Y + (h-sz.Y)*0.5}, themeU32(themeColTextMuted, 1), "muted")
		popThemeFont()
	}
	draw.PopClipRect()
}

func drawAudioGainLine(draw *imgui.DrawList, x1, x2, waveTop, waveBot float32, gainDB int) {
	if x2 <= x1 || waveBot <= waveTop {
		return
	}
	var frac float32
	if gainDB >= 0 {
		frac = 0.32 - (float32(gainDB)/12.0)*0.24
	} else {
		frac = 0.32 + (float32(-gainDB)/60.0)*0.64
	}
	frac = max(0.06, min(0.96, frac))
	y := float32(math.Round(float64(waveTop + (waveBot-waveTop)*frac)))
	draw.AddLine(imgui.Vec2{X: x1, Y: y}, imgui.Vec2{X: x2, Y: y}, themeU32(0xFFFFFF, 0.55))
}

func drawAudioGainBadge(draw *imgui.DrawList, clipX1, clipX2, yTop, scale float32, gainDB int) {
	if gainDB <= 0 || clipX2-clipX1 < 28*scale {
		return
	}
	text := audioGainBadgeText(gainDB)
	pushThemeFont(themeFontMono, 10)
	sz := imgui.CalcTextSize(text)
	padX := 4 * scale
	bw := sz.X + padX*2
	bh := sz.Y + 2*scale
	bx := max(clipX1+4*scale, clipX2-bw-4*scale)
	if bx+bw <= clipX2 {
		draw.AddRectFilledV(imgui.Vec2{X: bx, Y: yTop + 1*scale}, imgui.Vec2{X: bx + bw, Y: yTop + 1*scale + bh}, themeU32(themeColWarn, 1), 2*scale, 0)
		draw.AddTextVec2(imgui.Vec2{X: bx + padX, Y: yTop + 2*scale}, themeU32(themeColWarnFg, 1), text)
	}
	popThemeFont()
}

func (v *Preview) drawTimelineAudioClipBodies(draw *imgui.DrawList, rows timelineAudioRows, left, right, scale float32, project func(time.Duration) float32) {
	u, segments := &v.timeline, &v.segments.list
	if rows.first >= rows.last {
		return
	}
	clipGap := 2 * scale
	for index := u.first; index < u.last; index++ {
		clip := u.index.At(index)
		x1 := max(left, project(clip.Start))
		x2 := min(right, project(clip.End)-clipGap)
		if x2 <= x1 {
			x2 = min(right, x1+2)
		}
		if x2 <= x1 {
			continue
		}
		for row := rows.first; row < rows.last; row++ {
			stream := u.audioTracks[row].stream
			y := rows.y(row)
			pMin := imgui.Vec2{X: x1, Y: y}
			pMax := imgui.Vec2{X: x2, Y: y + rows.height}
			if segments.AudioDetached(index, stream) {
				draw.AddRectFilledV(pMin, pMax, themeU32(0x181A19, 1), 1*scale, 0)
				continue
			}
			_, bodyRGB := trackWaveAndBody(row, false)
			draw.AddRectFilledV(pMin, pMax, themeU32(bodyRGB, 1), 1*scale, 0)
		}
	}
}

func (v *Preview) drawTimelineAudioClipOverlays(draw *imgui.DrawList, rows timelineAudioRows, left, right, scale float32, project func(time.Duration) float32) {
	u, segments := &v.timeline, &v.segments.list
	if rows.first >= rows.last {
		return
	}
	clipGap := 2 * scale
	topPad := min(14*scale, rows.height*0.25)
	botPad := min(2*scale, rows.height*0.08)
	for index := u.first; index < u.last; index++ {
		clip := u.index.At(index)
		x1 := max(left, project(clip.Start))
		x2 := min(right, project(clip.End)-clipGap)
		if x2 <= x1 {
			continue
		}
		for row := rows.first; row < rows.last; row++ {
			track := u.audioTracks[row]
			y := rows.y(row)
			pMin := imgui.Vec2{X: x1, Y: y}
			pMax := imgui.Vec2{X: x2, Y: y + rows.height}
			if segments.AudioDetached(index, track.stream) {
				draw.PushClipRectV(pMin, pMax, true)
				pushThemeFont(themeFontSmall, 10)
				sz := imgui.CalcTextSize("Detached")
				draw.AddTextVec2(imgui.Vec2{X: x1 + 6*scale, Y: y + (rows.height-sz.Y)*0.5}, themeU32(themeColTextDim, 1), "Detached")
				popThemeFont()
				draw.PopClipRect()
				continue
			}
			muted := segments.TrackMuted(track.stream) || segments.ClipMuted(index, track.stream)
			totalGain := segments.AudioGainDB(-1, track.stream) + segments.AudioGainDB(index, track.stream)
			if !muted {
				drawAudioGainLine(draw, x1, x2, y+topPad, y+rows.height-botPad, totalGain)
			}
			draw.PushClipRectV(pMin, pMax, true)
			pushThemeFont(themeFontSmall, 10)
			draw.AddTextVec2(imgui.Vec2{X: x1 + 6*scale, Y: y + 1*scale}, themeU32(0xFFFFFF, 0.85), track.shortName)
			popThemeFont()
			if muted {
				drawAudioMuteHatch(draw, pMin, pMax, scale)
			} else if totalGain > 0 {
				drawAudioGainBadge(draw, x1, x2, y, scale, totalGain)
			}
			draw.PopClipRect()
		}
	}
}
