package desktop

/*
#include "native_windows.h"
*/
import "C"

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/exportfile"
	"video-editor/internal/mediatools"
	"video-editor/internal/reencode"
)

var errSelectedRangeDraft = errors.New("Correct or confirm the In/Out timecodes before exporting the selected range.")

type encodeControls struct {
	mode                               domain.ExportMode
	profile                            reencode.Profile
	preset                             int
	fps                                int64
	limitSize                          bool
	sizePresetMB                       int
	customSizeLimit                    bool
	customMaxMB                        string
	customResolution                   bool
	customSize                         [2]int32
	excludedAudio                      map[int]bool
	excludedImportedAudio              map[uint64]bool
	audioOutput                        domain.AudioOutput
	audioGeneration                    uint64
	settingsRevision, preparedSettings uint64
	source, segments                   uint64
	selected                           int
	all                                bool
	wholeVideo                         bool
	format                             domain.Container
	worker                             *reencode.Worker
	activityVisible                    bool
	lastError                          string
	error                              string
}

func (e *encodeControls) initialize() {
	if e.profile.Name != "" {
		return
	}
	e.profile = reencode.BuiltinProfiles()[1]
	e.preset = 1
	e.customSize = [2]int32{1920, 1080}
	e.sizePresetMB, e.customMaxMB = 50, "50"
}

func (e *encodeControls) selectEncoder(name string) {
	wasHardware := e.profile.Hardware()
	e.profile.VideoEncoder = name
	if e.profile.Hardware() {
		if !wasHardware {
			e.profile.Speed = "balanced"
			e.profile.RateControl = reencode.AverageBitrate
		}
		if e.profile.VideoKbps == 0 {
			e.profile.VideoKbps = 6000
		}
		e.profile.Quantizer = 23
		if e.profile.MaximumQuantizer() == 255 {
			e.profile.Quantizer = 128
		}
	} else if wasHardware {
		e.profile.Speed = "medium"
		if e.profile.RateControl == reencode.ConstantQP {
			e.profile.RateControl = reencode.Quality
		}
	}
	e.preset, e.profile.Name = -1, "Custom"
}

// setRateControl selects a maximum file size, an average bitrate or the encoder's quality mode.
func (e *encodeControls) setRateControl(limitSize bool, control reencode.RateControl) {
	e.limitSize = limitSize
	if limitSize {
		return
	}
	if control == reencode.AverageBitrate {
		e.profile.RateControl = reencode.AverageBitrate
		if e.profile.VideoKbps == 0 {
			e.profile.VideoKbps = 6000
		}
		return
	}
	e.profile.RateControl = reencode.Quality
	if e.profile.Hardware() {
		e.profile.RateControl = reencode.ConstantQP
	}
}

func (v *Preview) exportBusy() bool {
	return v.frame.pending || v.frame.task != nil || v.trim.worker != nil && v.trim.worker.Snapshot().Busy || v.encoding.worker != nil && v.encoding.worker.Snapshot().Busy
}

func (v *Preview) setExportMode(mode domain.ExportMode) {
	if v.exportBusy() || v.picker != nil || v.encoding.mode == mode {
		return
	}
	v.resetTrim()
	v.resetCutAnalysis()
	v.resetEncode()
	v.encoding.mode = mode
	v.rememberExportPreferences()
}

func (v *Preview) resetEncode() {
	if v.encoding.worker != nil {
		v.encoding.worker.Cancel()
	}
	v.encoding.error = ""
	if v.picker != nil && v.picker.save && v.picker.queue == nil && v.picker.saveMode != domain.StreamCopy {
		v.cancelPicker()
	}
}

func (v *Preview) encodeSettingsChanged() {
	v.encoding.settingsRevision++
	if v.encoding.worker == nil || !v.encoding.worker.Snapshot().Exporting {
		v.resetEncode()
	}
}

func (v *Preview) syncEncode() {
	e := &v.encoding
	if e.worker == nil {
		return
	}
	s := e.worker.Snapshot()
	if s.Exporting || s.Result.Path != "" {
		return
	}
	if (s.Preparing || s.Plan != nil) && (e.source != v.Source().Generation || e.segments != v.segments.list.Revision() || e.preparedSettings != e.settingsRevision || e.format != v.cuts.format || !e.all && e.selected != v.segments.selected) {
		v.resetEncode()
	}
}

