package desktop

/*
#include <stdlib.h>
#include "native_windows.h"
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/domain"
	"video-editor/internal/editing"
	"video-editor/internal/mediatools"
	"video-editor/internal/probe"
	"video-editor/internal/project"
	"video-editor/internal/source"
)

type projectAction C.project_picker_mode

const (
	projectOpen        projectAction = C.PROJECT_OPEN
	projectSave        projectAction = C.PROJECT_SAVE
	projectLocate      projectAction = C.PROJECT_LOCATE
	projectImportAudio projectAction = C.PROJECT_IMPORT_AUDIO
)

type projectLoad struct {
	document  project.Document
	metadata  probe.Metadata
	identity  string
	segments  editing.Segments
	selection rangeSelection
	imported  []domain.ImportedAudio
}

type projectResult struct {
	path    string
	load    *projectLoad
	saved   *project.Document
	audio   *domain.ImportedAudio
	missing bool
	err     error
}

type projectTask struct {
	cancel    context.CancelFunc
	result    chan projectResult
	discarded bool
}

type projectControls struct {
	task         *projectTask
	missing      *projectResult
	locatePrompt bool
	path         string
	status       string
	startPaused  bool
}

func (v *Preview) cancelProject() {
	if task := v.project.task; task != nil {
		task.discarded = true
		task.cancel()
	}
	v.project.missing = nil
	v.project.path, v.project.status = "", ""
	v.project.startPaused = false
}

func (v *Preview) requestProjectPicker(action projectAction) {
	if v.closing || v.picker != nil || v.wantDialog || v.project.task != nil || v.exportBusy() {
		return
	}
	name := ""
	if action == projectImportAudio {
		v.syncTimeline()
		v.importedAudio.pendingOffset, _ = v.editorTimelinePosition()
	}
	if action == projectSave {
		name = v.projectSaveName()
	}
	value := C.CString(name)
	defer C.free(unsafe.Pointer(value))
	if !v.startPicker(&filePicker{project: action, native: C.picker_create_project(C.host_window_handle(), C.project_picker_mode(action), value)}) {
		v.project.status = "Cannot allocate project file picker."
	}
}

func (v *Preview) projectSaveName() string {
	path := v.project.path
	if path == "" {
		path = v.Source().Path
		path = strings.TrimSuffix(path, filepath.Ext(path)) + project.Extension
	}
	return filepath.Base(path)
}

func (v *Preview) finishProjectPicker(action projectAction, status int, path, diagnostic string) {
	if status < 0 {
		v.project.status = diagnostic
	}
	if status != 1 {
		if action == projectSave {
			v.finishCloseSave(false)
		}
		if action == projectLocate && v.project.missing != nil {
			v.project.locatePrompt = true
		}
		return
	}
	switch action {
	case projectOpen:
		if v.confirmOpen(path, true) {
			v.openProjectFile(path)
		}
	case projectLocate:
		if pending := v.project.missing; pending != nil {
			v.openProject(pending.path, path, &pending.load.document)
		}
	case projectSave:
		v.saveProject(path)
		if v.project.task == nil {
			v.finishCloseSave(false)
		}
	case projectImportAudio:
		v.inspectImportedAudio(path)
	}
}

func (v *Preview) startProjectTask(work func(context.Context) projectResult) {
	ctx, cancel := context.WithCancel(context.Background())
	task := &projectTask{cancel: cancel, result: make(chan projectResult, 1)}
	v.project.task = task
	go func() {
		result := work(ctx)
		cancel()
		task.result <- result
		C.host_wake()
	}()
}

func (v *Preview) openProjectFile(path string) {
	v.project.missing = nil
	v.openProject(path, "", nil)
}

func (v *Preview) openProject(path, replacement string, pending *project.Document) {
	if v.closing || v.project.task != nil || v.exportBusy() {
		return
	}
	v.project.status = "Opening project…"
	ffprobe := v.options.FFprobePath
	v.startProjectTask(func(ctx context.Context) projectResult {
		result := projectResult{path: path, load: &projectLoad{}}
		var document project.Document
		if pending != nil {
			document = *pending
			document.Source = replacement
		} else {
			document, result.err = project.Read(path)
			if result.err != nil {
				return result
			}
		}
		result.load.document = document
		info, err := os.Stat(document.Source)
		if errors.Is(err, os.ErrNotExist) {
			result.missing = true
			return result
		}
		if err != nil {
			result.err = err
			return result
		}
		if !info.Mode().IsRegular() {
			result.err = errors.New("the project video must be a regular file")
			return result
		}
		result.err = result.load.inspect(ctx, ffprobe)
		return result
	})
}

func (p *projectLoad) inspect(ctx context.Context, ffprobe string) error {
	binary, err := mediatools.DiscoverFFprobe(ctx, ffprobe)
	if err != nil {
		return err
	}
	p.metadata, err = probe.Read(ctx, binary.Path, p.document.Source)
	if err != nil {
		return err
	}
	p.identity, _ = source.FileIdentity(ctx, p.document.Source)
	if p.metadata.Duration == nil || *p.metadata.Duration <= 0 {
		return errors.New("project video has no usable duration")
	}
	var video bool
	var videoInfo *probe.Video
	audio := make(map[int]bool)
	var audioStreams []int
	for _, stream := range p.metadata.Streams {
		video = video || stream.Video != nil && !stream.Video.AttachedPicture
		if videoInfo == nil && stream.Video != nil && !stream.Video.AttachedPicture {
			videoInfo = stream.Video
		}
		if stream.Audio != nil {
			audio[stream.Index] = true
			audioStreams = append(audioStreams, stream.Index)
		}
	}
	if !video {
		return errors.New("project source has no video stream")
	}
	if err := p.document.Video.ValidateSource(videoInfo.Width, videoInfo.Height); err != nil {
		return err
	}
	if p.document.Video.Active() || !p.document.Export.Profile.Resolution.Source() {
		if _, err := videoInfo.Geometry(); err != nil {
			return err
		}
	}
	for _, index := range p.document.Export.ExcludedAudio {
		if !audio[index] {
			return fmt.Errorf("project video has no audio stream #%d", index)
		}
		delete(audio, index)
	}
	duration := *p.metadata.Duration
	p.segments, err = editing.RestoreSegments(p.document.Ranges, duration)
	if err != nil {
		return err
	}
	if err := p.segments.RestoreAudioMutes(p.document.Audio, audioStreams); err != nil {
		return err
	}
	if err := p.segments.RestoreAudioGains(p.document.Gains, audioStreams); err != nil {
		return err
	}
	if err := p.segments.RestoreAudioDetachments(p.document.Detachments, audioStreams); err != nil {
		return err
	}
	for i, ref := range p.document.ImportedAudio {
		if ref.Detached {
			p.document.ImportedAudio[i].Path = p.document.Source
		}
	}
	if p.imported, err = loadImportedAudio(ctx, binary.Path, p.document.ImportedAudio, map[string]probe.Metadata{p.document.Source: p.metadata}); err != nil {
		return err
	}
	if err := p.segments.RestoreImportedAudio(p.imported); err != nil {
		return err
	}
	p.selection.updateDuration(duration)
	selection := p.document.Selection
	in, out := time.Duration(selection.Start.Ticks), time.Duration(selection.End.Ticks)
	if selection.Start != selectionTimestamp(in) || selection.End != selectionTimestamp(out) {
		return errors.New("project contains an invalid In/Out selection")
	}
	return p.selection.set(in, out)
}

func (v *Preview) saveProject(path string) {
	if v.closing || v.project.task != nil || !v.controlsAvailable() || !v.selection.rangeValue.ready() {
		return
	}
	document := v.projectDocument()
	v.project.status = "Saving project…"
	v.startProjectTask(func(ctx context.Context) projectResult {
		return projectResult{path: path, saved: &document, err: project.Save(ctx, path, document)}
	})
}

func (v *Preview) projectDocument() project.Document {
	v.encoding.initialize()
	v.syncTimeline()
	s, e := v.Source(), &v.encoding
	document := v.projectEdits()
	document.Selection = v.selection.rangeValue.interval
	document.Selected = min(v.segments.selected, v.segments.list.Len()-1)
	document.Export = project.Export{
		Container: v.cuts.format, Mode: e.mode, Profile: e.profile, Preset: e.preset, FPS: e.fps,
		LimitSize: e.limitSize, SizePresetMB: e.sizePresetMB, CustomSizeLimit: e.customSizeLimit, CustomMaxMB: e.customMaxMB,
		CustomResolution: e.customResolution, CustomSize: e.customSize,
		AudioOutput: e.audioOutput,
	}
	if document.Export.Mode == "" {
		document.Export.Mode = domain.StreamCopy
	}
	if document.Export.Container == "" {
		document.Export.Container = domain.MP4
	}
	if e.audioGeneration == s.Generation {
		for _, stream := range s.Metadata.Streams {
			if stream.Audio != nil && e.excludedAudio[stream.Index] {
				document.Export.ExcludedAudio = append(document.Export.ExcludedAudio, stream.Index)
			}
		}
		for _, track := range v.importedAudio.tracks {
			if e.excludedImportedAudio[track.id] {
				document.Export.ExcludedImportedAudio = append(document.Export.ExcludedImportedAudio, track.id)
			}
		}
	}
	return document
}

// projectEdits returns the edit fields of the project document for the current state.
func (v *Preview) projectEdits() project.Document {
	v.syncImportedAudio()
	return project.Document{
		Source:        v.Source().Path,
		Ranges:        v.segments.list.Ranges(),
		Video:         v.videoTransform(),
		Audio:         v.segments.list.AudioMutes(),
		Gains:         v.segments.list.AudioGains(),
		Detachments:   v.segments.list.AudioDetachments(),
		ImportedAudio: v.importedAudio.references(),
	}
}

func (v *Preview) updateProject() {
	p := &v.project
	if p.task == nil {
		return
	}
	select {
	case result := <-p.task.result:
		discarded := p.task.discarded
		p.task = nil
		if result.saved != nil {
			v.finishCloseSave(result.err == nil)
		}
		switch {
		case discarded || v.closing:
		case result.err != nil:
			p.status = result.err.Error()
			if p.missing != nil {
				p.locatePrompt = true
			}
		case result.missing:
			p.missing = &result
			p.status = "Video missing: " + result.load.document.Source
			v.requestProjectPicker(projectLocate)
		case result.audio != nil:
			if v.exportBusy() {
				p.status = "Wait for the current export before importing audio."
			} else {
				v.importedAudio.draft = result.audio
				p.status = ""
			}
		case result.load == nil:
			p.path, p.status = result.path, "Project saved."
			v.exit.baseline = result.saved
		case v.exportBusy():
			p.status = "Wait for the current export before opening a project."
		default:
			v.restoreProject(result.load)
			p.missing = nil
			p.path, p.status = result.path, "Project opened."
		}
	default:
	}
}

func (v *Preview) restoreProject(p *projectLoad) {
	v.replaceSource(p.document.Source, &p.metadata, p.identity)
	video := p.document.Video
	v.crop.applied, v.crop.turns, v.crop.flipH, v.crop.flipV = video.ApplyCrop, video.QuarterTurns, video.FlipH, video.FlipV
	for _, stream := range p.metadata.Streams {
		if stream.Video != nil && !stream.Video.AttachedPicture {
			v.crop.width, v.crop.height = stream.Video.Width, stream.Video.Height
			v.crop.area = fullCrop(v.crop.width, v.crop.height)
			if video.Crop != (domain.VideoCrop{}) {
				v.crop.area = cropRect{video.Crop.Left, video.Crop.Top, video.Crop.Right, video.Crop.Bottom}
			}
			break
		}
	}
	v.project.startPaused = true
	v.segments.list, v.segments.selected = p.segments, p.document.Selected
	v.selection.rangeValue = p.selection
	settings, e := p.document.Export, &v.encoding
	v.cuts.format, e.mode = settings.Container, settings.Mode
	e.profile, e.preset, e.fps = settings.Profile, settings.Preset, settings.FPS
	e.audioOutput = settings.AudioOutput
	e.excludedImportedAudio = make(map[uint64]bool, len(settings.ExcludedImportedAudio))
	for _, track := range settings.ExcludedImportedAudio {
		e.excludedImportedAudio[track] = true
	}
	e.limitSize, e.sizePresetMB = settings.LimitSize, settings.SizePresetMB
	e.customSizeLimit, e.customMaxMB = settings.CustomSizeLimit, settings.CustomMaxMB
	e.customResolution, e.customSize = settings.CustomResolution, settings.CustomSize
	e.audioGeneration = v.Source().Generation
	e.excludedAudio = make(map[int]bool, len(settings.ExcludedAudio))
	for _, index := range settings.ExcludedAudio {
		e.excludedAudio[index] = true
	}
	e.settingsRevision++
}

func (v *Preview) drawProjectMenu() {
	blocked := v.project.task != nil || v.exportBusy()
	imgui.BeginDisabledV(blocked)
	if imgui.MenuItemBool("Open Project…") {
		v.requestProjectPicker(projectOpen)
	}
	imgui.BeginDisabledV(!v.controlsAvailable() || !v.selection.rangeValue.ready())
	if imgui.MenuItemBool("Save Project…") {
		v.requestProjectPicker(projectSave)
	}
	imgui.EndDisabled()
	if v.project.missing != nil && imgui.MenuItemBool("Locate Project Video…") {
		v.project.locatePrompt = true
	}
	imgui.EndDisabled()
}

func (v *Preview) drawLocateMediaDialog() {
	const popupID = "Locate missing media###locate_media_dialog"
	p := &v.project
	if p.missing == nil {
		p.locatePrompt = false
		return
	}
	if p.locatePrompt {
		imgui.OpenPopupStr(popupID)
		p.locatePrompt = false
	}
	if !imgui.IsPopupOpenStr(popupID) {
		return
	}
	v.shortcuts.blocked = true
	s := uiScale()
	prepareModalPopup(460 * s)
	pushModalDialogStyle()
	open := imgui.BeginPopupModalV(popupID, nil, imgui.WindowFlagsAlwaysAutoResize|imgui.WindowFlagsNoSavedSettings)
	popModalDialogStyle()
	if !open {
		return
	}
	defer imgui.EndPopup()

	imgui.TextWrapped("The video referenced by this project could not be found at its saved location.")
	imgui.Dummy(imgui.Vec2{Y: 6 * s})
	pushThemeFont(themeFontMono, 11)
	imgui.TextWrapped(p.missing.load.document.Source)
	popThemeFont()
	if p.status != "" && !strings.HasPrefix(p.status, "Video missing:") {
		imgui.Dummy(imgui.Vec2{Y: 6 * s})
		drawNoticeCard(p.status, themeColWarn)
	}
	imgui.Dummy(imgui.Vec2{Y: 10 * s})
	btnH := 28 * s
	imgui.BeginDisabledV(v.picker != nil || v.wantDialog || p.task != nil || v.exportBusy())
	if accentButton("Locate video…###locate_pick", imgui.Vec2{X: 0, Y: btnH}) {
		imgui.CloseCurrentPopup()
		v.requestProjectPicker(projectLocate)
	}
	imgui.EndDisabled()
	imgui.SameLineV(0, 8*s)
	if imgui.ButtonV("Cancel###locate_cancel", imgui.Vec2{X: 0, Y: btnH}) || imgui.IsKeyPressedBoolV(imgui.KeyEscape, false) {
		imgui.CloseCurrentPopup()
	}
}
