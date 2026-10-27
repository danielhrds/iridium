package playback

/*
#include "native_windows.h"
*/
import "C"

import (
	"strconv"
	"time"
)

// transportWorker is confined to the player's client worker, never the render thread.
type transportWorker struct {
	pause    pauseRequest
	move     moveRequest
	restart  uint64
	position time.Duration
}

func (w *transportWorker) ready(p *Player, s State) bool {
	return p.transport.ready(w.pause.id == 0, w.move.id == 0 && !s.Seeking)
}

func (w *transportWorker) update(p *Player, client *C.video_client, native *C.video_state, s *State) {
	if w.pause.id != 0 && uint64(native.pause_reply) == w.pause.id && (native.pause_error < 0 || s.Paused == w.pause.paused || (s.EOF && w.move.id == 0)) {
		if native.pause_error < 0 {
			s.ControlError = clientError(client, native.pause_error).Error()
		}
		p.transport.finishPause(w.pause.id)
		w.pause = pauseRequest{}
	}
	if w.move.id != 0 && uint64(native.move_reply) == w.move.id {
		// Restart is a libmpv decode event, not proof that the frame was displayed.
		done := native.move_error < 0 || (!s.Seeking && uint64(native.restart) > w.restart)
		if w.move.kind == moveForward {
			done = native.move_error < 0 || (s.Paused && (s.Position > w.position || s.EOF))
		}
		if w.move.kind == moveBackward && native.move_error >= 0 {
			done = done && s.HasPosition && s.Position < w.position
		}
		if done {
			if native.move_error < 0 {
				s.ControlError = clientError(client, native.move_error).Error()
			}
			p.transport.finishMove(w.move.id)
			w.move = moveRequest{}
		}
	}
	pause, move := p.transport.take(w.pause.id == 0, w.move.id == 0 && !s.Seeking)
	sendPause := func() {
		if pause.id == 0 {
			return
		}
		s.ControlError = ""
		value := "no"
		if pause.paused {
			value = "yes"
		}
		if err := requestCommand(client, pause.id, "set", "pause", value); err != nil {
			s.ControlError = err.Error()
			p.transport.finishPause(pause.id)
		} else {
			w.pause = pause
		}
	}
	// Pause before positioning; an EOF replay must seek before resuming.
	pauseFirst := pause.paused || move.kind != moveSeek
	if pauseFirst {
		sendPause()
	}
	if move.id != 0 {
		s.ControlError = ""
		var err error
		switch move.kind {
		case moveSeek:
			err = requestCommand(client, move.id, "seek", strconv.FormatFloat(move.position.Seconds(), 'f', 9, 64), "absolute+exact")
		case moveForward:
			err = requestCommand(client, move.id, "frame-step", "1", "mute")
		case moveBackward:
			err = requestCommand(client, move.id, "frame-back-step")
		}
		if err != nil {
			s.ControlError = err.Error()
			p.transport.finishMove(move.id)
		} else {
			w.move = move
			w.restart, w.position = uint64(native.restart), s.Position
		}
	}
	if !pauseFirst {
		sendPause()
	}
}
