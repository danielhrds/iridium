package desktop

/*
#include "native_windows.h"
*/
import "C"

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/cut"
	"video-editor/internal/domain"
	"video-editor/internal/exportfile"
	"video-editor/internal/exportqueue"
	"video-editor/internal/mediatools"
	"video-editor/internal/reencode"
	"video-editor/internal/videogeometry"
)

type queueRowCache struct {
	name     string
	dir      string
	fullPath string
	config   string
	selectID string
}

type queueControls struct {
	manager            *exportqueue.Manager
	visible            bool
	workSize           imgui.Vec2
	revision, selected uint64
	rows               []exportqueue.Row
	cache              []queueRowCache
	countText          string
	details, error     string
	runningDurID       uint64
	runningDur         float64
}

type queuedExport struct {
	input exportqueue.Input
	trim  *cut.TrimPlan
	join  *cut.JoinPlan
	retry uint64
}

func (v *Preview) ensureQueue() *exportqueue.Manager {
	if v.queue.manager == nil && !v.closing {
		v.queue.manager = exportqueue.New(exportqueue.Options{
			Path:      v.options.QueuePath,
			Tools:     mediatools.Paths{FFmpeg: v.options.FFmpegPath, FFprobe: v.options.FFprobePath},
			Resources: reencode.Resources{BufferedFrames: 128, Threads: min(16, runtime.NumCPU())},
			Wake:      func() { C.host_wake() },
		})
	}
	return v.queue.manager
}

func (v *Preview) queueActive() bool {
	if v.queue.manager == nil {
		return false
	}
	state := v.queue.manager.Snapshot()
	return state.Enabled || state.RunningID != 0
}

func (v *Preview) syncQueueRows(m *exportqueue.Manager, state exportqueue.Snapshot) {
	q := &v.queue
	if state.Revision == q.revision && len(q.cache) == len(q.rows) && q.countText != "" {
		return
	}
	q.rows, q.revision = m.Rows(), state.Revision
	q.countText = fmt.Sprintf("%d / %d", state.Count, exportqueue.MaxJobs)
	q.cache = make([]queueRowCache, len(q.rows))
	for i, row := range q.rows {
		path := row.Destination
		if row.OutputPath != "" {
			path = row.OutputPath
		}
		cfg := ""
		if input, ok := m.CopyInput(row.ID); ok {
			cfg = queueRowConfigSummary(input)
		}
		q.cache[i] = queueRowCache{
			name:     filepath.Base(path),
			dir:      filepath.Dir(path),
			fullPath: path,
			config:   cfg,
			selectID: fmt.Sprintf("##job_row_%d", row.ID),
		}
	}
}

func queueRowConfigSummary(input exportqueue.Input) string {
	settings := input.Request.Settings
	fmtLabel := strings.ToUpper(string(settings.Container))
	switch settings.Mode {
	case domain.StreamCopy:
		return "Lossless · " + fmtLabel
	case domain.Hybrid:
		return "Hybrid · " + fmtLabel + " · " + input.Profile.AudioName()
	default:
		parts := []string{"Precise", fmtLabel, input.Profile.VideoName()}
		if rate := settings.FrameRate; rate != nil && rate.Denominator > 0 {
			parts = append(parts, fmt.Sprintf("%d fps", rate.Numerator/rate.Denominator))
		}
		if !input.Profile.Resolution.Source() {
			parts = append(parts, fmt.Sprintf("%dp", input.Profile.Resolution.Height))
		}
		if settings.MaxBytes != nil {
			parts = append(parts, "≤"+megabytesText(*settings.MaxBytes)+" MB")
		}
		return strings.Join(parts, " · ")
	}
}

