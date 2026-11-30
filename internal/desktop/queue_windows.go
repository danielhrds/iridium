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

type queueControls struct {
	manager            *exportqueue.Manager
	visible            bool
	workSize           imgui.Vec2
	revision, selected uint64
	rows               []exportqueue.Row
	labels             []string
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

func (v *Preview) queueChipProgress() (completed, total int, fraction float32, running bool) {
	q := &v.queue
	if q.manager == nil {
		return 0, 0, 0, false
	}
	state := q.manager.Snapshot()
	if !state.Loaded || state.Count == 0 {
		return 0, 0, 0, false
	}
	if state.Revision != q.revision {
		q.rows, q.revision = q.manager.Rows(), state.Revision
		q.labels = nil
	}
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
			if row.ID == state.RunningID {
				if q.runningDurID != row.ID {
					q.runningDurID = row.ID
					q.runningDur = 0
					if input, ok := q.manager.CopyInput(row.ID); ok {
						for _, clip := range input.Request.Project.Clips {
							if d, err := clip.Range.Duration(); err == nil && d.Ticks > 0 && d.TimeBase.Denominator > 0 {
								q.runningDur += float64(d.Ticks) * float64(d.TimeBase.Numerator) / float64(d.TimeBase.Denominator)
							}
						}
					}
				}
				if q.runningDur > 0 && state.Progress.OutputTime > 0 {
					accum += max(0, min(1, float32(state.Progress.OutputTime.Seconds()/q.runningDur)))
				}
			}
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
	if max := input.Request.Settings.MaxBytes; max != nil {
		fmt.Fprintf(&text, "Maximum: %s MB\n", megabytesText(*max))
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
	imgui.SetNextWindowSizeV(imgui.Vec2{X: imgui.FrameHeight() * 42, Y: imgui.FrameHeight() * 30}, imgui.CondFirstUseEver)
	imgui.SetNextWindowBgAlpha(1)
	if imgui.BeginV(title, &q.visible, 0) {
		state := m.Snapshot()
		if !state.Loaded {
			imgui.TextUnformatted("Loading saved queue...")
		} else {
			if state.Revision != q.revision || len(q.labels) != len(q.rows) {
				q.rows, q.revision = m.Rows(), state.Revision
				q.labels = make([]string, len(q.rows))
				for i, row := range q.rows {
					label := string(row.State)
					if row.ID == state.RunningID && state.Cancelling {
						label = "cancelling"
					}
					path := row.Destination
					if row.OutputPath != "" {
						path = row.OutputPath
					}
					q.labels[i] = fmt.Sprintf("#%d · %s · %s###job%d", row.ID, label, filepath.Base(path), row.ID)
				}
			}
			imgui.BeginDisabledV(state.Enabled || state.Count == 0 || v.exportBusy() || v.picker != nil || v.wantDialog)
			if imgui.Button("Start queue") {
				m.Start()
			}
			imgui.EndDisabled()
			imgui.SameLine()
			imgui.BeginDisabledV(!state.Enabled)
			if imgui.Button("Pause after current") {
				m.Pause()
			}
			imgui.EndDisabled()
			imgui.SameLine()
			if imgui.Button("Clear finished") {
				m.ClearFinished()
			}
			imgui.TextUnformatted(fmt.Sprintf("%d / %d jobs · one export at a time", state.Count, exportqueue.MaxJobs))
			if !state.Enabled && state.RunningID == 0 {
				imgui.TextDisabled("Stopped. Saved jobs resume only when you start the queue.")
			}
			if state.RunningID != 0 {
				imgui.TextUnformatted(fmt.Sprintf("Job %d: %s · %s", state.RunningID, state.Progress.Stage, boundaryTimecode(state.Progress.OutputTime)))
			}
			if imgui.BeginChildStrV("##queue jobs", imgui.Vec2{Y: imgui.TextLineHeightWithSpacing() * 7}, imgui.ChildFlagsBorders, 0) {
				for i, row := range q.rows {
					if imgui.SelectableBoolV(q.labels[i], q.selected == row.ID, 0, imgui.Vec2{}) {
						v.selectQueueJob(row.ID)
					}
				}
			}
			imgui.EndChild()
			selected := exportqueue.Row{}
			for _, row := range q.rows {
				if row.ID == q.selected {
					selected = row
					break
				}
			}
			imgui.BeginDisabledV(selected.ID == 0 || selected.State != exportqueue.Pending)
			if imgui.Button("Up") {
				m.Move(selected.ID, -1)
			}
			imgui.SameLine()
			if imgui.Button("Down") {
				m.Move(selected.ID, 1)
			}
			imgui.EndDisabled()
			imgui.SameLine()
			imgui.BeginDisabledV(selected.ID == 0 || selected.State == exportqueue.Running)
			if imgui.Button("Remove") {
				m.Remove(selected.ID)
				q.selected, q.details = 0, ""
			}
			imgui.EndDisabled()
			imgui.BeginDisabledV(selected.State != exportqueue.Pending && selected.State != exportqueue.Running || selected.ID == state.RunningID && state.Cancelling)
			if imgui.Button("Cancel job") {
				v.cancelQueueJob(selected.ID)
			}
			imgui.EndDisabled()
			imgui.SameLine()
			imgui.BeginDisabledV(selected.State != exportqueue.Failed && selected.State != exportqueue.Cancelled)
			if imgui.Button("Retry job") {
				v.retryQueueJob(selected.ID)
			}
			imgui.EndDisabled()
			imgui.TextDisabled("Retry adds a new attempt at the end with the same settings and destination.")
			if selected.State == exportqueue.Failed || selected.State == exportqueue.Cancelled {
				imgui.BeginDisabledV(v.picker != nil || v.wantDialog || v.destination.conflict != nil)
				if imgui.Button("Retry with another destination...") {
					v.requestQueueRetryDestination(selected.ID)
				}
				imgui.EndDisabled()
			}
			if selected.OutputPath != "" {
				imgui.TextWrapped("Saved to: " + selected.OutputPath)
			}
			if selected.Error != "" {
				imgui.TextWrapped(selected.Error)
			}
			if state.StorageError != "" {
				imgui.TextWrapped(state.StorageError)
			}
			if q.error != "" {
				imgui.TextWrapped(q.error)
			}
			if selected.ID == 0 {
				q.details = "Select a job to inspect its captured settings."
			}
			if imgui.BeginChildStrV("##queue settings", imgui.Vec2{}, 0, 0) {
				imgui.TextWrapped(q.details)
			}
			imgui.EndChild()
		}
	}
	imgui.End()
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
