package desktop

/*
#include "native_windows.h"
*/
import "C"

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/domain"
	"video-editor/internal/mediatools"
	"video-editor/internal/playback"
	"video-editor/internal/probe"
)

type importedAudioTrack struct {
	id             uint64
	name           string
	spans          []domain.ImportedAudio
	clips          []domain.ImportedAudio
	player         *playback.Player
	move           uint64
	realignAfter   time.Time
	outOfSyncSince time.Time
	waitForClock   time.Time
	scheduled      domain.ImportedAudio
	hasEdit        bool
	gain           int
	muted          bool
	audioRequest   uint64
	monitorGain    float64
}

type importedAudioControls struct {
	clips         []domain.ImportedAudio
	tracks        []importedAudioTrack
	revision      uint64
	selected      uint64
	gesture       importedAudioGesture
	menu          importedAudioMenu
	retiring      []*playback.Player
	end           time.Duration
	draft         *domain.ImportedAudio
	dialog        bool
	pendingOffset time.Duration
	offset        string
	errorText     string
	previewError  string
	wasPlaying    bool
	tail          audioTail
}

func (a *importedAudioControls) references() []domain.AudioReference {
	var result []domain.AudioReference
	for _, clip := range a.clips {
		result = append(result, clip.AudioReference)
	}
	return result
}

func (a *importedAudioControls) clear() {
	for _, track := range a.tracks {
		if track.player != nil {
			track.player.Shutdown()
			a.retiring = append(a.retiring, track.player)
		}
	}
	*a = importedAudioControls{retiring: a.retiring, dialog: a.dialog}
}

func (a *importedAudioControls) retireDone() bool {
	pending := a.retiring[:0]
	for _, player := range a.retiring {
		select {
		case <-player.Done():
		default:
			pending = append(pending, player)
		}
	}
	clear(a.retiring[len(pending):])
	a.retiring = pending
	return len(pending) == 0
}

func loadImportedAudio(ctx context.Context, ffprobe string, references []domain.AudioReference, known map[string]probe.Metadata) ([]domain.ImportedAudio, error) {
	var result []domain.ImportedAudio
	byPath := make(map[string]probe.Metadata, len(references))
	for path, metadata := range known {
		byPath[path] = metadata
	}
	for _, ref := range references {
		metadata, found := byPath[ref.Path]
		if !found {
			if strings.HasPrefix(filepath.ToSlash(ref.Path), "//") {
				return nil, errors.New("import audio from a local file")
			}
			var err error
			metadata, err = probe.Read(ctx, ffprobe, ref.Path)
			if err != nil {
				return nil, fmt.Errorf("cannot open imported audio %q: %w", ref.Path, err)
			}
			byPath[ref.Path] = metadata
		}
		audio := domain.ImportedAudio{Stream: -1}
		for _, stream := range metadata.Streams {
			if stream.Audio != nil && (ref.SourceStream < 0 || ref.SourceStream == stream.Index) {
				audio.Stream = stream.Index
				if metadata.Duration != nil {
					audio.Duration = *metadata.Duration
				}
				ref.SourceStream = stream.Index
				break
			}
		}
		audio.AudioReference = ref
		if err := audio.Validate(); err != nil {
			return nil, fmt.Errorf("%q has no usable audio or has an invalid timeline position", ref.Path)
		}
		result = append(result, audio)
	}
	return result, nil
}

func (v *Preview) inspectImportedAudio(path string) {
	if !v.controlsAvailable() || len(v.importedAudio.tracks) >= domain.MaxImportedAudio || len(v.importedAudio.clips) >= domain.MaxImportedAudioClips {
		return
	}
	position := v.importedAudio.pendingOffset
	v.project.status = "Reading audio…"
	ffprobe := v.options.FFprobePath
	v.startProjectTask(func(ctx context.Context) projectResult {
		binary, err := mediatools.DiscoverFFprobe(ctx, ffprobe)
		if err != nil {
			return projectResult{err: err}
		}
		clips, err := loadImportedAudio(ctx, binary.Path, []domain.AudioReference{{Path: path, Offset: position, SourceStream: -1}}, nil)
		if err != nil {
			return projectResult{err: err}
		}
		return projectResult{audio: &clips[0]}
	})
}