func (v *Preview) encodeSelectionError(all bool) error {
	if !all && v.segments.selected >= 0 && v.segments.selected < v.segments.list.Len() && v.selection.hasDraft() {
		return errSelectedRangeDraft
	}
	return nil
}

func (v *Preview) encodeRequest(all bool) (domain.ExportRequest, error) {
	s := v.Source()
	e := &v.encoding
	if e.audioGeneration != s.Generation {
		e.excludedAudio = nil
		e.excludedImportedAudio = nil
		e.audioGeneration = s.Generation
	}
	if s.Loading || s.Error != "" || s.Metadata.Duration == nil || !v.controlsAvailable() {
		return domain.ExportRequest{}, errors.New("load valid media before preparing export")
	}
	if err := v.encodeSelectionError(all); err != nil {
		return domain.ExportRequest{}, err
	}
	ranges := v.segments.list.Ranges()
	firstClip := 0
	if v.segments.list.Empty() && (!all || v.importedAudio.end <= 0) {
		return domain.ExportRequest{}, errors.New("the timeline is empty; keep a range before exporting")
	}
	if v.segments.list.WholeSource() {
		ranges = []domain.TimeRange{{Start: selectionTimestamp(0), End: selectionTimestamp(*s.Metadata.Duration)}}
	} else if !all {
		if v.segments.selected < 0 || v.segments.selected >= len(ranges) {
			return domain.ExportRequest{}, errors.New("select a kept range")
		}
		ranges = ranges[v.segments.selected : v.segments.selected+1]
		firstClip = v.segments.selected
	}
	duration := domain.Timestamp{Ticks: int64(*s.Metadata.Duration), TimeBase: domain.Rational{Numerator: 1, Denominator: int64(time.Second)}}
	asset := domain.Asset{ID: "source", Path: s.Path, Duration: &duration}
	r := domain.ExportRequest{VideoStream: -1, Settings: domain.ExportSettings{Mode: domain.Reencode, Container: v.cuts.format}}
	if e.mode == domain.Hybrid {
		r.Settings.Mode = domain.Hybrid
	}
	r.Settings.Audio = e.audioOutput
	r.Settings.Video = v.videoTransform()
	if r.Settings.Container == "" {
		r.Settings.Container = domain.MP4
	}
	// Frame rate and size limit are Precise settings; Hybrid copies the source video as is.
	if e.fps != 0 && e.mode != domain.Hybrid {
		r.Settings.FrameRate = &domain.Rational{Numerator: e.fps, Denominator: 1}
	}
	if e.limitSize && e.mode != domain.Hybrid {
		megabytes := fmt.Sprint(e.sizePresetMB)
		if e.customSizeLimit {
			megabytes = e.customMaxMB
		}
		bytes, err := domain.ParseMegabytes(megabytes)
		if err != nil {
			return r, err
		}
		r.Settings.MaxBytes = &bytes
	}
	for _, stream := range s.Metadata.Streams {
		asset.Streams = append(asset.Streams, domain.Stream{Index: stream.Index, Kind: domain.StreamKind(stream.Type), Codec: stream.Codec, Title: stream.Title, Language: stream.Language, AttachedPicture: stream.Video != nil && stream.Video.AttachedPicture})
		if stream.Video != nil && !stream.Video.AttachedPicture && r.VideoStream < 0 {
			r.VideoStream = stream.Index
		}
		if stream.Audio != nil && len(ranges) > 0 && !e.excludedAudio[stream.Index] && v.segments.list.HasLinkedAudio(stream.Index, firstClip, firstClip+len(ranges)) {
			r.AudioStreams = append(r.AudioStreams, stream.Index)
		}
	}
	r.Project.Assets = []domain.Asset{asset}
	hasAudioEdits := v.segments.list.HasAudioEdits()
	for n, span := range ranges {
		clip := domain.Clip{ID: fmt.Sprint(n), AssetID: asset.ID, Range: span}
		if hasAudioEdits {
			for _, stream := range r.AudioStreams {
				if v.segments.list.TrackMuted(stream) || v.segments.list.ClipMuted(firstClip+n, stream) || v.segments.list.AudioDetached(firstClip+n, stream) {
					clip.MutedAudio = append(clip.MutedAudio, stream)
				} else if gain := v.segments.list.AudioGainDB(-1, stream) + v.segments.list.AudioGainDB(firstClip+n, stream); gain != 0 {
					clip.AudioGains = append(clip.AudioGains, domain.AudioGain{Stream: stream, Decibels: gain})
				}
			}
		}
		r.Project.Clips = append(r.Project.Clips, clip)
	}
	start, end := v.exportAudioWindow(all)
	for _, clip := range v.importedAudio.clips {
		if e.excludedImportedAudio[clip.Track] {
			continue
		}
		if audio, ok := clip.Slice(start, end); ok {
			r.ExternalAudio = append(r.ExternalAudio, audio)
		}
	}
	if err := r.Validate(); err != nil {
		return r, err
	}
	if err := v.exportProfile().ValidateExport(r.Settings, r.AudioCount() > 0); err != nil {
		return r, err
	}
	if r.Settings.Mode == domain.Reencode && e.profile.Hardware() && !v.encoders.supports(e.profile.VideoEncoder) {
		return r, errors.New("check Encoder support and choose an available GPU encoder, or select CPU")
	}
	return r, nil
}

