package desktop

import "time"

type sequencePlayback struct {
	move, revision uint64
	last           int
	end            time.Duration
	ended          bool
}

type sequenceStepPhase uint8

const (
	stepInClip sequenceStepPhase = iota
	stepBeforeOut
	stepLanding
)

type sequenceStep struct {
	move, revision  uint64
	clip, direction int
	origin, out     time.Duration
	phase           sequenceStepPhase
}

func (v *Preview) clearSequencePlayback() {
	v.sequence, v.sequenceStep = sequencePlayback{}, sequenceStep{}
	v.importedAudio.tail = audioTail{}
	v.importedAudio.wasPlaying = false
}

func (v *Preview) toggleEditorPlayback() {
	if !v.controlsAvailable() {
		return
	}
	v.syncTimeline()
	if v.inAudioTail() {
		now := time.Now()
		at := v.importedAudio.tail.at(now, v.timelineDuration())
		if at >= v.timelineDuration() {
			v.seekTimelineAt(0, true)
		} else {
			v.setAudioTail(at, !v.importedAudio.tail.playing(), now)
		}
		return
	}
	if v.timeline.index.Len() == 0 && v.timelineDuration() > 0 {
		v.setAudioTail(0, true, time.Now())
		return
	}
	if v.segments.list.WholeSource() && v.timelineDuration() == v.timeline.index.Duration() {
		v.TogglePlayback()
		return
	}
	if v.segments.list.Empty() {
		return
	}
	if v.sequence.move != 0 || !v.player.Paused() {
		v.clearSequencePlayback()
		v.seekFinish, v.seekResume = 0, false
		v.player.SetPaused(true)
		return
	}
	v.playSequenceFrom(v.cursorPosition())
}

func (v *Preview) playSequenceFrom(source time.Duration) bool {
	v.syncTimeline()
	index := &v.timeline.index
	if index.Len() == 0 {
		return false
	}
	_, clip, inside := index.TimelineTime(source)
	if !inside || v.sequence.ended || source >= index.At(clip).SourceEnd {
		clip, source = 0, index.At(0).SourceStart
	}
	return v.startSequenceClip(clip, source)
}

func (v *Preview) startSequenceClip(clip int, source time.Duration) bool {
	index := &v.timeline.index
	last, end := clip, index.At(clip).SourceEnd
	// A split without a source gap can continue through the same decoder range.
	for last+1 < index.Len() && index.At(last+1).SourceStart == end {
		last++
		end = index.At(last).SourceEnd
	}
	if v.state.HasDuration {
		end = min(end, v.state.Duration)
	}
	id := v.player.PlayRange(source, end)
	if id == 0 {
		return false
	}
	v.sequence = sequencePlayback{move: id, revision: v.segments.list.Revision(), last: last, end: end}
	v.importedAudio.tail = audioTail{}
	v.sequenceStep = sequenceStep{}
	v.seekResume = false
	v.trackSeek(id, source)
	return true
}

func (v *Preview) updateSequencePlayback() {
	p := v.sequence
	if p.move == 0 {
		if p.ended && p.revision != v.segments.list.Revision() {
			v.sequence = sequencePlayback{}
		}
		return
	}
	if !v.controlsAvailable() || v.player.RangeEnd() != p.end {
		v.sequence = sequencePlayback{}
		return
	}
	if p.revision != v.segments.list.Revision() || v.state.CompletedMove >= p.move && v.state.ControlError != "" {
		v.sequence = sequencePlayback{}
		v.player.SetPaused(true)
		return
	}
	if v.state.CompletedMove < p.move || v.state.RangeEnd != p.end || v.state.Moving || v.state.Seeking || !v.state.EOF || !v.state.Paused || !v.player.Paused() {
		return
	}
	v.syncTimeline()
	next := p.last + 1
	if next < v.timeline.index.Len() && v.startSequenceClip(next, v.timeline.index.At(next).SourceStart) {
		return
	}
	if next == v.timeline.index.Len() && v.timelineDuration() > v.timeline.index.Duration() {
		v.setAudioTail(v.timeline.index.Duration(), true, time.Now())
		return
	}
	v.sequence = sequencePlayback{revision: p.revision, ended: next == v.timeline.index.Len()}
}

