package desktop

/*
#include "native_windows.h"
*/
import "C"

import (
	"errors"
	"fmt"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/playback"
	"video-editor/internal/preferences"
	"video-editor/internal/shortcuts"
	"video-editor/internal/source"
	"video-editor/internal/videogeometry"
)

type VideoOptions struct {
	MediaPath, LibraryPath, FFprobePath, FFmpegPath string
	ThumbnailCacheCapacity                          int
	QueuePath                                       string
	ProxyCachePath                                  string
	ShaderCacheDir                                  string
	PreferencesPath                                 string
	StartupProfile, StartupNotice                   string
	// ViewerMode opens MediaPath in viewer mode, as "Open with" does.
	ViewerMode    bool
	preferences   *preferences.Worker
	sharedLibrary *playback.Library
}

type Preview struct {
	player             *playback.Player
	library            *playback.Library
	renderer           *playback.Renderer
	texture            *imgui.TextureRef
	state              playback.State
	failure            error
	width, height      int
	ready              bool
	submitted          bool
	suspended          bool
	stopped            bool
	started            bool
	playing            bool
	frames             uint64
	deviceRecovery     *deviceRecovery
	diagnostic         diagnosticControls
	nextDeviceRecovery time.Time
	options            VideoOptions
	source             *source.Loader
	pendingPath        string
	retiring           bool
	wantDialog         bool
	picker             *filePicker
	project            projectControls
	closing            bool
	importError        string
	seekPosition       float32
	seekTarget         time.Duration
	scrubbing          bool
	seekResume         bool
	seekFinish         uint64
	scrub              scrubPreview
	openTimes          openTimes
	probeHeld          bool
	probeHeldAt        time.Time
	sequence           sequencePlayback
	sequenceStep       sequenceStep
	importedAudio      importedAudioControls
	selection          selectionControls
	segments           segmentControls
	cuts               cutControls
	trim               trimControls
	encoding           encodeControls
	timeline           timelineControls
	thumbnails         thumbnailControls
	waveforms          waveformControls
	layout             editorLayout
	crop               cropControls
	frame              frameControls
	queue              queueControls
	encoders           encoderSupportControls
	preferences        *preferences.Worker
	shortcuts          shortcutControls
	proxy              proxyControls

	appearance       preferences.Appearance
	playback         preferences.Playback
	playStart        playStart
	lastVolume       int
	viewer           viewerControls
	openWith         openWithControls
	startMenu        startMenuControls
	updates          updateControls
	textScalePending bool
	redrawNextFrame  bool
	destination      destinationControls
	profiles         profileControls
	sendTo           sendToControls
	exit             exitControls
}

