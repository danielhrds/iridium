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
	"time"
	"unsafe"

	"video-editor/internal/project"
)

const (
	recoverySave   = C.RECOVERY_SAVE
	recoveryReopen = C.RECOVERY_REOPEN
	recoveryClose  = C.RECOVERY_CLOSE

	deviceRecoveryTimeout = 5 * time.Second
	deviceRecoveryGrace   = 5 * time.Second
)

type deviceRecovery struct {
	media    string
	position time.Duration
	resume   bool
	rangeEnd time.Duration
	sequence sequencePlayback
	tail     audioTail
	move     uint64
	deadline time.Time
	cause    error
	err      error
}

var showDeviceLoss = func(message string, canSave, unsaved bool) int {
	text := C.CString(message)
	defer C.free(unsafe.Pointer(text))
	var save, dirty C.int
	if canSave {
		save = 1
	}
	if unsaved {
		dirty = 1
	}
	return int(C.host_recovery_dialog(text, save, dirty))
}

var pickDeviceLossProject = func(name string) (string, error) {
	text := C.CString(name)
	defer C.free(unsafe.Pointer(text))
	picker := C.picker_create_project(C.host_window_handle(), C.PROJECT_SAVE, text)
	if picker == nil {
		return "", errors.New("cannot allocate project file picker")
	}
	defer C.picker_free(picker)
	switch C.picker_show(picker) {
	case 1:
		return C.GoString(C.picker_path(picker)), nil
	case -1:
		return "", errors.New(C.GoString(C.picker_error(picker)))
	default:
		return "", nil
	}
}

func (v *Preview) captureDeviceRecovery(now time.Time) *deviceRecovery {
	if pending := v.proxy.restore; pending != nil {
		copy := *pending
		return &copy
	}
	recovery := &deviceRecovery{media: v.Source().Path, resume: !v.project.startPaused}
	if v.proxy.using && v.proxy.lease != nil {
		recovery.media = v.proxy.lease.Path
	}
	if v.pendingPath != "" {
		recovery.media = v.pendingPath
	}
	if v.player == nil || v.retiring || v.pendingPath != "" {
		if v.project.startPaused {
			recovery.position = v.selection.rangeValue.start()
		}
		return recovery
	}
	recovery.position = v.cursorPosition()
	if v.playing {
		recovery.resume = !v.player.Paused() || v.seekResume || v.sequence.move != 0
	} else if v.project.startPaused {
		recovery.position = v.selection.rangeValue.start()
	}
	recovery.rangeEnd = v.player.RangeEnd()
	recovery.sequence = v.sequence
	if v.inAudioTail() {
		recovery.resume = v.importedAudio.tail.playing()
		recovery.tail = audioTail{active: true, position: v.importedAudio.tail.at(now, v.timelineDuration())}
	}
	return recovery
}

// handleDeviceLoss runs outside the render callback, with the ImGui frame ended.
// A failed attempt keeps the original position available for a manual retry.
func (v *Preview) handleDeviceLoss(loss error) bool {
	now := time.Now()
	recovery := v.deviceRecovery
	tryAutomatically := recovery == nil && !now.Before(v.nextDeviceRecovery)
	diagnostic := loss.Error()
	if recovery == nil {
		recovery = v.captureDeviceRecovery(now)
		recovery.cause = loss
	} else {
		diagnostic = recovery.cause.Error() + "\r\nCould not restore the preview: " + diagnostic
	}
	v.stopForDeviceRecovery()
	if remaining := C.host_close_graphics(); remaining != 0 {
		diagnostic += fmt.Sprintf("\r\nThe previous device retained %d references.", remaining)
		tryAutomatically = false
	}
	if tryAutomatically {
		if err := v.reopenGraphics(recovery); err == nil {
			return true
		} else {
			diagnostic += "\r\nAutomatic graphics recovery failed: " + err.Error()
		}
	}
	return v.deviceLossDialog(recovery, diagnostic)
}

func (v *Preview) stopForDeviceRecovery() {
	v.releaseProxyTransition()
	v.wantDialog = false
	v.cancelPicker()
	if task := v.project.task; task != nil {
		task.discarded = true
		task.cancel()
		v.project.status = "Project operation interrupted by graphics recovery."
	}
	v.exit.open, v.exit.requested, v.exit.saving, v.exit.dismiss = nil, false, false, true
	v.clearSequencePlayback()
	v.scrubbing, v.seekResume, v.seekFinish = false, false, 0
	v.timeline.dragging = false
	v.clearTimelineScrubRefine()
	v.timeline.previewAudio, v.timeline.audioRequest = previewAudioRevision{}, 0
	v.importedAudio.clear()
	v.thumbnails.clear()
	if v.player != nil {
		v.player.Stop()
	}
	v.releaseVideo()
	if v.player != nil {
		v.player.Shutdown()
	}
}

