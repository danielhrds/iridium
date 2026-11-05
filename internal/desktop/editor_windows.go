package desktop

import (
	"path/filepath"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/domain"
	"video-editor/internal/preferences"
)

type editorLayout struct {
	initialized, rebuild, compact bool
	showInspector, focusInspector bool
	requestedTab                  int
}

func (v *Preview) DrawEditor() {
	l := &v.layout
	previousAppearance := v.appearance
	viewport := imgui.MainViewport()
	compact := viewport.WorkSize().X < imgui.FrameHeight()*34
	if !l.initialized || compact != l.compact {
		if !l.initialized {
			l.requestedTab = -1
			if v.importError != "" {
				l.requestedTab, l.focusInspector = 1, true
			} else if v.options.StartupProfile != "" {
				l.requestedTab, l.focusInspector = 2, true
			}
		}
		l.initialized, l.rebuild, l.compact = true, true, compact
		l.showInspector = l.focusInspector || v.preferredInspectorVisible()
	}
	v.syncTimeline()
	v.drawEditorMenu()
	v.drawShortcutDialog()
	v.drawSendToDialog()
	v.drawDestinationVerification()
	v.drawDestinationConflict()
	v.drawImportAudioDialog()
	flags := imgui.WindowFlagsNoDecoration | imgui.WindowFlagsNoDocking | imgui.WindowFlagsNoSavedSettings
	if imgui.InternalBeginViewportSideBar("##editor toolbar", viewport, imgui.DirUp, imgui.FrameHeightWithSpacing()+imgui.CurrentStyle().WindowPadding().Y*2, flags) {
		if imgui.Button("Open") {
			v.RequestOpen()
		}
		imgui.SameLine()
		imgui.BeginDisabledV(!v.segments.list.CanUndo() || !v.controlsAvailable())
		if imgui.Button("Undo") {
			v.undoSegments(false)
		}
		imgui.EndDisabled()
		imgui.SameLine()
		imgui.BeginDisabledV(!v.segments.list.CanRedo() || !v.controlsAvailable())
		if imgui.Button("Redo") {
			v.undoSegments(true)
		}
		imgui.EndDisabled()
		imgui.SameLine()
		if imgui.Button("Queue") {
			v.queue.visible = true
			v.ensureQueue()
		}
		if compact {
			imgui.SameLine()
			if imgui.Button("Properties") {
				l.showInspector, l.focusInspector = true, true
			}
		}
		imgui.SameLine()
		width := imgui.CalcTextSize("Export").X + imgui.CurrentStyle().FramePadding().X*2
		imgui.SetCursorPosX(max(imgui.CursorPosX(), imgui.CursorPosX()+imgui.ContentRegionAvail().X-width))
		if imgui.ButtonV("Export", imgui.Vec2{X: width}) {
			l.showInspector, l.focusInspector, l.requestedTab = true, true, 2
		}
	}
	imgui.End()
	dock := imgui.DockSpaceOverViewport()
	if l.rebuild {
		imgui.InternalDockBuilderRemoveNode(dock)
		imgui.InternalDockBuilderAddNodeV(dock, imgui.DockNodeFlags(imgui.DockNodeFlagsDockSpace))
		imgui.InternalDockBuilderSetNodePos(dock, viewport.WorkPos())
		imgui.InternalDockBuilderSetNodeSize(dock, viewport.WorkSize())
		workspace := dock
		if !compact {
			var inspector imgui.ID
			imgui.InternalDockBuilderSplitNode(dock, imgui.DirRight, .32, &inspector, &workspace)
			imgui.InternalDockBuilderDockWindow("Properties", inspector)
		}
		var preview, timeline imgui.ID
		imgui.InternalDockBuilderSplitNode(workspace, imgui.DirDown, .4, &timeline, &preview)
		imgui.InternalDockBuilderDockWindow("Preview", preview)
		imgui.InternalDockBuilderDockWindow("Timeline", timeline)
		imgui.InternalDockBuilderFinish(dock)
		l.rebuild = false
	}
	previewDrawn := false
	if v.appearance.ShowPreview {
		if imgui.BeginV("Preview", &v.appearance.ShowPreview, imgui.WindowFlagsNoScrollbar|imgui.WindowFlagsNoScrollWithMouse) {
			v.drawFrameExportControls()
			v.drawCropControls()
			reserve := imgui.FrameHeightWithSpacing() + imgui.TextLineHeightWithSpacing()*2
			if imgui.BeginChildStrV("##video image", imgui.Vec2{Y: max(1, imgui.ContentRegionAvail().Y-reserve)}, 0, imgui.WindowFlagsNoScrollbar|imgui.WindowFlagsNoScrollWithMouse) {
				v.Draw()
				previewDrawn = true
			}
			imgui.EndChild()
			v.drawEditorTransport()
		}
		imgui.End()
	}
	if !previewDrawn {
		v.crop.drag = cropGesture{}
	}
	timelineDrawn := false
	if v.appearance.ShowTimeline {
		if imgui.BeginV("Timeline", &v.appearance.ShowTimeline, imgui.WindowFlagsNoScrollWithMouse) {
			v.DrawTimeline()
			timelineDrawn = true
		}
		imgui.End()
	}
	if !timelineDrawn {
		v.importedAudio.gesture = importedAudioGesture{}
		if v.timeline.dragging {
			v.finishTimelineScrub(v.seekTarget, -1)
		}
		v.thumbnails.hide()
		v.waveforms.hide()
		v.timeline.focused = false
		v.timeline.cancelEditGesture()
	}
	if l.showInspector {
		windowFlags := imgui.WindowFlagsNoScrollbar
		if compact {
			windowFlags |= imgui.WindowFlagsNoDocking
			imgui.SetNextWindowSizeV(imgui.Vec2{X: min(viewport.WorkSize().X, imgui.FrameHeight()*23), Y: viewport.WorkSize().Y * .85}, imgui.CondAppearing)
			imgui.SetNextWindowPosV(imgui.Vec2{X: viewport.WorkPos().X + viewport.WorkSize().X/2, Y: viewport.WorkPos().Y + viewport.WorkSize().Y/2}, imgui.CondAppearing, imgui.Vec2{X: .5, Y: .5})
		}
		if l.focusInspector {
			imgui.SetNextWindowFocus()
			l.focusInspector = false
		}
		if imgui.BeginV("Properties", &l.showInspector, windowFlags) {
			v.drawInspector()
		}
		imgui.End()
		if !l.showInspector {
			v.appearance.Properties = preferences.PropertiesHidden
		}
	}
	if v.queue.visible {
		v.drawQueue()
		if !v.queue.visible {
			v.appearance.ShowQueue = false
		}
	}
	if v.appearance != previousAppearance {
		v.rememberAppearance()
	}
	v.HandleTransportShortcuts()
	v.handleTimelineShortcuts()
}