func (v *Preview) editorTimelinePosition() (time.Duration, bool) {
	if v.inAudioTail() {
		return v.importedAudio.tail.at(time.Now(), v.timelineDuration()), true
	}
	if v.sequence.ended {
		return v.timeline.index.Duration(), true
	}
	at, _, ok := v.timeline.index.TimelineTime(v.cursorPosition())
	return at, ok
}

func (v *Preview) stepEditor(direction int) {
	if !v.controlsAvailable() || v.player.Moving() || v.state.Seeking {
		return
	}
	v.syncTimeline()
	if v.inAudioTail() {
		v.stepAudioTail(direction)
		return
	}
	if v.timeline.index.Len() == 0 {
		return
	}
	source := v.cursorPosition()
	_, clip, inside := v.timeline.index.TimelineTime(source)
	if v.sequence.ended {
		if direction > 0 {
			return
		}
		clip, inside = v.timeline.index.Len()-1, true
	}
	if v.segments.list.WholeSource() && v.timelineDuration() == v.timeline.index.Duration() || !inside {
		v.Step(direction)
		return
	}
	v.clearSequencePlayback()
	v.seekFinish, v.seekResume = 0, false
	step := sequenceStep{revision: v.segments.list.Revision(), clip: clip, direction: direction, origin: source}
	if direction < 0 && source == v.timeline.index.At(clip).SourceStart {
		v.player.SetPaused(true)
		v.stepIntoNeighbor(step)
		return
	}
	step.move = v.player.Step(direction)
	if step.move != 0 {
		v.sequenceStep = step
	} else if direction > 0 && v.state.EOF {
		v.stepIntoNeighbor(step)
	}
}

func (v *Preview) stepIntoNeighbor(step sequenceStep) {
	next := step.clip + step.direction
	if next < 0 || next >= v.timeline.index.Len() {
		if next >= v.timeline.index.Len() && v.timelineDuration() > v.timeline.index.Duration() {
			v.setAudioTail(v.timeline.index.Duration(), false, time.Now())
			return
		}
		if v.state.Position == step.origin {
			return
		}
		step.phase, step.move = stepLanding, v.player.Seek(step.origin)
	} else {
		clip := v.timeline.index.At(next)
		if v.state.Position >= clip.SourceStart && v.state.Position < clip.SourceEnd {
			return
		}
		if step.direction > 0 {
			step.phase, step.move = stepLanding, v.player.Seek(clip.SourceStart)
		} else {
			step.phase, step.out, step.move = stepBeforeOut, clip.SourceEnd, v.player.Seek(clip.SourceEnd)
		}
	}
	if step.move != 0 {
		v.sequenceStep = step
	}
}

func (v *Preview) updateSequenceStep() {
	step := v.sequenceStep
	if step.move == 0 {
		return
	}
	if !v.controlsAvailable() || step.revision != v.segments.list.Revision() {
		v.sequenceStep = sequenceStep{}
		return
	}
	if v.state.CompletedMove < step.move || v.state.Moving || v.state.Seeking {
		return
	}
	v.sequenceStep = sequenceStep{}
	if v.state.ControlError != "" {
		return
	}
	switch step.phase {
	case stepInClip:
		clip := v.timeline.index.At(step.clip)
		if v.state.Position < clip.SourceStart || v.state.Position >= clip.SourceEnd {
			v.stepIntoNeighbor(step)
		}
	case stepBeforeOut:
		if v.state.Position >= step.out {
			step.phase, step.move = stepLanding, v.player.Step(-1)
			if step.move != 0 {
				v.sequenceStep = step
			}
		}
	}
}