func (v *Preview) queueRunningFraction(m *exportqueue.Manager, state exportqueue.Snapshot, rowID uint64) float32 {
	q := &v.queue
	if rowID == 0 || rowID != state.RunningID {
		return 0
	}
	if q.runningDurID != rowID {
		q.runningDurID = rowID
		q.runningDur = 0
		if input, ok := m.CopyInput(rowID); ok {
			for _, clip := range input.Request.Project.Clips {
				if d, err := clip.Range.Duration(); err == nil && d.Ticks > 0 && d.TimeBase.Denominator > 0 {
					q.runningDur += float64(d.Ticks) * float64(d.TimeBase.Numerator) / float64(d.TimeBase.Denominator)
				}
			}
		}
	}
	if q.runningDur > 0 && state.Progress.OutputTime > 0 {
		return max(0, min(1, float32(state.Progress.OutputTime.Seconds()/q.runningDur)))
	}
	return 0
}

func (v *Preview) queueChipProgress() (completed, total int, fraction float32, running bool) {
	q := &v.queue
	if q.manager == nil {
		return 0, 0, 0, false
	}
	state := q.manager.Snapshot()
	if !state.Loaded || state.Count == 0 {
		return 0, 0, 0, false
	}
	v.syncQueueRows(q.manager, state)
	total = len(q.rows)
	if total == 0 {
		return 0, 0, 0, false
	}
	running = state.RunningID != 0
	var accum float32
	for _, row := range q.rows {
		switch row.State {
		case exportqueue.Completed, exportqueue.Skipped:
			completed++
			accum += 1
		case exportqueue.Running:
			accum += v.queueRunningFraction(q.manager, state, row.ID)
		}
	}
	return completed, total, accum / float32(total), running
}

func (v *Preview) requestQueueEncode(all bool) {
	v.encoding.initialize()
	r, err := v.encodeRequest(all)
	if err != nil {
		v.queue.error = err.Error()
		v.queue.visible = true
		return
	}
	v.requestQueueSave(queuedExport{input: exportqueue.Input{Request: r, Profile: v.encoding.profile}})
}

func (v *Preview) requestQueueCopy() {
	v.syncTrim()
	if v.trim.worker == nil {
		return
	}
	s := v.trim.worker.Snapshot()
	if s.Busy || !s.Ready() || s.Adjusted() && !v.trim.accept {
		return
	}
	r, ok := v.cutRequest()
	if !ok {
		return
	}
	if !r.WholeSource && !v.trim.all {
		r.Ranges = r.Ranges[v.trim.selected : v.trim.selected+1]
	}
	source := v.Source()
	duration := selectionTimestamp(*source.Metadata.Duration)
	asset := domain.Asset{ID: "source", Path: source.Path, Duration: &duration}
	for _, stream := range source.Metadata.Streams {
		asset.Streams = append(asset.Streams, domain.Stream{Index: stream.Index, Kind: domain.StreamKind(stream.Type), Codec: stream.Codec, AttachedPicture: stream.Video != nil && stream.Video.AttachedPicture})
	}
	request := domain.ExportRequest{Project: domain.Project{Assets: []domain.Asset{asset}}, VideoStream: r.VideoStream, AudioStreams: r.AudioStreams, Settings: r.Settings}
	ranges := r.Ranges
	if r.WholeSource {
		ranges = []domain.TimeRange{{Start: selectionTimestamp(0), End: duration}}
	}
	for i, span := range ranges {
		request.Project.Clips = append(request.Project.Clips, domain.Clip{ID: fmt.Sprint(i), AssetID: asset.ID, Range: span})
	}
	v.requestQueueSave(queuedExport{input: exportqueue.Input{Request: request, CopyWholeSource: r.WholeSource}, trim: s.Plan, join: s.Join})
}

func (v *Preview) requestQueueSave(export queuedExport) {
	manager := v.ensureQueue()
	if manager == nil {
		return
	}
	v.queue.visible = true
	state := manager.Snapshot()
	if !state.Loaded {
		v.queue.error = "The saved queue is still loading. Try again shortly."
		return
	}
	if state.Count == exportqueue.MaxJobs {
		v.queue.error = "Queue is full. Remove finished jobs first."
		return
	}
	base := filepath.Base(v.Source().Path)
	name := strings.TrimSuffix(base, filepath.Ext(base)) + "-export." + string(export.input.Request.Settings.Container)
	export.input.Request = export.input.Request.Clone()
	if v.beginExportSave(export.input.Request.Settings.Container, name, export.input.Request.Settings.Mode) {
		export.input.Collision = v.picker.video.target.Policy
		v.picker.queue = &export
		v.queue.error = ""
	}
}