func newPreview(options *VideoOptions) *Preview {
	v := &Preview{
		shortcuts:        shortcutControls{bindings: shortcuts.Defaults()},
		appearance:       preferences.DefaultAppearance(),
		playback:         preferences.DefaultPlayback(),
		textScalePending: true,
		proxy:            proxyControls{settings: preferences.DefaultProxy()},
		destination:      destinationControls{settings: preferences.DefaultDestination()},
		openTimes:        openTimes{done: true},
	}
	if options != nil {
		v.options = *options
		if v.options.ShaderCacheDir == "" && v.options.PreferencesPath != "" {
			v.options.ShaderCacheDir = playback.DefaultShaderCacheDir()
		}
		v.openTimes = newOpenTimes(options.PreferencesPath)
		launchNotice := options.StartupNotice
		if options.preferences != nil {
			v.preferences = options.preferences
			config := v.preferences.Snapshot().Config
			v.applyExportPreferences(config.Export)
			v.shortcuts.bindings = config.Shortcuts
			v.appearance = config.Appearance
			v.playback = config.Playback
			v.proxy.settings = config.Proxy
			v.destination.settings = config.Destination
			v.queue.visible = v.appearance.ShowQueue
			if options.StartupProfile != "" && !v.loadStartupProfile(config.Profiles, options.StartupProfile) {
				launchNotice = fmt.Sprintf("Send To could not find the saved profile %q. Review the current export settings.", options.StartupProfile)
			}
		}
		if options.QueuePath != "" {
			v.ensureQueue()
		}
		if options.sharedLibrary != nil {
			v.library = options.sharedLibrary
		} else {
			v.library = playback.NewLibrary(options.LibraryPath)
		}
		v.source = source.New(options.FFprobePath, func() { C.host_wake() }, source.FileIdentity)
		if options.MediaPath != "" {
			v.Open(options.MediaPath)
			v.startPending()
			if options.ViewerMode {
				v.enterViewerMode()
			}
		}
		v.importError = launchNotice
	}
	if options != nil {
		v.startUpdates()
	}
	return v
}
func (v *Preview) Snapshot() playback.State { return v.state }
func (v *Preview) Frames() uint64           { return v.frames }
func (v *Preview) fail(err error) {
	if v.failure == nil {
		v.failure = err
		v.openTimes.noteFailure(err)
		if v.player != nil {
			v.player.Stop()
		}
	}
}
func (v *Preview) failVideo(err error, creating bool) {
	var creatingRenderer C.int
	if creating {
		creatingRenderer = 1
	}
	if C.host_check_video_device(creatingRenderer) != 0 {
		err = nativeError()
	}
	v.fail(err)
}
func (v *Preview) releaseRenderer() {
	if v.renderer != nil {
		v.renderer.Close()
		v.renderer = nil
	}
	v.submitted = false
}