func (v *Preview) drawEditorMenu() {
	if !imgui.BeginMainMenuBar() {
		return
	}
	defer imgui.EndMainMenuBar()
	if imgui.BeginMenu("File") {
		if imgui.MenuItemBool("Open Video…") {
			v.RequestOpen()
		}
		imgui.BeginDisabledV(!v.controlsAvailable() || !v.selection.rangeValue.ready() || v.project.task != nil || v.exportBusy() || len(v.importedAudio.tracks) == domain.MaxImportedAudio || len(v.importedAudio.clips) == domain.MaxImportedAudioClips)
		if imgui.MenuItemBool("Import Audio…") {
			v.requestProjectPicker(projectImportAudio)
		}
		imgui.EndDisabled()
		v.drawProjectMenu()
		imgui.EndMenu()
	}
	v.drawViewMenu()
	v.drawPreferencesMenu()
	if path := v.Source().Path; path != "" {
		imgui.SameLine()
		imgui.TextDisabled(filepath.Base(path))
	}
	if status := v.project.status; status != "" {
		imgui.SameLine()
		if len(status) > 80 {
			imgui.TextDisabled("Project status")
			if imgui.BeginItemTooltip() {
				imgui.TextUnformatted(status)
				imgui.EndTooltip()
			}
		} else {
			imgui.TextUnformatted(status)
		}
	}
}

