package desktop

import (
	"fmt"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/reencode"
)

func choice(label, current string, values []string) (string, bool) {
	imgui.TextUnformatted(label)
	imgui.SetNextItemWidth(-1)
	if !imgui.BeginCombo("##"+label, current) {
		return current, false
	}
	defer imgui.EndCombo()
	for _, value := range values {
		if imgui.SelectableBoolV(value, current == value, 0, imgui.Vec2{}) {
			return value, value != current
		}
		if current == value {
			imgui.SetItemDefaultFocus()
		}
	}
	return current, false
}

func integerField(label string, value *int) bool {
	n := int32(*value)
	imgui.TextUnformatted(label)
	imgui.SetNextItemWidth(-1)
	if !imgui.InputInt("##"+label, &n) {
		return false
	}
	*value = int(n)
	return true
}

func (v *Preview) drawEncodeSettings(focused bool) {
	e := &v.encoding
	e.initialize()
	source := v.Source()
	if e.audioGeneration != source.Generation {
		e.excludedAudio = make(map[int]bool)
		e.audioGeneration = source.Generation
	}
	imgui.BeginDisabledV(!focused || v.exportBusy())
	defer imgui.EndDisabled()
	changed := false
	manual := false
	mode := "Quality (CRF)"
	if e.limitSize {
		mode = "Maximum file size"
	} else if e.profile.RateControl == reencode.AverageBitrate {
		mode = "Average bitrate"
	}
	if selected, ok := choice("Rate control", mode, []string{"Quality (CRF)", "Average bitrate", "Maximum file size"}); ok {
		e.limitSize = selected == "Maximum file size"
		if !e.limitSize {
			e.profile.RateControl = reencode.Quality
			if selected == "Average bitrate" {
				e.profile.RateControl = reencode.AverageBitrate
				if e.profile.VideoKbps == 0 {
					e.profile.VideoKbps = 6000
				}
			}
		}
		changed, manual = true, true
	}
	if !e.limitSize {
		presets := reencode.BuiltinProfiles()
		name := "Manual"
		if e.preset >= 0 && e.preset < len(presets) {
			name = presets[e.preset].Name
		}
		names := []string{"Manual"}
		for _, preset := range presets {
			names = append(names, preset.Name)
		}
		if selected, ok := choice("Quality preset", name, names); ok {
			e.preset = -1
			e.profile.Name = "Custom"
			for n, preset := range presets {
				if preset.Name == selected {
					e.preset = n
					e.profile.CRF = preset.CRF
					e.profile.Speed = preset.Speed
					e.profile.AudioKbps = preset.AudioKbps
					e.profile.RateControl = reencode.Quality
					e.profile.Name = preset.Name
				}
			}
			changed = true
		}
	}
	if selected, ok := choice("Video codec", e.profile.VideoName(), []string{"H.264", "HEVC"}); ok {
		e.profile.VideoEncoder = "libx264"
		if selected == "HEVC" {
			e.profile.VideoEncoder = "libx265"
		}
		changed = true
	}
	if e.limitSize {
		name := fmt.Sprintf("%d MB", e.sizePresetMB)
		if e.customSizeLimit {
			name = "Custom"
		}
		if selected, ok := choice("Maximum file size", name, []string{"20 MB", "50 MB", "200 MB", "500 MB", "Custom"}); ok {
			e.customSizeLimit = selected == "Custom"
			if !e.customSizeLimit {
				fmt.Sscanf(selected, "%d MB", &e.sizePresetMB)
			}
			changed = true
		}
		if e.customSizeLimit {
			imgui.TextUnformatted("Maximum MB")
			imgui.SetNextItemWidth(-1)
			if imgui.InputTextWithHint("##Maximum MB", "e.g. 35.5", &e.customMaxMB, imgui.InputTextFlagsAutoSelectAll, nil) {
				changed = true
			}
		}
		imgui.TextDisabled("Maximum, not an exact final size. 1 MB = 1,000,000 bytes.")
		imgui.TextDisabled("Two-pass encoding. Smaller limits, higher FPS or larger frames can reduce quality.")
	} else if e.profile.RateControl == reencode.AverageBitrate {
		if integerField("Video kbit/s", &e.profile.VideoKbps) {
			changed = true
			manual = true
		}
		imgui.TextDisabled("Single pass; bitrate is an average target, not a file-size limit.")
	} else {
		if integerField("CRF (0-51)", &e.profile.CRF) {
			changed = true
			manual = true
		}
		imgui.TextDisabled("Lower CRF gives higher quality and larger files.")
	}
	if selected, ok := choice("Encoder speed", e.profile.Speed, []string{"ultrafast", "superfast", "veryfast", "faster", "fast", "medium", "slow", "slower", "veryslow", "placebo"}); ok {
		e.profile.Speed = selected
		changed = true
		manual = true
	}
	fpsName := "Source"
	if e.fps != 0 {
		fpsName = fmt.Sprintf("%d FPS", e.fps)
	}
	fpsNames := []string{"Source"}
	for _, rate := range reencode.FrameRates() {
		fpsNames = append(fpsNames, fmt.Sprintf("%d FPS", rate.Numerator))
	}
	if selected, ok := choice("Output FPS", fpsName, fpsNames); ok {
		e.fps = 0
		for _, rate := range reencode.FrameRates() {
			if selected == fmt.Sprintf("%d FPS", rate.Numerator) {
				e.fps = rate.Numerator
			}
		}
		changed = true
	}
	if e.fps != 0 {
		imgui.TextDisabled("Repeats or drops frames; preserves the last selected source image.")
	}
	resName := "Source"
	if !e.profile.Resolution.Source() {
		resName = fmt.Sprintf("%d x %d", e.profile.Resolution.Width, e.profile.Resolution.Height)
	}
	if e.customResolution {
		resName = "Custom"
	}
	if selected, ok := choice("Resolution", resName, []string{"Source", "1280 x 720", "1920 x 1080", "2560 x 1440", "Custom"}); ok {
		e.customResolution = selected == "Custom"
		switch selected {
		case "Source":
			e.profile.Resolution = reencode.Resolution{}
		case "1280 x 720":
			e.profile.Resolution = reencode.Resolution{Width: 1280, Height: 720}
		case "1920 x 1080":
			e.profile.Resolution = reencode.Resolution{Width: 1920, Height: 1080}
		case "2560 x 1440":
			e.profile.Resolution = reencode.Resolution{Width: 2560, Height: 1440}
		case "Custom":
			e.profile.Resolution = reencode.Resolution{Width: int(e.customSize[0]), Height: int(e.customSize[1])}
		}
		changed = true
	}
	if e.customResolution {
		imgui.TextUnformatted("Width / height")
		imgui.SetNextItemWidth(-1)
		if imgui.InputInt2("##Width / height", &e.customSize) {
			e.profile.Resolution = reencode.Resolution{Width: int(e.customSize[0]), Height: int(e.customSize[1])}
			changed = true
		}
	}
	if !e.profile.Resolution.Source() {
		imgui.TextDisabled("Fit: keeps display proportions and adds bars when needed.")
	}
	imgui.Separator()
	if selected, ok := choice("Audio codec", e.profile.AudioName(), []string{"AAC", "PCM 16-bit"}); ok {
		e.profile.AudioEncoder = "aac"
		if selected == "PCM 16-bit" {
			e.profile.AudioEncoder = "pcm_s16le"
		}
		changed = true
	}
	imgui.BeginDisabledV(e.profile.AudioEncoder != "aac")
	if integerField("Audio kbit/s per stream", &e.profile.AudioKbps) {
		changed = true
		manual = true
	}
	imgui.EndDisabled()
	imgui.TextUnformatted("Export audio streams (kept separate):")
	count := 0
	for _, stream := range source.Metadata.Streams {
		if stream.Audio == nil {
			continue
		}
		count++
		selected := !e.excludedAudio[stream.Index]
		if imgui.Checkbox(streamDescription(stream), &selected) {
			if e.excludedAudio == nil {
				e.excludedAudio = make(map[int]bool)
			}
			e.excludedAudio[stream.Index] = !selected
			changed = true
		}
	}
	if count == 0 {
		imgui.TextDisabled("No embedded audio streams.")
	}
	for _, track := range v.importedAudio.tracks {
		imgui.TextUnformatted("Imported: " + track.name)
	}
	if manual {
		e.preset = -1
		e.profile.Name = "Custom"
	}
	if changed {
		v.encodeSettingsChanged()
	}
}