func (v *Preview) releaseVideo() {
	v.releaseRenderer()
	if v.texture != nil {
		v.texture.Destroy()
		v.texture = nil
	}
	C.host_texture_release()
	v.ready = false
	v.submitted = false
	v.width, v.height = 0, 0
}
func (v *Preview) update(skip bool) {
	if skip {
		v.crop.drag = cropGesture{}
		v.thumbnails.hide()
		v.waveforms.hide()
	}
	v.takeDrop()
	v.updateProject()
	v.updateFrameExport()
	v.updateSendTo()
	v.updateProxy()
	v.syncCutAnalysis()
	v.syncTrim()
	v.syncEncode()
	v.captureEditBaseline()
	if v.retiring {
		v.retire()
		return
	}
	v.startPending()
	v.releaseHeldProbe()
	if v.player == nil || v.stopped {
		return
	}
	v.state = v.player.Snapshot()
	v.observeOpenTimes()
	if v.state.Closing {
		if v.state.Error != "" {
			v.failVideo(errors.New(v.state.Error), false)
		}
		v.releaseVideo()
		v.stopped = true
		return
	}
	if v.state.Loaded {
		source := v.Source()
		v.syncVideoSource(source)
		v.timeline.syncAudioTracks(source)
		if !source.Loading && source.Error == "" && source.Metadata.Duration != nil {
			v.selection.rangeValue.updateDuration(*source.Metadata.Duration)
		}
	}
	v.updateTransport()
	v.updateSequencePlayback()
	v.updateSequenceStep()
	v.syncPreviewAudio()
	v.updateImportedAudio(time.Now())
	if v.state.Error != "" {
		v.failVideo(errors.New(v.state.Error), false)
	}
	if v.failure != nil {
		if C.host_graphics_lost() != 0 {
			return
		}
		if v.renderer != nil {
			rendered, err := v.renderer.Render(0, false, true)
			if err != nil {
				C.host_check_video_device(0)
			}
			if rendered {
				v.renderer.ReportSwap()
			}
		}
		if v.state.Idle && !v.state.Video {
			v.releaseVideo()
			v.player.Shutdown()
			v.stopped = true
		}
		return
	}
	if !v.state.Ready {
		return
	}
	if v.started && v.state.Idle && !v.state.Video && !v.state.Loading {
		v.releaseVideo()
		v.player.Shutdown()
		v.stopped = true
		return
	}
	if v.renderer == nil {
		renderer, err := v.player.NewRenderer(uintptr(C.host_device()), uintptr(C.host_window_handle()))
		if err != nil {
			v.failVideo(err, true)
			return
		}
		v.renderer = renderer
		v.player.Start()
		v.started = true
	}
	dirty := false
	if v.state.Video && v.state.Width > 0 && v.state.Height > 0 && (v.width != v.state.Width || v.height != v.state.Height) {
		if C.host_texture(C.int(v.state.Width), C.int(v.state.Height), nil) == 0 {
			v.fail(nativeError())
			return
		}
		if v.texture == nil {
			v.texture = imgui.NewTextureRefTextureID(imgui.TextureID(C.host_texture_id()))
		} else {
			v.texture.SetTexID(imgui.TextureID(C.host_texture_id()))
		}
		v.width, v.height = v.state.Width, v.state.Height
		v.ready = false
		dirty = true
	}
	discard := skip || v.texture == nil || v.sequenceStep.move != 0
	if transition := v.proxy.restore; transition != nil {
		discard = v.waitingForRecoveryFrame(transition) || discard
	}
	if recovery := v.deviceRecovery; recovery != nil {
		discard = v.waitingForRecoveryFrame(recovery) || discard
	}
	trace := v.compositionTrace()
	var renderStart uint64
	if trace != nil {
		renderStart = trace.now()
	}
	rendered, err := v.renderer.Render(uintptr(C.host_video_texture()), dirty || v.suspended && !discard, discard)
	if trace != nil {
		trace.frame.VideoNS = time.Duration(trace.now() - renderStart)
		trace.frame.VideoFrame = rendered && !discard
	}
	v.suspended = discard
	if err != nil {
		v.failVideo(err, false)
		return
	}
	if rendered {
		if discard {
			v.renderer.ReportSwap()
		} else {
			v.ready = true
			v.submitted = true
			v.frames++
			v.syncCrop()
		}
	}
}
func (v *Preview) presented() {
	submitted := v.submitted
	v.presentedOpenTimes(submitted)
	if submitted {
		v.renderer.ReportSwap()
		v.submitted = false
	}
	if recovery := v.deviceRecovery; recovery != nil {
		if recovery.media == "" || submitted {
			v.finishDeviceRecovery(recovery)
		}
		return
	}
	if transition := v.proxy.restore; transition != nil {
		if submitted {
			v.releaseProxyTransition()
			v.finishRestoredPlayback(transition)
		}
		return
	}
	if v.ready && v.state.Loaded && !v.playing {
		if v.project.startPaused && (v.state.AudioEdit < v.timeline.audioRequest || v.player.Moving()) {
			return
		}
		v.playing = true
		if v.project.startPaused {
			v.project.startPaused = false
			if start := v.selection.rangeValue.start(); start > 0 {
				v.Seek(start)
			}
		} else {
			v.player.BeginPlayback()
		}
	}
}
func (v *Preview) Draw() {
	if !v.controlsAvailable() {
		v.crop.drag = cropGesture{}
	}
	if v.proxy.restore != nil && v.texture != nil {
		v.drawPreviewImage()
		return
	}
	if v.deviceRecovery != nil && !v.ready && v.deviceRecovery.media != "" {
		imgui.TextUnformatted("Restoring preview…")
		return
	}
	if v.retiring || v.pendingPath != "" {
		imgui.TextUnformatted("Loading video...")
		return
	}
	if v.failure != nil {
		imgui.TextUnformatted("Cannot preview this video.")
		imgui.PushTextWrapPos()
		imgui.TextUnformatted(v.failure.Error())
		imgui.PopTextWrapPos()
		return
	}
	if v.player == nil || v.stopped {
		imgui.TextUnformatted("No video loaded.")
		return
	}
	if !v.ready {
		message := "Loading video..."
		if v.state.Loaded && !v.state.Video {
			message = "This file has no video output."
		}
		imgui.TextUnformatted(message)
		return
	}
	v.drawPreviewImage()
}