func (v *Preview) finishQueuePicker(export *queuedExport, status int, path, diagnostic string) {
	if status == 1 {
		export.input.Destination = path
		var id uint64
		var err error
		if export.retry != 0 {
			target := exportfile.Target{Path: path, Policy: export.input.Collision, Replacement: export.input.Replacement}
			id, err = v.ensureQueue().RetryTo(export.retry, target)
		} else if export.trim != nil || export.join != nil {
			id, err = v.ensureQueue().AddPreparedCopy(export.input, export.trim, export.join)
		} else {
			id, err = v.ensureQueue().Add(export.input)
		}
		if err != nil {
			v.queue.error = err.Error()
		} else {
			v.queue.error = ""
			v.selectQueueJob(id)
		}
	} else if status < 0 {
		v.queue.error = diagnostic
	}
}

func (v *Preview) requestQueueRetryDestination(id uint64) {
	input, ok := v.queue.manager.CopyInput(id)
	if !ok {
		return
	}
	var sources []string
	for _, asset := range input.Request.Project.Assets {
		sources = append(sources, asset.Path)
	}
	for _, audio := range input.Request.ExternalAudio {
		sources = append(sources, audio.Path)
	}
	settings := input.Request.Settings
	if v.beginExportSave(settings.Container, filepath.Base(input.Destination), settings.Mode, sources...) {
		v.picker.queue = &queuedExport{input: input, retry: id}
		v.queue.error = ""
	}
}