func (v *Preview) DrawEncodeControls() {
	v.syncEncode()
	e := &v.encoding
	focused := windowFocused() && v.picker == nil && !v.wantDialog
	state := reencode.State{}
	if e.worker != nil {
		state = e.worker.Snapshot()
	}
	if state.Busy {
		v.drawEncodeActivity(state, focused)
		return
	}
	if state.Error != "" {
		if state.Error != e.lastError {
			imgui.SetScrollYFloat(0)
		}
		imgui.TextWrapped("Re-encode failed: " + state.Error)
	}
	e.lastError = state.Error
	if state.Cancelled {
		imgui.TextUnformatted("Re-encode cancelled.")
	}
	if state.Result.Path != "" {
		imgui.TextWrapped("Exported: " + state.Result.Path)
		imgui.TextUnformatted("Presentation duration: " + boundaryTimecode(state.Result.Duration))
		imgui.TextUnformatted("File size: " + megabytesText(state.Result.Bytes) + " MB")
		if state.Result.Attempts > 1 {
			imgui.TextUnformatted("Encoded twice to meet the size limit.")
		}
	}
	v.drawEncodeSettings(focused)
	_, validation := v.encodeRequest(true)
	if validation != nil {
		imgui.TextUnformatted(validation.Error())
	}
	imgui.Separator()
	wholeVideo := v.segments.list.WholeSource()
	label := "Prepare selected range"
	if wholeVideo {
		label = "Prepare whole video"
		if v.hasImportedAudioInExport(true) {
			label = "Prepare entire timeline"
		}
	}
	imgui.BeginDisabledV(!focused || v.exportBusy() || validation != nil || !wholeVideo && v.segments.selected < 0)
	if imgui.Button(label) {
		v.prepareEncode(false)
	}
	imgui.EndDisabled()
	if !wholeVideo {
		imgui.BeginDisabledV(!focused || v.exportBusy() || validation != nil)
		label := "Prepare all kept ranges"
		if v.hasImportedAudioInExport(true) {
			label = "Prepare entire timeline"
		}
		if imgui.Button(label) {
			v.prepareEncode(true)
		}
		imgui.EndDisabled()
	}
	if e.worker != nil {
		state = e.worker.Snapshot()
	}
	if e.error != "" {
		imgui.TextUnformatted(e.error)
	}
	if state.Busy {
		v.drawEncodeActivity(state, focused)
		return
	}
	if state.Plan == nil {
		return
	}
	plan := state.Plan.Timeline()
	profile := state.Plan.Profile()
	imgui.Separator()
	if e.wholeVideo {
		imgui.TextUnformatted("Whole video · duration " + durationText(plan.TargetDuration()))
	} else {
		imgui.TextUnformatted(fmt.Sprintf("%d kept ranges · edited duration %s", len(plan.Segments()), durationText(plan.TargetDuration())))
	}
	if plan.MaxBytes() > 0 {
		imgui.TextUnformatted(fmt.Sprintf("Maximum: %s MB · estimated video bitrate: %d kbit/s", megabytesText(plan.MaxBytes()), profile.VideoKbps))
		imgui.TextDisabled("Estimated; final size is verified before saving.")
	}
	if cadence := plan.Cadence(); cadence != nil {
		imgui.TextUnformatted(fmt.Sprintf("%d FPS · %d video frames · video duration %s", cadence.FrameRate.Numerator, cadence.Frames, durationText(cadence.Duration())))
		imgui.TextDisabled("The last video frame may extend less than one frame past the edited duration.")
	}
	audio := "No audio"
	if len(state.Plan.Streams()) > 1 {
		audio = profile.AudioName()
	}
	imgui.TextUnformatted(profile.VideoName() + " / " + audio + " · CPU")
	for _, stream := range state.Plan.Streams() {
		imgui.TextUnformatted(fmt.Sprintf("Source %s #%d -> output #%d (%s)", stream.Kind, stream.SourceIndex, stream.OutputIndex, stream.OutputCodec))
	}
	imgui.BeginDisabledV(!focused)
	if imgui.Button("Export re-encoded video...") {
		v.requestEncodeSave()
	}
	imgui.EndDisabled()
}
