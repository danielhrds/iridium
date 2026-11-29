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

func (u *timelineControls) syncAudioTracks(state source.State) {
	if state.Loading || u.audioGeneration == state.Generation {
		return
	}
	u.audioGeneration = state.Generation
	u.cacheSource = inspectTimelineCacheSource(state)
	u.audioPath = state.Path
	u.audioTracks = u.audioTracks[:0]
	u.audioAligned = true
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
			stream:   stream.Index,
			channels: stream.Audio.Channels,
			label:    fmt.Sprintf("A%d  %s", len(u.audioTracks)+1, name),
			detail:   name + "\n" + streamDescription(stream),
		}
		if stream.Audio.SampleRate != nil {
			track.rate = int(*stream.Audio.SampleRate)
		}
		u.audioTracks = append(u.audioTracks, track)
	}
}

func (v *Preview) syncPreviewAudio() {
	u, segments := &v.timeline, &v.segments.list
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

func (v *Preview) drawAudioMonitor() {
	u := &v.timeline
	if len(u.audioTracks) < 2 {
		return
	}
	label := "Default track"
	if u.audioMonitor == monitorAllAudio {
		label = "Mix all tracks"
	} else {
		for _, track := range u.audioTracks {
			if track.stream+1 == u.audioMonitor {
				label = track.label
				break
			}
		}
	}
	imgui.AlignTextToFramePadding()
	imgui.TextUnformatted("Audio preview")
	imgui.SameLine()
	imgui.SetNextItemWidth(max(1, min(imgui.ContentRegionAvail().X, imgui.FrameHeight()*12)))
	if imgui.BeginCombo("##audio monitor", label) {
		if imgui.SelectableBoolV("Default track", u.audioMonitor == 0, 0, imgui.Vec2{}) {
			u.audioMonitor = 0
		}
		imgui.BeginDisabledV(!u.audioAligned)
		if imgui.SelectableBoolV("Mix all tracks", u.audioMonitor == monitorAllAudio, 0, imgui.Vec2{}) {
			u.audioMonitor = monitorAllAudio
		}
		if !u.audioAligned && imgui.IsItemHoveredV(imgui.HoveredFlagsAllowWhenDisabled) {
			imgui.SetTooltip("Mix preview requires tracks with matching known start times. You can monitor each track separately.")
		}
		imgui.EndDisabled()
		for _, track := range u.audioTracks {
			if imgui.SelectableBoolV(track.label, u.audioMonitor == track.stream+1, 0, imgui.Vec2{}) {
				u.audioMonitor = track.stream + 1
			}
		}
		imgui.EndCombo()
	}
}

func (v *Preview) openAudioClipMenu(clip, stream int) {
	u := &v.timeline
	u.audioMenu = audioClipMenu{
		source: u.audioGeneration, revision: u.revision, clip: clip, stream: stream,
		gain: int32(v.segments.list.AudioGainDB(clip, stream)),
	}
	imgui.OpenPopupStr("##audio clip settings")
}

func (v *Preview) handleTimelineAudio(rows timelineAudioRows, mouse imgui.Vec2, gainLeft, muteLeft, left float32, position time.Duration, hovered, activated bool) {
	u := &v.timeline
	if hovered && mouse.Y >= rows.top {
		row := int((mouse.Y - rows.top) / rows.height)
		if row < len(u.audioTracks) {
			stream := u.audioTracks[row].stream
			if activated && mouse.X >= muteLeft && mouse.X < left && v.sourceAudioLinked(-1, stream) {
				v.toggleTimelineAudioMute(-1, stream)
			} else if activated && mouse.X >= gainLeft && mouse.X < muteLeft {
				v.openAudioClipMenu(-1, stream)
			}
			if mouse.X >= left && imgui.IsMouseClickedBoolV(imgui.MouseButtonRight, false) {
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
	top, height float32
	first, last int
}

func (rows timelineAudioRows) y(index int) float32 {
	return rows.top + float32(index)*rows.height
}

func (rows *timelineAudioRows) clip(minY, maxY float32, count int) {
	rows.first = min(count, max(0, int(math.Floor(float64((minY-rows.top)/rows.height)))))
	rows.last = min(count, max(rows.first, int(math.Ceil(float64((maxY-rows.top)/rows.height)))))
}

func (v *Preview) drawTimelineAudioLabels(draw *imgui.DrawList, rows timelineAudioRows, x, gainLeft, muteLeft, left, right float32) {
	border := imgui.ColorU32Col(imgui.ColBorder)
	text := imgui.ColorU32Col(imgui.ColText)
	baseline := (rows.height - imgui.TextLineHeight()) / 2
	draw.PushClipRectV(imgui.Vec2{X: x, Y: rows.y(rows.first)}, imgui.Vec2{X: gainLeft - 3, Y: rows.y(rows.last)}, true)
	for index := rows.first; index < rows.last; index++ {
		y := rows.y(index) + baseline
		draw.AddTextVec2(imgui.Vec2{X: x + 3, Y: y}, text, v.timeline.audioTracks[index].label)
	}
	draw.PopClipRect()
	for index := rows.first; index < rows.last; index++ {
		y := rows.y(index)
		draw.AddLine(imgui.Vec2{X: x, Y: y}, imgui.Vec2{X: right, Y: y}, border)
		stream := v.timeline.audioTracks[index].stream
		if !v.sourceAudioLinked(-1, stream) {
			draw.AddTextVec2(imgui.Vec2{X: gainLeft + 3, Y: y + baseline}, imgui.ColorU32Col(imgui.ColTextDisabled), "Detached")
			continue
		}
		gain := v.segments.list.AudioGainDB(-1, stream)
		gainColor := imgui.ColButton
		if gain != 0 {
			gainColor = imgui.ColButtonActive
		}
		draw.AddRectFilled(imgui.Vec2{X: gainLeft, Y: y + 3}, imgui.Vec2{X: muteLeft - 3, Y: y + rows.height - 3}, imgui.ColorU32Col(gainColor))
		draw.AddTextVec2(imgui.Vec2{X: gainLeft + 3, Y: y + baseline}, text, audioGainLabel(gain))
		label, color := "Mute", imgui.ColButton
		if v.segments.list.TrackMuted(stream) {
			label, color = "Muted", imgui.ColButtonActive
		}
		draw.AddRectFilled(imgui.Vec2{X: muteLeft, Y: y + 3}, imgui.Vec2{X: left - 3, Y: y + rows.height - 3}, imgui.ColorU32Col(color))
		draw.AddTextVec2(imgui.Vec2{X: muteLeft + 3, Y: y + baseline}, text, label)
	}
}

func (v *Preview) drawMutedAudio(draw *imgui.DrawList, rows timelineAudioRows, left, right float32, project func(time.Duration) float32) {
	u, segments := &v.timeline, &v.segments.list
	if rows.first >= rows.last || !segments.HasAudioMutes() {
		return
	}
	color := imgui.ColorU32ColV(imgui.ColWindowBg, .65)
	for index := u.first; index < u.last; index++ {
		clip := u.index.At(index)
		x1, x2 := max(left, project(clip.Start))+1, min(right, project(clip.End))-1
		for row := rows.first; row < rows.last; row++ {
			stream := u.audioTracks[row].stream
			if segments.TrackMuted(stream) || segments.ClipMuted(index, stream) {
				y := rows.y(row)
				draw.AddRectFilled(imgui.Vec2{X: x1, Y: y + 3}, imgui.Vec2{X: max(x1, x2), Y: y + rows.height - 3}, color)
			}
		}
	}
}

func (rows timelineAudioRows) drawClip(draw *imgui.DrawList, x1, x2 float32, color uint32) {
	for index := rows.first; index < rows.last; index++ {
		y := rows.y(index)
		draw.AddRectFilled(imgui.Vec2{X: x1, Y: y + 3}, imgui.Vec2{X: x2, Y: y + rows.height - 3}, color)
	}
}
