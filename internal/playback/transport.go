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
	moveRange
	moveForward
	moveBackward
)

type moveRequest struct {
	id          uint64
	kind        moveKind
	position    time.Duration
	end         time.Duration
	approximate bool
	keepRange   bool
	holdRange   bool
}

type pauseRequest struct {
	id        uint64
	paused    bool
	keepRange bool
}

// transport retains one pending pause and one pending move. The worker submits
// at most one of each to libmpv; frame steps are accepted only when no move is pending.
type transport struct {
	mu         sync.Mutex
	closed     bool
	sequence   uint64
	pause      pauseRequest
	desired    pauseRequest
	stepPaused bool
	move       moveRequest
	active     uint64
	moving     bool
	completed  uint64
	rangeID    uint64
	rangeEnd   time.Duration
}

func (t *transport) setPaused(paused bool) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return false
	}
	t.rangeID, t.rangeEnd = 0, 0
	t.queuePause(paused, false)
	return true
}

func (t *transport) queuePause(paused, keepRange bool) {
	if !paused {
		t.stepPaused = false
	}
	t.sequence++
	t.pause = pauseRequest{id: t.sequence*2 + 1, paused: paused, keepRange: keepRange}
	t.desired = t.pause
}

func (t *transport) paused(actual bool) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.desired.id != 0 {
		return t.desired.paused
	}
	// mpv briefly unpauses to decode a forward step. The editing mode remains
	// paused until an explicit resume, even if its final notification arrives late.
	return t.stepPaused || actual
}

func (t *transport) seek(position time.Duration) uint64 {
	return t.seekWithPrecision(position, false)
}

func (t *transport) seekWithPrecision(position time.Duration, approximate bool) uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || position < 0 {
		return 0
	}
	t.sequence++
	t.rangeID, t.rangeEnd = 0, 0
	t.move = moveRequest{id: t.sequence * 2, kind: moveSeek, position: position, approximate: approximate}
	t.moving = true
	return t.move.id
}

func (t *transport) restorePosition(position time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.moving {
		return
	}
	t.sequence++
	t.move = moveRequest{id: t.sequence * 2, kind: moveSeek, position: position, keepRange: true}
	t.moving = true
}

func (t *transport) prepareRange(start, end time.Duration, hold bool) uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || start < 0 || end <= start {
		return 0
	}
	t.queuePause(true, true)
	t.sequence++
	t.move = moveRequest{id: t.sequence * 2, kind: moveRange, position: start, end: end, holdRange: hold}
	t.rangeID, t.rangeEnd = t.move.id, end
	t.moving = true
	return t.move.id
}

func (t *transport) requestedRange() (uint64, time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.rangeID, t.rangeEnd
}

func (t *transport) resumeRange(id uint64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.closed && t.rangeID == id && t.sequence*2 == id {
		t.queuePause(false, true)
		return true
	}
	return false
}

func (t *transport) step(direction int) uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.moving || (direction != -1 && direction != 1) {
		return 0
	}
	t.rangeID, t.rangeEnd = 0, 0
	t.queuePause(true, false)
	t.stepPaused = true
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
	return t.takeWithPreempt(pauseReady, moveReady, false)
}

func (t *transport) takeWithPreempt(pauseReady, moveReady, preemptSeek bool) (pauseRequest, moveRequest) {
	t.mu.Lock()
	defer t.mu.Unlock()
	var pause pauseRequest
	var move moveRequest
	if pauseReady {
		pause, t.pause = t.pause, pauseRequest{}
	}
	canPreempt := preemptSeek && t.active != 0 && t.move.kind == moveSeek && t.move.approximate
	if (moveReady && t.active == 0) || canPreempt {
		move, t.move = t.move, moveRequest{}
		t.active = move.id
	}
	return pause, move
}

func (t *transport) ready(pauseReady, moveReady bool) bool {
	return t.readyWithPreempt(pauseReady, moveReady, false)
}

func (t *transport) readyWithPreempt(pauseReady, moveReady, preemptSeek bool) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	canPreempt := preemptSeek && t.active != 0 && t.move.kind == moveSeek && t.move.approximate
	return (pauseReady && t.pause.id != 0) || (moveReady && t.active == 0 && t.move.id != 0) || canPreempt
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
	if t.closed || id == 0 || id != t.active {
		return
	}
	t.active = 0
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
	t.stepPaused = false
	t.pause, t.desired, t.move = pauseRequest{}, pauseRequest{}, moveRequest{}
	t.active = 0
	t.moving = false
	t.rangeID, t.rangeEnd = 0, 0
}