func (v *Preview) selectQueueJob(id uint64) {
	v.queue.selected, v.queue.details = id, ""
	input, ok := v.queue.manager.CopyInput(id)
	if !ok {
		return
	}
	var text strings.Builder
	mode := map[domain.ExportMode]string{domain.StreamCopy: "Lossless / Stream Copy", domain.Reencode: "Precise / Re-encode", domain.Hybrid: "Hybrid / Copy video + encode audio"}[input.Request.Settings.Mode]
	fmt.Fprintf(&text, "Destination: %s\nMode: %s · %s\n", input.Destination, mode, strings.ToUpper(string(input.Request.Settings.Container)))
	if input.Collision != "" {
		fmt.Fprintf(&text, "Filename conflicts: %s\n", input.Collision)
	}
	for _, asset := range input.Request.Project.Assets {
		fmt.Fprintf(&text, "Source: %s\n", asset.Path)
	}
	for i, clip := range input.Request.Project.Clips {
		fmt.Fprintf(&text, "Range %d: %s to %s\n", i+1, durationText(clip.Range.Start), durationText(clip.Range.End))
		if len(clip.MutedAudio) > 0 || len(clip.AudioGains) > 0 {
			fmt.Fprintf(&text, "  Muted audio: %v · Gain adjustments: %v\n", clip.MutedAudio, clip.AudioGains)
		}
	}
	fps := "Source"
	if rate := input.Request.Settings.FrameRate; rate != nil {
		fps = fmt.Sprintf("%d/%d", rate.Numerator, rate.Denominator)
	}
	fmt.Fprintf(&text, "FPS: %s\n", fps)
	if input.Request.AudioCount() == 0 {
		text.WriteString("Audio: none\n")
	} else if input.Request.Settings.Audio.Mix {
		text.WriteString("Output audio: mixed\n")
	} else {
		text.WriteString("Output audio: separate streams\n")
	}
	if len(input.Request.AudioStreams) > 0 {
		fmt.Fprintf(&text, "Embedded audio streams: %v\n", input.Request.AudioStreams)
	}
	for _, audio := range input.Request.ExternalAudio {
		fmt.Fprintf(&text, "Audio: %s · %s to %s · timeline %s · gain %d dB · muted %t\n", audio.Path, boundaryTimecode(audio.Start), boundaryTimecode(audio.End), boundaryTimecode(audio.Position), audio.GainDB, audio.Muted)
	}
	if maxB := input.Request.Settings.MaxBytes; maxB != nil {
		fmt.Fprintf(&text, "Maximum: %s MB\n", megabytesText(*maxB))
	}
	if input.Request.Settings.Mode != domain.StreamCopy {
		p := input.Profile
		if input.Request.Settings.Mode == domain.Hybrid {
			text.WriteString("Video copied\n")
		} else {
			fmt.Fprintf(&text, "Video: %s · speed %s\n", p.VideoEncoderLabel(), p.Speed)
			switch {
			case input.Request.Settings.MaxBytes != nil:
				text.WriteString("Rate control: target file size\n")
			case p.RateControl == reencode.AverageBitrate:
				fmt.Fprintf(&text, "Video bitrate: %d kbit/s\n", p.VideoKbps)
			case p.RateControl == reencode.ConstantQP:
				fmt.Fprintf(&text, "Constant QP: %d\n", p.Quantizer)
			default:
				fmt.Fprintf(&text, "Quality (CRF): %d\n", p.CRF)
			}
		}
		if input.Request.AudioCount() > 0 {
			fmt.Fprintf(&text, "Audio: %s · %d kbit/s\n", p.AudioName(), p.AudioKbps)
		}
		if p.Resolution.Source() {
			text.WriteString("Resolution: Source\n")
		} else {
			scale := map[videogeometry.ScaleMode]string{videogeometry.Fit: "Fit", videogeometry.Fill: "Fill", videogeometry.Stretch: "Stretch"}[p.ScaleMode]
			fmt.Fprintf(&text, "Resolution: %d × %d · %s\n", p.Resolution.Width, p.Resolution.Height, scale)
		}
	}
	transform := input.Request.Settings.Video
	if transform.ApplyCrop {
		crop := transform.Crop
		fmt.Fprintf(&text, "Source crop: (%d, %d) to (%d, %d)\n", crop.Left, crop.Top, crop.Right, crop.Bottom)
	}
	if transform.QuarterTurns != 0 {
		fmt.Fprintf(&text, "Rotation: %d°\n", transform.QuarterTurns*90)
	}
	if transform.FlipH {
		text.WriteString("Flip horizontally\n")
	}
	if transform.FlipV {
		text.WriteString("Flip vertically\n")
	}
	v.queue.details = text.String()
}

func (v *Preview) drawQueue() {
	q := &v.queue
	if !q.visible {
		return
	}
	m := v.ensureQueue()
	if m == nil {
		return
	}
	s := uiScale()
	const title = winQueueID
	viewport := imgui.MainViewport()
	work := viewport.WorkSize()
	imgui.SetNextWindowSizeConstraints(imgui.Vec2{}, work)
	if work != q.workSize {
		q.workSize = work
		origin := viewport.WorkPos()
		window := imgui.InternalFindWindowByName(title)
		if window == nil || window.CData == nil {
			center := imgui.Vec2{X: origin.X + work.X/2, Y: origin.Y + work.Y/2}
			imgui.SetNextWindowPosV(center, imgui.CondFirstUseEver, imgui.Vec2{X: .5, Y: .5})
		} else if window.DockId() == 0 {
			position, size := window.Pos(), window.SizeFull()
			bounded := imgui.Vec2{
				X: min(max(position.X, origin.X), origin.X+max(0, work.X-size.X)),
				Y: min(max(position.Y, origin.Y), origin.Y+max(0, work.Y-size.Y)),
			}
			if bounded != position {
				imgui.SetNextWindowPos(bounded)
			}
		}
	}
	imgui.SetNextWindowSizeV(imgui.Vec2{X: min(work.X*0.92, 920*s), Y: min(work.Y*0.85, 520*s)}, imgui.CondFirstUseEver)
	imgui.SetNextWindowBgAlpha(1)
	imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, imgui.Vec2{})
	open := imgui.BeginV(title, &q.visible, imgui.WindowFlagsNoCollapse)
	imgui.PopStyleVar()
	if open {
		state := m.Snapshot()
		if !state.Loaded {
			imgui.SetCursorPos(imgui.Vec2{X: 16 * s, Y: 16 * s})
			imgui.TextDisabled("Loading saved queue…")
		} else {
			v.syncQueueRows(m, state)
			v.drawQueueBody(m, state)
		}
	}
	imgui.End()
}

