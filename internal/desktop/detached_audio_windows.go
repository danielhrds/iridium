package desktop

import (
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/domain"
)

type detachAudioMenu struct {
	source, revision uint64
	clip             int
}

func (v *Preview) detachSourceAudio(clip, stream int) {
	if !v.controlsAvailable() || v.exportBusy() {
		return
	}
	source := v.Source()
	if source.Loading || source.Error != "" || source.Metadata.Duration == nil {
		return
	}
	var audio []domain.ImportedAudio
	for _, candidate := range source.Metadata.Streams {
		if candidate.Audio != nil && (stream < 0 || candidate.Index == stream) {
			audio = append(audio, domain.ImportedAudio{AudioReference: domain.AudioReference{Path: source.Path, SourceStream: candidate.Index}, Stream: candidate.Index, Duration: *source.Metadata.Duration})
		}
	}
	added, err := v.segments.list.DetachAudio(clip, audio, *source.Metadata.Duration)
	v.importedAudio.errorText = ""
	if err != nil {
		v.importedAudio.errorText = err.Error()
		return
	}
	for _, id := range added {
		if audio, found := v.segments.list.ImportedClip(id); found && v.encoding.audioGeneration == source.Generation && v.encoding.excludedAudio[audio.Stream] {
			if v.encoding.excludedImportedAudio == nil {
				v.encoding.excludedImportedAudio = make(map[uint64]bool)
			}
			v.encoding.excludedImportedAudio[audio.Track] = true
		}
	}
	v.syncTimeline()
	v.selectImportedClip(added[0])
	v.audioEditChanged()
}

func (v *Preview) handleVideoAudioDetach(mouse imgui.Vec2, top, bottom, left float32, position time.Duration, interactive bool) {
	u := &v.timeline
	if interactive && mouse.X >= left && mouse.Y >= top && mouse.Y < bottom && imgui.IsMouseClickedBoolV(imgui.MouseButtonRight, false) {
		if _, clip, ok := u.index.SourceTime(position); ok {
			if v.segments.list.WholeSource() {
				clip = -1
			}
			u.detachMenu = detachAudioMenu{source: u.audioGeneration, revision: u.revision, clip: clip}
			imgui.OpenPopupStr("##video audio settings")
		}
	}
	if !imgui.BeginPopup("##video audio settings") {
		return
	}
	defer imgui.EndPopup()
	menu := u.detachMenu
	if menu.source != u.audioGeneration || menu.revision != u.revision {
		imgui.CloseCurrentPopup()
		return
	}
	imgui.BeginDisabledV(v.exportBusy() || len(u.audioTracks) == 0)
	if imgui.MenuItemBool("Detach audio") {
		v.detachSourceAudio(menu.clip, -1)
		imgui.CloseCurrentPopup()
	}
	imgui.EndDisabled()
}

func (v *Preview) drawDetachedAudio(draw *imgui.DrawList, rows timelineAudioRows, left, right float32, project func(time.Duration) float32) {
	s := &v.segments.list
	if !s.HasDetachedAudio() {
		return
	}
	for index := v.timeline.first; index < v.timeline.last; index++ {
		clip := v.timeline.index.At(index)
		x1, x2 := max(left, project(clip.Start)), min(right, project(clip.End))
		for row := rows.first; row < rows.last; row++ {
			if s.AudioDetached(index, v.timeline.audioTracks[row].stream) {
				y := rows.y(row)
				draw.AddRectFilled(imgui.Vec2{X: x1, Y: y + 2}, imgui.Vec2{X: x2, Y: y + rows.height - 2}, imgui.ColorU32Col(imgui.ColFrameBg))
				draw.PushClipRectV(imgui.Vec2{X: x1, Y: y}, imgui.Vec2{X: x2, Y: y + rows.height}, true)
				draw.AddTextVec2(imgui.Vec2{X: x1 + 4, Y: y + (rows.height-imgui.TextLineHeight())/2}, imgui.ColorU32Col(imgui.ColTextDisabled), "Detached")
				draw.PopClipRect()
			}
		}
	}
}

func (v *Preview) sourceAudioLinked(clip, stream int) bool {
	if clip >= 0 {
		return !v.segments.list.AudioDetached(clip, stream)
	}
	return v.segments.list.HasLinkedAudio(stream, 0, v.timeline.index.Len())
}
