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

func (v *Preview) drawImportedAudioClips(draw *imgui.DrawList, rows timelineAudioRows, left, right float32, project func(time.Duration) float32) {
	a := &v.importedAudio
	for index, track := range a.tracks {
		row := len(v.timeline.audioTracks) + index
		y := rows.y(row)
		if y+rows.height <= draw.ClipRectMin().Y || y >= draw.ClipRectMax().Y {
			continue
		}
		draw.AddLine(imgui.Vec2{X: left, Y: y}, imgui.Vec2{X: right, Y: y}, imgui.ColorU32Col(imgui.ColBorder))
		for _, clip := range track.clips {
			if a.gesture.active && a.gesture.preview.ID == clip.ID {
				clip = a.gesture.preview
			}
			if clip.End() <= 0 {
				continue
			}
			x1, x2 := max(left, project(max(0, clip.Offset))), min(right, project(clip.End()))
			if x2 > x1 {
				color := imgui.ColHeaderHovered
				if clip.ID == a.selected {
					color = imgui.ColHeaderActive
				}
				draw.AddRectFilled(imgui.Vec2{X: x1, Y: y + 2}, imgui.Vec2{X: x2, Y: y + rows.height - 2}, imgui.ColorU32Col(color))
				if clip.Muted {
					draw.AddRectFilled(imgui.Vec2{X: x1, Y: y + 2}, imgui.Vec2{X: x2, Y: y + rows.height - 2}, imgui.ColorU32ColV(imgui.ColWindowBg, .65))
				}
				draw.PushClipRectV(imgui.Vec2{X: x1, Y: y}, imgui.Vec2{X: x2, Y: y + rows.height}, true)
				label := track.name + "  " + audioGainLabel(clip.GainDB)
				if clip.Muted {
					label += "  Muted"
				}
				draw.AddTextVec2(imgui.Vec2{X: x1 + 4, Y: y + (rows.height-imgui.TextLineHeight())/2}, imgui.ColorU32Col(imgui.ColText), label)
				for _, x := range []float32{x1, x2 - 1} {
					draw.AddLine(imgui.Vec2{X: x, Y: y + 3}, imgui.Vec2{X: x, Y: y + rows.height - 3}, imgui.ColorU32Col(imgui.ColBorder))
				}
				draw.PopClipRect()
			}
		}
	}
}