func (v *Preview) drawQueueBody(m *exportqueue.Manager, state exportqueue.Snapshot) {
	q := &v.queue
	s := uiScale()
	dl := imgui.WindowDrawList()

	// Top toolbar (44 px, #121313 bg + bottom border).
	barH := 44 * s
	barMin, barMax := drawPanelHeaderBar(barH)
	btnH := 26 * s
	btnY := barMin.Y + (barH-btnH)*0.5
	x := barMin.X + 12*s

	// Start (Accent green).
	imgui.SetCursorScreenPos(imgui.Vec2{X: x, Y: btnY})
	pushThemeFont(themeFontUIBold, 12)
	startW := imgui.CalcTextSize("Start").X + 24*s
	popThemeFont()
	imgui.BeginDisabledV(state.Enabled || state.Count == 0 || v.exportBusy() || v.picker != nil || v.wantDialog)
	if accentButton("Start###queue_start", imgui.Vec2{X: startW, Y: btnH}) {
		m.Start()
	}
	imgui.EndDisabled()
	x += startW + 8*s

	// Pause after current.
	imgui.SetCursorScreenPos(imgui.Vec2{X: x, Y: btnY})
	imgui.BeginDisabledV(!state.Enabled)
	pauseLabel := "Pause after current"
	pauseW := imgui.CalcTextSize(pauseLabel).X + 20*s
	if imgui.ButtonV(pauseLabel+"###queue_pause", imgui.Vec2{X: pauseW, Y: btnH}) {
		m.Pause()
	}
	imgui.EndDisabled()
	x += pauseW + 8*s

	// Clear finished.
	imgui.SetCursorScreenPos(imgui.Vec2{X: x, Y: btnY})
	clearLabel := "Clear finished"
	clearW := imgui.CalcTextSize(clearLabel).X + 20*s
	if imgui.ButtonV(clearLabel+"###queue_clear", imgui.Vec2{X: clearW, Y: btnH}) {
		m.ClearFinished()
	}

	// Right-aligned counter & state badge.
	statusLabel := "Idle"
	statusCol := themeColTextFaint
	if state.RunningID != 0 {
		statusLabel = "Running"
		statusCol = themeColAccent
	} else if state.Enabled {
		statusLabel = "Starting"
		statusCol = themeColAccent
	}
	pushThemeFont(themeFontMono, 11)
	cntSz := imgui.CalcTextSize(q.countText)
	popThemeFont()
	pushThemeFont(themeFontSmall, 11)
	stSz := imgui.CalcTextSize(statusLabel)
	popThemeFont()
	rightEdge := barMax.X - 14*s
	if rightEdge-(cntSz.X+stSz.X+28*s) > x+clearW+8*s {
		cx := rightEdge - cntSz.X
		pushThemeFont(themeFontMono, 11)
		dl.AddTextVec2(imgui.Vec2{X: cx, Y: barMin.Y + (barH-cntSz.Y)*0.5}, themeU32(themeColTextMuted, 1), q.countText)
		popThemeFont()
		sx := cx - 14*s - stSz.X
		pushThemeFont(themeFontSmall, 11)
		dl.AddTextVec2(imgui.Vec2{X: sx, Y: barMin.Y + (barH-stSz.Y)*0.5}, themeU32(themeColTextMuted, 1), statusLabel)
		popThemeFont()
		drawStatusDot(dl, sx-8*s, barMin.Y+barH*0.5, 3.5*s, themeU32(statusCol, 1))
	}

	// Split remaining height: Table on top, Details panel on bottom.
	imgui.SetCursorScreenPos(imgui.Vec2{X: barMin.X, Y: barMax.Y})
	avail := imgui.ContentRegionAvail()
	detailsH := min(168*s, max(96*s, avail.Y*0.32))
	if avail.Y < 220*s {
		detailsH = max(60*s, avail.Y*0.38)
	}
	tableH := max(64*s, avail.Y-detailsH)

	// Jobs table area.
	imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, imgui.Vec2{X: 12 * s, Y: 8 * s})
	imgui.PushStyleColorVec4(imgui.ColChildBg, themeVec4(themeColBg, 1))
	if imgui.BeginChildStrV("##queue_table_wrap", imgui.Vec2{X: avail.X, Y: tableH}, imgui.ChildFlagsAlwaysUseWindowPadding, 0) {
		if len(q.rows) == 0 {
			imgui.Dummy(imgui.Vec2{Y: 16 * s})
			imgui.TextDisabled("Export queue is empty. Use Export -> Add to queue to batch jobs.")
			imgui.TextDisabled("Jobs run one at a time and resume only when you click Start.")
		} else {
			v.drawQueueTable(m, state)
		}
	}
	imgui.EndChild()
	imgui.PopStyleColor()
	imgui.PopStyleVar()

	// Details panel (darker #0E0F0F surface).
	detMin := imgui.Vec2{X: barMin.X, Y: barMax.Y + tableH}
	dl.AddLine(detMin, imgui.Vec2{X: detMin.X + avail.X, Y: detMin.Y}, themeU32(themeColLine, 1))
	imgui.SetCursorScreenPos(imgui.Vec2{X: detMin.X, Y: detMin.Y + 1})
	imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, imgui.Vec2{X: 14 * s, Y: 10 * s})
	imgui.PushStyleColorVec4(imgui.ColChildBg, themeVec4(themeColSurfaceDark, 1))
	if imgui.BeginChildStrV("##queue_details_panel", imgui.Vec2{X: avail.X, Y: max(1, detailsH-1)}, imgui.ChildFlagsAlwaysUseWindowPadding, 0) {
		v.drawQueueDetailsPanel(state)
	}
	imgui.EndChild()
	imgui.PopStyleColor()
	imgui.PopStyleVar()
}