func (v *Preview) prepareEncode(all bool) {
	if v.closing || v.exportBusy() || v.queueActive() {
		return
	}
	e := &v.encoding
	e.initialize()
	if v.cuts.format == "" {
		v.cuts.format = domain.MP4
	}
	r, err := v.encodeRequest(all)
	if err != nil {
		e.error = err.Error()
		return
	}
	if e.worker == nil {
		e.worker = reencode.NewWorker(mediatools.Paths{FFmpeg: v.options.FFmpegPath, FFprobe: v.options.FFprobePath}, func() { C.host_wake() })
	}
	resources := reencode.Resources{BufferedFrames: 128, Threads: min(16, runtime.NumCPU())}
	if e.worker.Prepare(r, v.exportProfile(), resources) {
		e.error = ""
		e.lastError = ""
		e.source = v.Source().Generation
		e.segments = v.segments.list.Revision()
		e.preparedSettings = e.settingsRevision
		e.selected = v.segments.selected
		e.all = all
		e.wholeVideo = v.segments.list.WholeSource()
		e.format = r.Settings.Container
	}
}

func (v *Preview) requestEncodeSave() {
	v.syncEncode()
	e := &v.encoding
	if e.worker == nil || v.closing || v.picker != nil || v.wantDialog || v.queueActive() {
		return
	}
	s := e.worker.Snapshot()
	if s.Busy || s.Plan == nil || v.encodeSelectionError(e.all) != nil {
		return
	}
	base := filepath.Base(s.Plan.Timeline().InputPath())
	suffix := "-encoded."
	if len(s.Plan.Timeline().Segments()) > 1 {
		suffix = "-joined-encoded."
	}
	if s.Plan.Timeline().Mode() == domain.Hybrid {
		suffix = "-hybrid."
	}
	name := strings.TrimSuffix(base, filepath.Ext(base)) + suffix + string(e.format)
	if !v.beginExportSave(e.format, name, s.Plan.Timeline().Mode()) {
		e.error = "Cannot allocate export file picker."
	}
}

func (v *Preview) startEncode(destination string) {
	v.startEncodeTo(exportfile.Target{Path: destination})
}

func (v *Preview) startEncodeTo(target exportfile.Target) error {
	v.syncEncode()
	e := &v.encoding
	if err := v.encodeSelectionError(e.all); err != nil {
		return err
	}
	if v.closing || v.queueActive() || e.worker == nil ||
		v.trim.worker != nil && v.trim.worker.Snapshot().Busy || !e.worker.ExportTo(target) {
		return errPreparedExportUnavailable
	}
	return nil
}

func durationText(value domain.Timestamp) string {
	nanos, err := domain.RescaleTicks(value.Ticks, value.TimeBase, domain.Rational{Numerator: 1, Denominator: int64(time.Second)})
	if err != nil {
		return err.Error()
	}
	return boundaryTimecode(time.Duration(nanos))
}

func megabytesText(bytes int64) string {
	text := fmt.Sprintf("%d.%06d", bytes/1_000_000, bytes%1_000_000)
	return strings.TrimSuffix(strings.TrimRight(text, "0"), ".")
}

// exportProfile is the profile an export runs with. Output resolution is a Precise setting:
// Lossless and Hybrid copy the source video, so they always get Source resolution, and the
// Precise choice stays saved for the next Precise export.
func (v *Preview) exportProfile() reencode.Profile {
	profile := v.encoding.profile
	if v.encoding.mode != domain.Reencode {
		profile.Resolution = reencode.Resolution{}
	}
	return profile
}
