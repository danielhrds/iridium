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

func (v *Preview) sourceAudioLinked(clip, stream int) bool {
	if clip >= 0 {
		return !v.segments.list.AudioDetached(clip, stream)
	}
	return v.segments.list.HasLinkedAudio(stream, 0, v.timeline.index.Len())
}