func (v *Preview) drawQueueTable(m *exportqueue.Manager, state exportqueue.Snapshot) {
	q := &v.queue
	s := uiScale()
	flags := imgui.TableFlagsBordersInnerH | imgui.TableFlagsRowBg | imgui.TableFlagsSizingStretchProp | imgui.TableFlagsScrollY
	imgui.PushStyleVarVec2(imgui.StyleVarCellPadding, imgui.Vec2{X: 8 * s, Y: 6 * s})
	if imgui.BeginTableV("##queue_jobs_table", 4, flags, imgui.Vec2{X: 0, Y: 0}, 0) {
		imgui.TableSetupScrollFreeze(0, 1)
		imgui.TableSetupColumnV("Item", imgui.TableColumnFlagsWidthStretch, 2.2, 0)
		imgui.TableSetupColumnV("Config", imgui.TableColumnFlagsWidthStretch, 1.6, 0)
		imgui.TableSetupColumnV("Status", imgui.TableColumnFlagsWidthFixed, 130*s, 0)
		imgui.TableSetupColumnV("Action", imgui.TableColumnFlagsWidthFixed, 232*s, 0)
		imgui.TableHeadersRow()

		for i, row := range q.rows {
			rc := q.cache[i]
			selected := q.selected == row.ID
			imgui.TableNextRowV(0, 38*s)
			imgui.PushIDInt(int32(row.ID))

			// Column 1: Item (name + mono destination dir).
			imgui.TableNextColumn()
			cellPos := imgui.CursorScreenPos()
			if imgui.SelectableBoolV(rc.selectID, selected, imgui.SelectableFlagsSpanAllColumns|imgui.SelectableFlagsAllowOverlap, imgui.Vec2{X: 0, Y: 32 * s}) {
				v.selectQueueJob(row.ID)
			}
			if imgui.IsItemHovered() && rc.fullPath != "" {
				imgui.SetTooltip(rc.fullPath)
			}
			dl := imgui.WindowDrawList()
			colW := imgui.ColumnWidth()
			dl.PushClipRectV(cellPos, imgui.Vec2{X: cellPos.X + max(20*s, colW-4*s), Y: cellPos.Y + 34*s}, true)
			pushThemeFont(themeFontUIBold, 12)
			dl.AddTextVec2(imgui.Vec2{X: cellPos.X + 2*s, Y: cellPos.Y + 1*s}, themeU32(themeColText, 1), rc.name)
			popThemeFont()
			pushThemeFont(themeFontMono, 10)
			dl.AddTextVec2(imgui.Vec2{X: cellPos.X + 2*s, Y: cellPos.Y + 18*s}, themeU32(themeColTextDim, 1), rc.dir)
			popThemeFont()
			dl.PopClipRect()

			// Column 2: Config summary.
			imgui.TableNextColumn()
			pushThemeFont(themeFontSmall, 11)
			imgui.PushStyleColorVec4(imgui.ColText, themeVec4(themeColTextMuted, 1))
			imgui.TextUnformatted(rc.config)
			imgui.PopStyleColor()
			popThemeFont()

			// Column 3: Status (8 px dot + label + optional progress bar).
			imgui.TableNextColumn()
			dotCol, statusText := queueStatusAppearance(row, state)
			sp := imgui.CursorScreenPos()
			drawStatusDot(imgui.WindowDrawList(), sp.X+5*s, sp.Y+imgui.TextLineHeight()*0.5+1*s, 4*s, themeU32(dotCol, 1))
			imgui.SetCursorScreenPos(imgui.Vec2{X: sp.X + 15*s, Y: sp.Y})
			imgui.TextUnformatted(statusText)
			if row.State == exportqueue.Running && row.ID == state.RunningID {
				frac := v.queueRunningFraction(m, state, row.ID)
				drawThemedProgressBar(frac, 4*s, "")
			}

			// Column 4: Per-row actions.
			imgui.TableNextColumn()
			v.drawQueueRowActions(m, state, row, rc)

			imgui.PopID()
		}
		imgui.EndTable()
	}
	imgui.PopStyleVar()
}

