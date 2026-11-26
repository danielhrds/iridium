package playback

import (
	"sync/atomic"
	"time"
)

var audioClockEpoch = time.Now()

const (
	audioClockMaxAge      = 100 * time.Millisecond
	audioClockPhaseJitter = 3 * time.Millisecond
)

type audioClockSample struct {
	position, observedAt time.Duration
}

func (sample audioClockSample) follows(previous audioClockSample) bool {
	wallElapsed := sample.observedAt - previous.observedAt
	positionElapsed := sample.position - previous.position
	phasingError := positionElapsed - wallElapsed
	return previous.observedAt != 0 && wallElapsed > 0 && wallElapsed <= audioClockMaxAge && positionElapsed > 0 &&
		phasingError >= -audioClockPhaseJitter && phasingError <= audioClockPhaseJitter
}

// The client worker writes the clock. The render thread takes one nonblocking
// snapshot, with no allocation, and skips samples that overlap a publication.
type audioPositionClock struct {
	revision   atomic.Uint64
	observedAt atomic.Int64
	position   atomic.Int64
}

func (c *audioPositionClock) store(position, observedAt time.Duration) {
	c.revision.Add(1)
	c.position.Store(int64(position))
	c.observedAt.Store(int64(observedAt))
	c.revision.Add(1)
}

func (c *audioPositionClock) project(at time.Duration) (time.Duration, bool) {
	revision := c.revision.Load()
	if revision&1 != 0 {
		return 0, false
	}
	observedAt := time.Duration(c.observedAt.Load())
	position := time.Duration(c.position.Load())
	age := at - observedAt
	if revision != c.revision.Load() || observedAt == 0 || age < -5*time.Millisecond || age > audioClockMaxAge {
		return 0, false
	}
	return position + age, true
}

// SetAudioClockEnabled subscribes on the client worker only while the preview
// has audio tracks to synchronize.
func (p *Player) SetAudioClockEnabled(enabled bool) {
	if p.audioClockRequested.Load() != enabled {
		p.audioClockRequested.Store(enabled)
		p.signal()
	}
}

// AudioPositionAt projects a fresh audio-pts sample for playing media at 1x
// speed. The caller supplies the same monotonic instant for both players.
func (p *Player) AudioPositionAt(at time.Time) (time.Duration, bool) {
	if !p.audioClockRequested.Load() {
		return 0, false
	}
	return p.audioPosition.project(at.Sub(audioClockEpoch))
}
