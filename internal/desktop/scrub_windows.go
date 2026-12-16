package desktop

import "time"

// scrubRefineDelay is how long the pointer rests on one spot during a drag before the preview
// shows the exact frame there.
const scrubRefineDelay = 100 * time.Millisecond

// scrubPreview drives the preview while the editor ruler or the viewer strip is dragged. Keyframe
// seeks keep a drag fast; mpv always lands on the keyframe before the requested time, so the
// request is shifted by half a GOP to land on the keyframe nearest the pointer instead, and it is
// skipped while the frame on screen is already that close. Resting on one spot shows the exact
// frame.
type scrubPreview struct {
	shown     time.Duration // where the last drag seek puts the image, before it lands
	movedAt   time.Time
	refined   bool
	refinedAt time.Duration
	timer     *time.Timer
}

func (v *Preview) beginScrub() {
	v.clearScrubRefine()
	v.scrub.shown = v.cursorPosition()
}

// scrubTo follows a new drag target with the playhead and, when it gets the preview closer to
// the pointer, with a keyframe seek.
func (v *Preview) scrubTo(at time.Duration) {
	s := &v.scrub
	v.clearScrubRefine()
	s.movedAt = time.Now()
	s.timer = time.AfterFunc(scrubRefineDelay, requestRedraw)
	request := at
	if gop := v.scrubKeyframeInterval(); gop > 0 {
		shown := s.shown
		if !v.player.Moving() && !v.state.Seeking && v.state.HasPosition {
			shown = v.state.Position
		}
		if shown-at <= gop/2 && at-shown <= gop/2 {
			// A keyframe can land up to half a GOP from the pointer: keep the closer frame.
			v.seekTarget, v.seekPosition = at, float32(at.Seconds())
			return
		}
		request = at + gop/2
	}
	if id := v.player.SeekApproximate(request); id != 0 {
		v.trackSeek(id, at)
		s.shown = at
	}
}

// refineScrub shows the exact frame once the pointer has rested on at.
func (v *Preview) refineScrub(at time.Duration) {
	s := &v.scrub
	if s.refined || s.movedAt.IsZero() || time.Since(s.movedAt) < scrubRefineDelay {
		return
	}
	if v.Seek(at) != 0 {
		v.clearScrubRefine()
		s.refined, s.refinedAt, s.shown = true, at, at
	}
}

// scrubRefinedAt reports whether the exact frame at at was already requested by this drag.
func (v *Preview) scrubRefinedAt(at time.Duration) bool {
	return v.scrub.refined && v.scrub.refinedAt == at
}

func (v *Preview) clearScrubRefine() {
	s := &v.scrub
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	s.movedAt, s.refined, s.refinedAt = time.Time{}, false, 0
}

// scrubKeyframeInterval is the widest keyframe spacing of the media being previewed, or 0 when
// unknown or when a proxy (short GOP) is shown.
func (v *Preview) scrubKeyframeInterval() time.Duration {
	if v.proxy.using {
		return 0
	}
	return v.Source().KeyframeInterval
}