func queueStatusAppearance(row exportqueue.Row, state exportqueue.Snapshot) (uint32, string) {
	switch row.State {
	case exportqueue.Completed:
		return themeColAccent, "Completed"
	case exportqueue.Running:
		if row.ID == state.RunningID && state.Cancelling {
			return themeColWarn, "Cancelling…"
		}
		return themeColAccent, "Exporting"
	case exportqueue.Failed:
		return themeColDanger, "Failed"
	case exportqueue.Cancelled:
		return themeColWarn, "Cancelled"
	case exportqueue.Skipped:
		return themeColWarn, "Skipped"
	default:
		return themeColTextFaint, "Queued"
	}
}

func (v *Preview) drawQueueRowActions(m *exportqueue.Manager, state exportqueue.Snapshot, row exportqueue.Row, rc queueRowCache) {
	s := uiScale()
	switch row.State {
	case exportqueue.Completed:
		if imgui.SmallButton("Open folder###open") {
			openPathInExplorer(rc.fullPath)
		}
		imgui.SameLineV(0, 4*s)
		if imgui.SmallButton("Remove###rm") {
			m.Remove(row.ID)
			if v.queue.selected == row.ID {
				v.queue.selected, v.queue.details = 0, ""
			}
		}
	case exportqueue.Running:
		imgui.BeginDisabledV(row.ID == state.RunningID && state.Cancelling)
		if imgui.SmallButton("Cancel###cancel") {
			v.cancelQueueJob(row.ID)
		}
		imgui.EndDisabled()
	case exportqueue.Pending:
		if imgui.SmallButton("Up###up") {
			m.Move(row.ID, -1)
		}
		imgui.SameLineV(0, 3*s)
		if imgui.SmallButton("Dn###dn") {
			m.Move(row.ID, 1)
		}
		imgui.SameLineV(0, 4*s)
		if imgui.SmallButton("Cancel###cancel") {
			v.cancelQueueJob(row.ID)
		}
		imgui.SameLineV(0, 4*s)
		if imgui.SmallButton("Remove###rm") {
			m.Remove(row.ID)
			if v.queue.selected == row.ID {
				v.queue.selected, v.queue.details = 0, ""
			}
		}
	case exportqueue.Failed, exportqueue.Cancelled:
		if imgui.SmallButton("Retry###retry") {
			v.retryQueueJob(row.ID)
		}
		imgui.SameLineV(0, 4*s)
		imgui.BeginDisabledV(v.picker != nil || v.wantDialog || v.destination.conflict != nil)
		if imgui.SmallButton("Other dest###dest") {
			v.requestQueueRetryDestination(row.ID)
		}
		imgui.EndDisabled()
		imgui.SameLineV(0, 4*s)
		if imgui.SmallButton("Remove###rm") {
			m.Remove(row.ID)
			if v.queue.selected == row.ID {
				v.queue.selected, v.queue.details = 0, ""
			}
		}
	case exportqueue.Skipped:
		imgui.BeginDisabledV(v.picker != nil || v.wantDialog || v.destination.conflict != nil)
		if imgui.SmallButton("Other dest###dest") {
			v.requestQueueRetryDestination(row.ID)
		}
		imgui.EndDisabled()
		imgui.SameLineV(0, 4*s)
		if imgui.SmallButton("Remove###rm") {
			m.Remove(row.ID)
			if v.queue.selected == row.ID {
				v.queue.selected, v.queue.details = 0, ""
			}
		}
	}
}