func (v *Preview) drawImportAudioDialog() {
	a := &v.importedAudio
	const popup = "Place imported audio"
	if a.draft == nil && !a.dialog {
		return
	}
	if !a.dialog {
		a.offset, a.errorText = signedTimecode(a.draft.Offset), ""
		imgui.OpenPopupStr(popup)
		a.dialog = true
	}
	s := uiScale()
	prepareModalPopup(max(420*s, imgui.FrameHeight()*22))
	pushModalDialogStyle()
	open := imgui.BeginPopupModalV(popup, nil, imgui.WindowFlagsAlwaysAutoResize|imgui.WindowFlagsNoSavedSettings)
	popModalDialogStyle()
	if !open {
		a.dialog, a.draft = false, nil
		return
	}
	defer imgui.EndPopup()
	if a.draft == nil {
		a.dialog = false
		imgui.CloseCurrentPopup()
		return
	}
	pushThemeFont(themeFontUIBold, 13)
	imgui.TextWrapped(filepath.Base(a.draft.Path))
	popThemeFont()
	imgui.Dummy(imgui.Vec2{Y: 6 * s})
	imgui.TextDisabled("Start position on timeline (negative values start before video 00:00:00.000)")
	if imgui.IsWindowAppearing() {
		imgui.SetKeyboardFocusHere()
	}
	imgui.SetNextItemWidth(-1)
	pushThemeFont(themeFontMono, 12)
	enter := imgui.InputTextWithHint("##audio position", "[-]HH:MM:SS.mmm", &a.offset, imgui.InputTextFlagsAutoSelectAll|imgui.InputTextFlagsEnterReturnsTrue, nil)
	popThemeFont()
	if a.errorText != "" {
		imgui.Dummy(imgui.Vec2{Y: 6 * s})
		drawNoticeCard(a.errorText, themeColDanger)
	}
	imgui.Dummy(imgui.Vec2{Y: 10 * s})
	btnH := 28 * s
	if accentButton("Import###import_audio_go", imgui.Vec2{X: 90 * s, Y: btnH}) || enter {
		offset, err := parseAudioPosition(a.offset)
		if err == nil {
			a.draft.Offset = offset
			err = a.draft.Validate()
		}
		if err == nil {
			v.addImportedAudio(*a.draft)
			a.dialog, a.draft = false, nil
			imgui.CloseCurrentPopup()
			return
		}
		a.errorText = err.Error()
	}
	imgui.SameLineV(0, 8*s)
	if imgui.ButtonV("Cancel###import_audio_cancel", imgui.Vec2{X: 80 * s, Y: btnH}) || imgui.IsKeyPressedBoolV(imgui.KeyEscape, false) {
		a.dialog, a.draft = false, nil
		imgui.CloseCurrentPopup()
	}
}

func (v *Preview) addImportedAudio(audio domain.ImportedAudio) {
	id, err := v.segments.list.AddImportedAudio(audio)
	if err != nil {
		v.importedAudio.errorText = err.Error()
		return
	}
	v.selectImportedClip(id)
	v.syncImportedAudio()
}

func (v *Preview) syncImportedAudio() {
	a := &v.importedAudio
	if a.revision == v.segments.list.ImportedRevision() {
		return
	}
	previous := make(map[uint64]importedAudioTrack, len(a.tracks))
	for _, track := range a.tracks {
		previous[track.id] = track
	}
	a.clips = v.segments.list.ImportedAudio()
	a.revision = v.segments.list.ImportedRevision()
	a.tracks, a.end = nil, 0
	indices := make(map[uint64]int)
	for _, clip := range a.clips {
		index, found := indices[clip.Track]
		if !found {
			track := previous[clip.Track]
			delete(previous, clip.Track)
			track.id, track.name, track.clips, track.spans = clip.Track, filepath.Base(clip.Path), nil, nil
			if clip.Detached {
				track.name = fmt.Sprintf("Audio #%d (detached)", clip.Stream)
			}
			index = len(a.tracks)
			a.tracks = append(a.tracks, track)
			indices[clip.Track] = index
		}
		span := clip
		span.SourceEnd = span.Out()
		a.tracks[index].clips = append(a.tracks[index].clips, span)
		a.end = max(a.end, clip.End())
	}
	for i := range a.tracks {
		track := &a.tracks[i]
		slices.SortFunc(track.clips, func(x, y domain.ImportedAudio) int { return cmp.Compare(x.Offset, y.Offset) })
		track.spans = slices.Clone(track.clips)
		merged := track.spans[:0]
		for _, span := range track.spans {
			if len(merged) > 0 {
				last := &merged[len(merged)-1]
				if last.End() == span.Offset && last.Out() == span.SourceStart && last.Muted == span.Muted && last.GainDB == span.GainDB {
					last.SourceEnd = span.Out()
					continue
				}
			}
			merged = append(merged, span)
		}
		track.spans = merged
	}
	for _, track := range previous {
		if track.player != nil {
			track.player.Shutdown()
			a.retiring = append(a.retiring, track.player)
		}
	}
	if _, found := v.segments.list.ImportedClip(a.selected); !found {
		a.selected = 0
	}
	a.gesture = importedAudioGesture{}
	a.previewError = ""
	v.resetCutAnalysis()
	v.resetTrim()
	v.encodeSettingsChanged()
}

func (v *Preview) exportAudioWindow(all bool) (start, end time.Duration) {
	v.syncTimeline()
	if all || v.segments.list.WholeSource() {
		return 0, v.timelineDuration()
	}
	if index := v.segments.selected; index >= 0 && index < v.timeline.index.Len() {
		clip := v.timeline.index.At(index)
		return clip.Start, clip.End
	}
	return 0, 0
}

func (v *Preview) hasImportedAudioInExport(all bool) bool {
	if len(v.importedAudio.clips) == 0 {
		return false
	}
	start, end := v.exportAudioWindow(all)
	for _, clip := range v.importedAudio.clips {
		if _, ok := clip.Slice(start, end); ok {
			return true
		}
	}
	return false
}

