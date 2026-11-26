package desktop

import (
	"fmt"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/domain"
	"video-editor/internal/probe"
	"video-editor/internal/reencode"
)

func (v *Preview) drawAudioExportSettings(metadata probe.Metadata) bool {
	e := &v.encoding
	changed := false
	mode := "Separate tracks"
	if e.audioOutput.Mix {
		mode = "Mix into one track"
	}
	if selected, ok := choice("Audio output", mode, []string{"Separate tracks", "Mix into one track"}); ok {
		e.audioOutput = domain.AudioOutput{}
		if selected == "Mix into one track" {
			e.audioOutput = domain.AudioOutput{Mix: true, SampleRate: 48000, Layout: "stereo"}
		}
		changed = true
	}
	if e.audioOutput.Mix {
		rate := fmt.Sprintf("%d Hz", e.audioOutput.SampleRate)
		if selected, ok := choice("Mix sample rate", rate, []string{"44100 Hz", "48000 Hz"}); ok {
			e.audioOutput.SampleRate = 48000
			if selected == "44100 Hz" {
				e.audioOutput.SampleRate = 44100
			}
			changed = true
		}
		if selected, ok := choice("Mix channels", e.audioOutput.Layout, []string{"mono", "stereo"}); ok {
			e.audioOutput.Layout, changed = selected, true
		}
		imgui.TextWrapped("Sources are converted to this sample rate and channel layout.")
		if imgui.Checkbox("Average selected tracks (1/N)", &e.audioOutput.Average) {
			changed = true
		}
		if e.audioOutput.Average {
			imgui.TextWrapped("Fixed reduction; muted tracks still count.")
		} else {
			imgui.TextWrapped("Sums track levels. Peaks above 0 dB can clip.")
		}
	} else {
		imgui.TextWrapped("Each track keeps its sample rate and channels.")
	}
	imgui.TextUnformatted("Include audio tracks:")
	count := 0
	for _, stream := range metadata.Streams {
		if stream.Audio == nil || !v.sourceAudioLinked(-1, stream.Index) {
			continue
		}
		count++
		selected := !e.excludedAudio[stream.Index]
		if imgui.Checkbox(streamDescription(stream), &selected) {
			if e.excludedAudio == nil {
				e.excludedAudio = make(map[int]bool)
			}
			e.excludedAudio[stream.Index], changed = !selected, true
		}
	}
	for _, track := range v.importedAudio.tracks {
		count++
		selected := !e.excludedImportedAudio[track.id]
		if imgui.Checkbox(fmt.Sprintf("%s##export audio %d", track.name, track.id), &selected) {
			if e.excludedImportedAudio == nil {
				e.excludedImportedAudio = make(map[uint64]bool)
			}
			e.excludedImportedAudio[track.id], changed = !selected, true
		}
	}
	if count == 0 {
		imgui.TextDisabled("No audio tracks.")
	}
	return changed
}

func (v *Preview) drawAudioCodecSettings() (changed, manual bool) {
	e := &v.encoding
	if selected, ok := choice("Audio codec", e.profile.AudioName(), []string{"AAC", "PCM 16-bit"}); ok {
		e.profile.AudioEncoder = "aac"
		if selected == "PCM 16-bit" {
			e.profile.AudioEncoder = "pcm_s16le"
		}
		changed = true
	}
	imgui.BeginDisabledV(e.profile.AudioEncoder != "aac")
	if integerField("Audio kbit/s per stream", &e.profile.AudioKbps) {
		changed, manual = true, true
	}
	imgui.EndDisabled()
	return
}

// useSourceVideoSettings clears the video conversions that hybrid export cannot apply.
func (v *Preview) useSourceVideoSettings() {
	e := &v.encoding
	e.fps, e.limitSize, e.customResolution = 0, false, false
	e.profile.Resolution = reencode.Resolution{}
	v.encodeSettingsChanged()
	v.rememberExportPreferences()
}

func (v *Preview) drawHybridSettings() {
	e := &v.encoding
	imgui.TextWrapped("Copies video without re-encoding; encodes audio edits and mixing. Cuts require verified video boundaries.")
	if e.fps != 0 || e.limitSize || !e.profile.Resolution.Source() {
		imgui.TextWrapped("Hybrid requires Source FPS, Source resolution and no size limit.")
		if imgui.Button("Use Source video settings") {
			v.useSourceVideoSettings()
		}
	}
	changed, _ := v.drawAudioCodecSettings()
	if v.drawAudioExportSettings(v.Source().Metadata) {
		changed = true
		v.resetCutAnalysis()
		v.resetTrim()
	}
	if changed {
		v.encodeSettingsChanged()
		v.rememberExportPreferences()
	}
}