func (v *Preview) drawPreviewImage() {
	origin, size := imgui.CursorScreenPos(), imgui.ContentRegionAvail()
	draw := imgui.WindowDrawList()
	clipMin, clipMax := draw.ClipRectMin(), draw.ClipRectMax()
	viewport := videogeometry.Rect{Left: float64(origin.X), Top: float64(origin.Y), Right: float64(origin.X + size.X), Bottom: float64(origin.Y + size.Y)}
	clip := videogeometry.Rect{Left: float64(clipMin.X), Top: float64(clipMin.Y), Right: float64(clipMax.X), Bottom: float64(clipMax.Y)}
	source := v.previewSource()
	projection, ok := v.previewProjection(viewport, clip)
	if !ok {
		return
	}
	points := [4]imgui.Vec2{}
	for i, p := range projection.Corners(source.Bounds()) {
		points[i] = imgui.Vec2{X: float32(p.X), Y: float32(p.Y)}
	}
	draw.PushClipRectV(origin, imgui.Vec2{X: origin.X + size.X, Y: origin.Y + size.Y}, true)
	draw.AddRectFilled(origin, imgui.Vec2{X: origin.X + size.X, Y: origin.Y + size.Y}, 0xff000000)
	if !v.inAudioTail() {
		draw.PushClipRectV(imgui.Vec2{X: float32(projection.Visible.Left), Y: float32(projection.Visible.Top)}, imgui.Vec2{X: float32(projection.Visible.Right), Y: float32(projection.Visible.Bottom)}, true)
		draw.AddImageQuadV(*v.texture, points[0], points[1], points[2], points[3], imgui.Vec2{}, imgui.Vec2{X: 1}, imgui.Vec2{X: 1, Y: 1}, imgui.Vec2{Y: 1}, 0xffffffff)
		draw.PopClipRect()
	}
	if v.crop.enabled && !v.layout.viewerOriginal && !v.viewer.active && !v.inAudioTail() {
		trace := v.compositionTrace()
		var cropStart uint64
		if trace != nil {
			cropStart = trace.now()
		}
		v.drawCropOverlay(draw, projection, size)
		if trace != nil {
			trace.frame.CropNS = time.Duration(trace.now() - cropStart)
			trace.frame.CropDrawn = true
		}
	} else {
		v.crop.drag = cropGesture{}
		imgui.Dummy(size)
	}
	if v.softwareDecodedPreview() {
		var proxy C.int
		if v.proxy.using {
			proxy = 1
		}
		C.host_draw_cpu_decode_badge(proxy)
	}
	draw.PopClipRect()
}

func (v *Preview) softwareDecodedPreview() bool {
	// An unavailable hwdec-current property is empty. "no" is confirmed software decoding.
	return v.state.Decoder == "no" && v.state.Loaded && v.state.Video &&
		!v.inAudioTail() && v.proxy.restore == nil && v.deviceRecovery == nil
}