func (v *Preview) drawInspector() {
	if !imgui.BeginTabBar("##inspector tabs") {
		return
	}
	defer imgui.EndTabBar()
	for index, label := range [...]string{"Selection", "Source", "Export", "Video"} {
		flags := imgui.TabItemFlags(0)
		if v.layout.requestedTab == index {
			flags = imgui.TabItemFlagsSetSelected
		}
		if imgui.BeginTabItemV(label, nil, flags) {
			if imgui.BeginChildStrV("##inspector content", imgui.Vec2{}, 0, 0) {
				switch index {
				case 0:
					imgui.TextUnformatted("Original source In / Out")
					v.drawSelection(true)
					imgui.Separator()
					v.DrawSegments()
				case 1:
					v.DrawSource()
				case 2:
					v.DrawCutAnalysis()
				case 3:
					v.drawVideoTransforms()
				}
			}
			imgui.EndChild()
			imgui.EndTabItem()
		}
	}
	v.layout.requestedTab = -1
}

func (v *Preview) undoSegments(redo bool) {
	revision := v.segments.list.Revision()
	audioRevision := v.segments.list.AudioRevision()
	changed := v.segments.list.Undo
	if redo {
		changed = v.segments.list.Redo
	}
	if changed() {
		v.syncTimeline()
		if audioRevision != v.segments.list.AudioRevision() {
			v.audioEditChanged()
		}
		if revision == v.segments.list.Revision() {
			return
		}
		v.segments.selected = min(max(0, v.segments.selected), v.segments.list.Len()-1)
		v.loadSegment(v.segments.selected)
		if v.segments.selected >= 0 {
			v.followSelectionEdge(selectionIn)
		}
	}
}

func (v *Preview) drawEditorTransport() {
	available := v.controlsAvailable()
	focused := windowFocused() && v.picker == nil && !v.wantDialog
	button, playWidth := imgui.FrameHeight()*1.6, imgui.FrameHeight()*3.2
	width := button*4 + playWidth + imgui.CurrentStyle().ItemSpacing().X*4
	imgui.SetCursorPosX(imgui.CursorPosX() + max(0, (imgui.ContentRegionAvail().X-width)/2))
	imgui.BeginDisabledV(!available || !focused)
	if imgui.ButtonV("|<", imgui.Vec2{X: button}) {
		v.seekResume = false
		v.seekTimeline(0)
	}
	imgui.SameLine()
	if imgui.ButtonV("<", imgui.Vec2{X: button}) {
		v.stepEditor(-1)
	}
	imgui.SameLine()
	label := "Play"
	if available && v.timelinePlaying() {
		label = "Pause"
	}
	if imgui.ButtonV(label+"###playback", imgui.Vec2{X: playWidth}) {
		v.toggleEditorPlayback()
	}
	imgui.SameLine()
	if imgui.ButtonV(">", imgui.Vec2{X: button}) {
		v.stepEditor(1)
	}
	imgui.SameLine()
	if imgui.ButtonV(">|", imgui.Vec2{X: button}) {
		v.seekResume = false
		v.seekTimeline(v.timelineDuration())
	}
	imgui.EndDisabled()
	position, onTimeline := v.editorTimelinePosition()
	hasPosition := available && (v.state.HasPosition || v.seekFinish != 0 || v.scrubbing)
	imgui.TextUnformatted("Timeline " + timecode(position, hasPosition && onTimeline) + " / " + timecode(v.timelineDuration(), available && v.timelineDuration() > 0))
	sourceTime := "Source " + timecode(v.cursorPosition(), hasPosition && !v.inAudioTail())
	sameLineIfFits(sourceTime)
	imgui.TextUnformatted(sourceTime)
	if available && v.state.ControlError != "" {
		imgui.TextWrapped(v.state.ControlError)
	}
}

func sameLineIfFits(label string) {
	style := imgui.CurrentStyle()
	right := imgui.CursorScreenPos().X + imgui.ContentRegionAvail().X
	if imgui.ItemRectMax().X+style.ItemSpacing().X+imgui.CalcTextSize(label).X+style.FramePadding().X*2 <= right {
		imgui.SameLine()
	}
}