func (v *Preview) deviceLossDialog(recovery *deviceRecovery, diagnostic string) bool {
	var document *project.Document
	if v.Source().Path != "" && v.selection.rangeValue.ready() {
		snapshot := v.projectDocument()
		document = &snapshot
	}
	message := "The graphics device was lost. Reopen to restart the preview.\r\n\r\n" + diagnostic
	for {
		switch showDeviceLoss(message, document != nil, v.unsavedEdits()) {
		case recoverySave:
			if document == nil {
				continue
			}
			v.pickFile()
			if v.picker != nil {
				message = "The previous file dialog is still closing. Try Save Project again."
				continue
			}
			path, err := pickDeviceLossProject(v.projectSaveName())
			if err == nil && path == "" {
				continue
			}
			if err == nil {
				err = saveDeviceLossProject(path, *document)
			}
			if err != nil {
				message = "Could not save the project. Choose another destination to try again.\r\n\r\n" + err.Error()
				continue
			}
			v.project.path, v.project.status = path, "Project saved."
			v.exit.baseline = document
			message = "Project saved to:\r\n" + path
		case recoveryReopen:
			if err := v.reopenGraphics(recovery); err != nil {
				message = "Could not reopen the preview. Your project is still in memory.\r\n\r\n" + err.Error()
				continue
			}
			return true
		case recoveryClose:
			return false
		}
	}
}

func saveDeviceLossProject(path string, document project.Document) error {
	done := make(chan error, 1)
	go func() {
		done <- project.Save(context.Background(), path, document)
		requestRedraw()
	}()
	for {
		select {
		case err := <-done:
			return err
		default:
			C.host_events(50)
		}
	}
}

func (v *Preview) reopenGraphics(recovery *deviceRecovery) error {
	if v.player != nil {
		deadline := time.Now().Add(5 * time.Second)
		for v.player != nil {
			select {
			case <-v.player.Done():
				v.player = nil
			default:
				if time.Now().After(deadline) {
					return errors.New("the previous player is still shutting down")
				}
				C.host_events(10)
			}
		}
	}
	if C.host_open_graphics() == 0 {
		err := nativeError()
		C.host_close_graphics()
		return err
	}
	v.retiring = false
	v.releaseRetiredProxies()
	v.pendingPath = recovery.media
	recovery.move, recovery.err = 0, nil
	now := time.Now()
	recovery.deadline = now.Add(deviceRecoveryTimeout)
	v.nextDeviceRecovery = now.Add(deviceRecoveryGrace)
	v.deviceRecovery = recovery
	return nil
}

// Discard intermediate frames until the restored player has reached the playhead.
func (v *Preview) waitingForRecoveryFrame(recovery *deviceRecovery) bool {
	s := v.state
	if !s.Loaded || !s.Video || s.AudioEdit < v.timeline.audioRequest || s.Seeking || s.Moving || v.player.Moving() {
		return true
	}
	if recovery.move != 0 {
		if s.CompletedMove < recovery.move {
			return true
		}
		if s.ControlError != "" {
			recovery.err = fmt.Errorf("restore playback position: %s", s.ControlError)
			return true
		}
		return false
	}
	if recovery.position == 0 && !recovery.restoresRange() {
		return false
	}
	if !s.Seekable || recovery.restoresRange() && !s.HasDuration {
		return true
	}
	if recovery.restoresRange() {
		recovery.move = v.player.PrepareRange(recovery.position, recovery.rangeEnd)
	} else {
		recovery.move = v.player.Seek(recovery.position)
	}
	if recovery.move == 0 {
		recovery.err = errors.New("the player rejected the recovery seek")
	}
	return true
}

func (r *deviceRecovery) restoresRange() bool {
	return r.resume && !r.tail.active && r.rangeEnd > r.position
}

func (v *Preview) finishDeviceRecovery(recovery *deviceRecovery) {
	v.deviceRecovery = nil
	v.nextDeviceRecovery = time.Now().Add(deviceRecoveryGrace)
	v.finishRestoredPlayback(recovery)
}

func (v *Preview) finishRestoredPlayback(recovery *deviceRecovery) {
	v.redrawNextFrame = true
	if recovery.media == "" {
		return
	}
	v.playing = true
	v.project.startPaused = false
	if recovery.tail.active {
		v.setAudioTail(recovery.tail.position, recovery.resume, time.Now())
	} else if recovery.restoresRange() {
		v.player.ResumeRange(recovery.move)
		if recovery.sequence.move != 0 {
			v.sequence = recovery.sequence
			v.sequence.move = recovery.move
		}
	} else {
		if recovery.sequence.ended {
			v.sequence = recovery.sequence
		}
		if recovery.resume {
			v.player.BeginPlayback()
		}
	}
}