func (v *Preview) close() (err error) {
	v.stopUpdates()
	v.diagnostic.stop()
	v.clearScrubRefine()
	v.openTimes.wait()
	v.closing = true
	v.resetProxySource()
	if v.preferences != nil {
		v.preferences.Close()
	}
	if v.encoders.worker != nil {
		v.encoders.worker.Close()
	}
	if v.queue.manager != nil {
		v.queue.manager.Close()
	}
	v.cancelFrameExport(true)
	v.cancelProject()
	v.importedAudio.clear()
	v.thumbnails.clear()
	if v.thumbnails.worker != nil {
		v.thumbnails.worker.close()
	}
	v.waveforms.clear()
	var waveformDone <-chan struct{}
	if v.waveforms.worker != nil {
		v.waveforms.worker.close()
		waveformDone = v.waveforms.worker.done
	}
	defer func() {
		if v.library != nil {
			err = errors.Join(err, v.library.Close())
		}
	}()
	if v.encoding.worker != nil {
		v.encoding.worker.Close()
	}
	if v.trim.worker != nil {
		v.trim.worker.Close()
	}
	if v.cuts.worker != nil {
		v.cuts.worker.Close()
	}
	v.cancelPicker()
	if v.source != nil {
		v.source.Close()
	}
	deadline := time.Now().Add(5 * time.Second)
	if v.player != nil {
		v.player.Stop()
	}
stopPlayback:
	for v.player != nil {
		select {
		case <-v.player.Done():
			break stopPlayback
		default:
		}
		s := v.player.Snapshot()
		if s.Closing || !s.Ready || (s.Idle && !s.Video) {
			break
		}
		if time.Now().After(deadline) {
			err = errors.Join(err, errors.New("video did not stop before renderer shutdown"))
			break
		}
		C.host_events(10)
		if v.renderer != nil {
			rendered, renderErr := v.renderer.Render(0, false, true)
			if renderErr != nil {
				err = errors.Join(err, renderErr)
				break
			}
			if rendered {
				v.renderer.ReportSwap()
			}
		}
	}
	v.releaseVideo()
	if v.player != nil {
		v.player.Shutdown()
	}
	deadline = time.Now().Add(5 * time.Second)
	for {
		v.pickFile()
		v.updateProject()
		v.updateFrameExport()
		v.updateSendTo()
		v.updateProxy()
		select {
		case <-waveformDone:
			waveformDone = nil
		default:
		}
		thumbnailsDone := v.thumbnails.worker == nil
		if !thumbnailsDone {
			select {
			case <-v.thumbnails.worker.done:
				thumbnailsDone = true
			default:
			}
		}
		playerDone, sourceDone, cutsDone, trimDone, encodeDone := v.player == nil, v.source == nil, v.cuts.worker == nil, v.trim.worker == nil, v.encoding.worker == nil
		if v.player != nil {
			select {
			case <-v.player.Done():
				playerDone = true
			default:
			}
		}
		if v.source != nil {
			select {
			case <-v.source.Done():
				sourceDone = true
			default:
			}
		}
		if v.cuts.worker != nil {
			select {
			case <-v.cuts.worker.Done():
				cutsDone = true
			default:
			}
		}
		if v.trim.worker != nil {
			select {
			case <-v.trim.worker.Done():
				trimDone = true
			default:
			}
		}
		if v.encoding.worker != nil {
			select {
			case <-v.encoding.worker.Done():
				encodeDone = true
			default:
			}
		}
		queueDone := v.queue.manager == nil
		if !queueDone {
			select {
			case <-v.queue.manager.Done():
				queueDone = true
			default:
			}
		}
		encoderSupportDone := v.encoders.worker == nil
		if !encoderSupportDone {
			select {
			case <-v.encoders.worker.Done():
				encoderSupportDone = true
			default:
			}
		}
		preferencesDone := v.preferences == nil
		if !preferencesDone {
			select {
			case <-v.preferences.Done():
				preferencesDone = true
			default:
			}
		}
		if playerDone {
			v.releaseRetiredProxies()
		}
		if v.proxy.task == nil && playerDone && sourceDone && cutsDone && trimDone && encodeDone && queueDone && encoderSupportDone && preferencesDone && thumbnailsDone && waveformDone == nil && v.picker == nil && v.project.task == nil && v.frame.task == nil && v.sendTo.result == nil && v.importedAudio.retireDone() {
			return err
		}
		if time.Now().After(deadline) {
			return errors.Join(err, fmt.Errorf("workers did not shut down (playback done: %t, metadata done: %t, cut analysis done: %t, stream copy done: %t, re-encode done: %t, queue done: %t, preferences done: %t, encoder check done: %t, thumbnails done: %t, waveforms done: %t, picker done: %t, project done: %t, Send To done: %t)", playerDone, sourceDone, cutsDone, trimDone, encodeDone, queueDone, preferencesDone, encoderSupportDone, thumbnailsDone, waveformDone == nil, v.picker == nil, v.project.task == nil, v.sendTo.result == nil))
		}
		C.host_events(10)
	}
}