func (v *Preview) drawQueueDetailsPanel(state exportqueue.Snapshot) {
	q := &v.queue
	s := uiScale()
	drawSectionLabel("DETAILS")
	if state.RunningID != 0 {
		imgui.SameLineV(0, 12*s)
		pushThemeFont(themeFontMono, 11)
		imgui.PushStyleColorVec4(imgui.ColText, themeVec4(themeColTextMuted, 1))
		imgui.TextUnformatted(fmt.Sprintf("Job #%d: %s · %s", state.RunningID, state.Progress.Stage, boundaryTimecode(state.Progress.OutputTime)))
		imgui.PopStyleColor()
		popThemeFont()
	}
	imgui.Dummy(imgui.Vec2{Y: 4 * s})

	if state.StorageError != "" {
		drawNoticeCard(state.StorageError, themeColDanger)
		imgui.Dummy(imgui.Vec2{Y: 4 * s})
	}
	if q.error != "" {
		drawNoticeCard(q.error, themeColDanger)
		imgui.Dummy(imgui.Vec2{Y: 4 * s})
	}

	var selected exportqueue.Row
	for _, row := range q.rows {
		if row.ID == q.selected {
			selected = row
			break
		}
	}
	if selected.ID == 0 {
		q.details = "Select a job above to inspect its captured settings and status."
		imgui.TextDisabled(q.details)
		return
	}
	if selected.OutputPath != "" {
		drawNoticeCard("Saved to: "+selected.OutputPath, themeColAccent)
		imgui.Dummy(imgui.Vec2{Y: 4 * s})
	}
	if selected.Error != "" {
		drawNoticeCard(selected.Error, themeColDanger)
		imgui.Dummy(imgui.Vec2{Y: 4 * s})
	}
	pushThemeFont(themeFontMono, 11)
	imgui.PushStyleColorVec4(imgui.ColText, themeVec4(themeColTextMuted, 1))
	imgui.TextWrapped(q.details)
	imgui.PopStyleColor()
	popThemeFont()
}

func (v *Preview) cancelQueueJob(id uint64) {
	if v.queue.manager.Cancel(id) {
		v.queue.error = ""
	}
}

// retryQueueJob adds a new attempt for id and selects it.
func (v *Preview) retryQueueJob(id uint64) {
	retry, err := v.queue.manager.Retry(id)
	if err != nil {
		v.queue.error = err.Error()
		return
	}
	v.queue.error = ""
	v.selectQueueJob(retry)
}