func (v *Preview) drawImportedAudioHeaders(draw *imgui.DrawList, importedTop, rowHeight, rowGap, x, left, scale float32, mouse imgui.Vec2, hovered bool) {
	a := &v.importedAudio
	stride := rowHeight + rowGap
	btnW, btnH := 14*scale, 18*scale
	muteX := left - 8*scale - btnW
	for index, track := range a.tracks {
		y := importedTop + float32(index)*stride
		if y+rowHeight <= draw.ClipRectMin().Y || y >= draw.ClipRectMax().Y {
			continue
		}
		waveRGB, _ := trackWaveAndBody(index, true)
		chipH := rowHeight * 0.55
		chipY := y + (rowHeight-chipH)*0.5
		draw.AddRectFilledV(imgui.Vec2{X: x + 10*scale, Y: chipY}, imgui.Vec2{X: x + 13*scale, Y: chipY + chipH}, themeU32(waveRGB, 1), 1.5*scale, 0)

		pushThemeFont(themeFontMono, 10)
		idText := fmt.Sprintf("M%d", index+1)
		idSz := imgui.CalcTextSize(idText)
		draw.AddTextVec2(imgui.Vec2{X: x + 21*scale, Y: y + (rowHeight-idSz.Y)*0.5}, themeU32(themeColTextFaint, 1), idText)
		popThemeFont()

		nameLeft := x + 21*scale + idSz.X + 6*scale
		nameRight := muteX - 4*scale
		pushThemeFont(themeFontUI, 12)
		if nameRight > nameLeft+4 {
			draw.PushClipRectV(imgui.Vec2{X: nameLeft, Y: y}, imgui.Vec2{X: nameRight, Y: y + rowHeight}, true)
			draw.AddTextVec2(imgui.Vec2{X: nameLeft, Y: y + (rowHeight-imgui.TextLineHeight())*0.5}, themeU32(themeColText, 1), track.name)
			draw.PopClipRect()
		}
		popThemeFont()

		btnY := y + (rowHeight-btnH)*0.5
		muted := len(track.clips) > 0 && track.clips[0].Muted
		mHov := hovered && mouse.X >= muteX && mouse.X <= muteX+btnW && mouse.Y >= btnY && mouse.Y <= btnY+btnH
		drawTrackHeaderToggle(draw, muteX, btnY, btnW, btnH, scale, "M", muted, mHov, false)
	}
}

func (v *Preview) drawImportedAudioClips(draw *imgui.DrawList, importedTop, rowHeight, rowGap, left, right, scale float32, project func(time.Duration) float32) {
	a := &v.importedAudio
	stride := rowHeight + rowGap
	topPad := min(12*scale, rowHeight*0.3)
	botPad := min(2*scale, rowHeight*0.08)
	for index, track := range a.tracks {
		y := importedTop + float32(index)*stride
		if y+rowHeight <= draw.ClipRectMin().Y || y >= draw.ClipRectMax().Y {
			continue
		}
		waveRGB, bodyRGB := trackWaveAndBody(index, true)
		for _, clip := range track.clips {
			if a.gesture.active && a.gesture.preview.ID == clip.ID {
				clip = a.gesture.preview
			}
			if clip.End() <= 0 {
				continue
			}
			x1, x2 := max(left, project(max(0, clip.Offset))), min(right, project(clip.End()))
			if x2 <= x1 {
				continue
			}
			pMin := imgui.Vec2{X: x1, Y: y}
			pMax := imgui.Vec2{X: x2, Y: y + rowHeight}
			draw.AddRectFilledV(pMin, pMax, themeU32(bodyRGB, 1), 1*scale, 0)

			// Waveform band (baseline or cached source waveform if detached) + gain line.
			waveTop, waveBot := y+topPad, y+rowHeight-botPad
			midY := (waveTop + waveBot) * 0.5
			draw.AddLine(imgui.Vec2{X: x1, Y: midY}, imgui.Vec2{X: x2, Y: midY}, themeU32(waveRGB, 0.55))
			if !clip.Muted {
				drawAudioGainLine(draw, x1, x2, waveTop, waveBot, clip.GainDB)
			}

			draw.PushClipRectV(pMin, pMax, true)
			pushThemeFont(themeFontSmall, 10)
			draw.AddTextVec2(imgui.Vec2{X: x1 + 6*scale, Y: y + 1*scale}, themeU32(0xFFFFFF, 0.85), track.name)
			popThemeFont()
			if clip.Muted {
				drawAudioMuteHatch(draw, pMin, pMax, scale)
			} else if clip.GainDB > 0 {
				drawAudioGainBadge(draw, x1, x2, y, scale, clip.GainDB)
			}
			draw.PopClipRect()
			if clip.ID == a.selected {
				draw.AddRectV(imgui.Vec2{X: x1 + 1, Y: y + 1}, imgui.Vec2{X: x2 - 1, Y: y + rowHeight - 1}, themeU32(themeColAccent, 1), 1*scale, 2*scale, 0)
			}
		}
	}
}
