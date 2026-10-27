package playback

import (
	"math"
	"sync"
	"time"
)

func secondsDuration(seconds float64) (time.Duration, bool) {
	if math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds < 0 || seconds >= float64(math.MaxInt64)/float64(time.Second) {
		return 0, false
	}
	return time.Duration(math.Round(seconds * float64(time.Second))), true
}

type moveKind uint8

const (
	moveNone moveKind = iota
	moveSeek
	moveForward
	moveBackward
)

type moveRequest struct {
	id       uint64
	kind     moveKind
	position time.Duration
}

type pauseRequest struct {
	id     uint64
	paused bool
}

// transport retains one pending pause and one pending move. The worker submits
// at most one of each to libmpv; frame steps are accepted only when no move is pending.
type transport struct {
	mu        sync.Mutex
	closed    bool
	sequence  uint64
	pause     pauseRequest
	desired   pauseRequest
	move      moveRequest
	moving    bool
	completed uint64
}

func (t *transport) setPaused(paused bool) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return false
	}
	t.queuePause(paused)
	return true
}

func (t *transport) queuePause(paused bool) {
	t.sequence++
	t.pause = pauseRequest{id: t.sequence*2 + 1, paused: paused}
	t.desired = t.pause
}

func (t *transport) paused(actual bool) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.desired.id != 0 {
		return t.desired.paused
	}
	return actual
}

func (t *transport) seek(position time.Duration) uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || position < 0 {
		return 0
	}
	t.sequence++
	t.move = moveRequest{id: t.sequence * 2, kind: moveSeek, position: position}
	t.moving = true
	return t.move.id
}

func (t *transport) step(direction int) uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.moving || (direction != -1 && direction != 1) {
		return 0
	}
	t.queuePause(true)
	t.sequence++
	kind := moveForward
	if direction < 0 {
		kind = moveBackward
	}
	t.move = moveRequest{id: t.sequence * 2, kind: kind}
	t.moving = true
	return t.move.id
}

func (t *transport) take(pauseReady, moveReady bool) (pauseRequest, moveRequest) {
	t.mu.Lock()
	defer t.mu.Unlock()
	var pause pauseRequest
	var move moveRequest
	if pauseReady {
		pause, t.pause = t.pause, pauseRequest{}
	}
	if moveReady {
		move, t.move = t.move, moveRequest{}
	}
	return pause, move
}

func (t *transport) ready(pauseReady, moveReady bool) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return (pauseReady && t.pause.id != 0) || (moveReady && t.move.id != 0)
}

func (t *transport) finishPause(id uint64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.desired.id == id {
		t.desired = pauseRequest{}
	}
}

func (t *transport) finishMove(id uint64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.completed = id
	t.moving = t.move.id != 0
}

func (t *transport) status() (bool, uint64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.moving, t.completed
}

func (t *transport) close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.closed = true
	t.pause, t.desired, t.move = pauseRequest{}, pauseRequest{}, moveRequest{}
	t.moving = false
}
