package desktop

/*
#include "native_windows.h"
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/domain"
	"video-editor/internal/mediatools"
	"video-editor/internal/playback"
	"video-editor/internal/probe"
)

type importedAudioClip struct {
	domain.ImportedAudio
	name         string
	player       *playback.Player
	move         uint64
	realignAfter time.Time
}

type importedAudioControls struct {
	clips         []importedAudioClip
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
	for _, clip := range a.clips {
		if clip.player != nil {
			clip.player.Shutdown()
			a.retiring = append(a.retiring, clip.player)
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

func loadImportedAudio(ctx context.Context, ffprobe string, references []domain.AudioReference) ([]domain.ImportedAudio, error) {
	var result []domain.ImportedAudio
	byPath := make(map[string]domain.ImportedAudio, len(references))
	for _, ref := range references {
		audio, found := byPath[ref.Path]
		if !found {
			if strings.HasPrefix(filepath.ToSlash(ref.Path), "//") {
				return nil, errors.New("import audio from a local file")
			}
			metadata, err := probe.Read(ctx, ffprobe, ref.Path)
			if err != nil {
				return nil, fmt.Errorf("cannot open imported audio %q: %w", ref.Path, err)
			}
			for _, stream := range metadata.Streams {
				if stream.Audio != nil {
					audio.Stream = stream.Index
					if metadata.Duration != nil {
						audio.Duration = *metadata.Duration
					}
					break
				}
			}
			byPath[ref.Path] = audio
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
	if !v.controlsAvailable() || len(v.importedAudio.clips) >= domain.MaxImportedAudio {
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
		clips, err := loadImportedAudio(ctx, binary.Path, []domain.AudioReference{{Path: path, Offset: position}})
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
		a.offset, a.errorText = boundaryTimecode(a.draft.Offset), ""
		imgui.OpenPopupStr(popup)
		a.dialog = true
	}
	width := min(imgui.MainViewport().WorkSize().X-imgui.FrameHeight()*2, imgui.FrameHeight()*22)
	imgui.SetNextWindowSizeV(imgui.Vec2{X: max(1, width)}, imgui.CondAlways)
	if !imgui.BeginPopupModalV(popup, nil, imgui.WindowFlagsAlwaysAutoResize) {
		a.dialog, a.draft = false, nil
		return
	}
	defer imgui.EndPopup()
	if a.draft == nil {
		a.dialog = false
		imgui.CloseCurrentPopup()
		return
	}
	imgui.TextWrapped(filepath.Base(a.draft.Path))
	imgui.TextUnformatted("Start on timeline")
	if imgui.IsWindowAppearing() {
		imgui.SetKeyboardFocusHere()
	}
	imgui.SetNextItemWidth(-1)
	enter := imgui.InputTextWithHint("##audio position", "[-]HH:MM:SS.mmm", &a.offset, imgui.InputTextFlagsAutoSelectAll|imgui.InputTextFlagsEnterReturnsTrue, nil)
	if imgui.Button("Import") || enter {
		text := strings.TrimSpace(a.offset)
		offset, err := parseTimecode(strings.TrimPrefix(text, "-"))
		if strings.HasPrefix(text, "-") {
			offset = -offset
		}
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
	imgui.SameLine()
	if imgui.Button("Cancel") || imgui.IsKeyPressedBoolV(imgui.KeyEscape, false) {
		a.dialog, a.draft = false, nil
		imgui.CloseCurrentPopup()
	}
	if a.errorText != "" {
		imgui.TextWrapped(a.errorText)
	}
}

func (v *Preview) addImportedAudio(audio domain.ImportedAudio) {
	a := &v.importedAudio
	a.clips = append(a.clips, importedAudioClip{ImportedAudio: audio, name: filepath.Base(audio.Path)})
	a.end = max(a.end, audio.End())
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

func (v *Preview) drawImportedAudioClips(draw *imgui.DrawList, rows timelineAudioRows, left, right float32, project func(time.Duration) float32) {
	for index, clip := range v.importedAudio.clips {
		row := len(v.timeline.audioTracks) + index
		y := rows.y(row)
		if y+rows.height <= draw.ClipRectMin().Y || y >= draw.ClipRectMax().Y {
			continue
		}
		draw.AddLine(imgui.Vec2{X: left, Y: y}, imgui.Vec2{X: right, Y: y}, imgui.ColorU32Col(imgui.ColBorder))
		if clip.End() <= 0 {
			continue
		}
		x1, x2 := max(left, project(max(0, clip.Offset))), min(right, project(clip.End()))
		if x2 > x1 {
			draw.AddRectFilled(imgui.Vec2{X: x1, Y: y + 2}, imgui.Vec2{X: x2, Y: y + rows.height - 2}, imgui.ColorU32Col(imgui.ColHeaderHovered))
			draw.PushClipRectV(imgui.Vec2{X: x1, Y: y}, imgui.Vec2{X: x2, Y: y + rows.height}, true)
			draw.AddTextVec2(imgui.Vec2{X: x1 + 4, Y: y + (rows.height-imgui.TextLineHeight())/2}, imgui.ColorU32Col(imgui.ColText), clip.name)
			draw.PopClipRect()
		}
	}
}
