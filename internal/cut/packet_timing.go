package cut

import (
	"errors"
	"fmt"
	"math"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/probe"
)

type packetTransform struct {
	sourceBase, intermediateBase, outputBase domain.Rational
	sourceShift, offset                      int64
}

func (t packetTransform) project(ticks int64) (int64, error) {
	if t.sourceShift > 0 && ticks < math.MinInt64+t.sourceShift || t.sourceShift < 0 && ticks > math.MaxInt64+t.sourceShift {
		return 0, domain.ErrTimeOverflow
	}
	ticks, err := domain.RescaleTicks(ticks-t.sourceShift, t.sourceBase, t.intermediateBase)
	if err != nil {
		return 0, err
	}
	if t.offset > 0 && ticks > math.MaxInt64-t.offset || t.offset < 0 && ticks < math.MinInt64-t.offset {
		return 0, domain.ErrTimeOverflow
	}
	return domain.RescaleTicks(ticks+t.offset, t.intermediateBase, t.outputBase)
}

func (t packetTransform) verify(expected packetRecord, actual probe.Packet, storedDTS bool) error {
	digest, err := decodePacketHash(actual.Hash)
	if err != nil || digest != expected.hash {
		return errors.New("packet content or order differs from source")
	}
	pts, err := t.project(expected.pts)
	if err != nil {
		return err
	}
	if actual.PTS == nil {
		return errors.New("packet is missing presentation timing")
	}
	if *actual.PTS != pts {
		return fmt.Errorf("packet presentation timing changed: got %d, expected %d", *actual.PTS, pts)
	}
	if storedDTS {
		dts, err := t.project(expected.dts)
		if err != nil {
			return err
		}
		if actual.DTS == nil || *actual.DTS != dts {
			return errors.New("packet decode timing changed")
		}
	}
	return nil
}

func ticksWithin(a, b, tolerance int64) bool {
	if a > b {
		return uint64(a)-uint64(b) <= uint64(tolerance)
	}
	return uint64(b)-uint64(a) <= uint64(tolerance)
}

// MP4 derives interior sample durations from adjacent decode timestamps.
func (r *packetReferences) matchesMP4DecodeDuration(part, stream, index int, transform packetTransform, actual probe.Packet) (bool, error) {
	if int64(index)+1 >= r.spans[part][stream].count {
		return false, nil
	}
	next, err := r.packet(part, stream, index+1)
	if err != nil {
		return false, err
	}
	nextDTS, err := transform.project(next.dts)
	if err != nil {
		return false, err
	}
	dts := *actual.DTS
	return nextDTS > dts && uint64(nextDTS)-uint64(dts) == uint64(*actual.Duration), nil
}

func (p *JoinPlan) packetTransform(parts []joinedPart, part, stream int, outputBase domain.Rational) (packetTransform, error) {
	source := p.parts[part].streams[stream]
	intermediate := *parts[part].metadata.Streams[stream].TimeBase
	offset, err := sourceTicks(parts[part].offset-parts[part].origin, intermediate)
	return packetTransform{sourceBase: *source.metadata.TimeBase, intermediateBase: intermediate, outputBase: outputBase, sourceShift: source.shift, offset: offset}, err
}

func (p *JoinPlan) verifyPacket(references *packetReferences, parts []joinedPart, part, stream, index int, actual probe.Packet, outputBase domain.Rational) (time.Duration, error) {
	reference, err := references.packet(part, stream, index)
	if err != nil {
		return 0, err
	}
	transform, err := p.packetTransform(parts, part, stream, outputBase)
	if err != nil {
		return 0, err
	}
	source := p.parts[part].streams[stream]
	mp4 := p.parts[part].request.Settings.Container == domain.MP4
	if err := transform.verify(reference, actual, mp4 || source.metadata.Audio != nil); err != nil {
		return 0, err
	}
	if err := verifyAudioPresentation(p.parts[part], stream, transform, reference, actual); err != nil {
		return 0, err
	}
	if !mp4 && source.metadata.Video != nil {
		return 0, nil
	}
	duration, err := domain.RescaleTicks(reference.duration, transform.sourceBase, outputBase)
	if err != nil {
		return 0, err
	}
	durationTolerance := int64(0)
	if !mp4 {
		durationTolerance = 1
	}
	if ticksWithin(*actual.Duration, duration, durationTolerance) {
		return 0, nil
	}
	if mp4 {
		matches, err := references.matchesMP4DecodeDuration(part, stream, index, transform, actual)
		if matches || err != nil {
			return 0, err
		}
	}
	if !mp4 || reference.pts != references.spans[part][stream].maxPTS {
		return 0, errors.New("packet duration timing changed")
	}
	if part+1 < len(parts) {
		next, err := references.packet(part+1, stream, 0)
		if err != nil {
			return 0, err
		}
		nextTransform, err := p.packetTransform(parts, part+1, stream, outputBase)
		if err != nil {
			return 0, err
		}
		nextPTS, err := nextTransform.project(next.pts)
		if err != nil {
			return 0, err
		}
		if nextPTS > *actual.PTS && nextPTS-*actual.PTS > duration && *actual.Duration == nextPTS-*actual.PTS {
			end, err := timestampDuration(domain.Timestamp{Ticks: nextPTS, TimeBase: outputBase})
			return end, err
		}
	}
	if source.metadata.Audio != nil && *actual.Duration < duration {
		end, err := sourceTicks(p.parts[part].end+p.parts[part].origin, transform.sourceBase)
		if err != nil {
			return 0, err
		}
		requestedEnd, err := transform.project(end)
		if err != nil {
			return 0, err
		}
		if *actual.PTS+*actual.Duration >= requestedEnd-1 {
			return 0, nil
		}
	}
	return 0, fmt.Errorf("packet duration timing changed from %d to %d ticks", duration, *actual.Duration)
}

func verifyAudioPresentation(plan *TrimPlan, stream int, transform packetTransform, reference packetRecord, actual probe.Packet) error {
	audio := plan.streams[stream].metadata.Audio
	if audio == nil {
		return nil
	}
	skip, discard, err := packetAudioDiscard(actual)
	if err != nil {
		return err
	}
	if skip == reference.skip && discard == reference.discard {
		return nil
	}
	if skip < reference.skip || discard < reference.discard {
		return errors.New("audio presentation exposes source priming or padding")
	}
	if audio.SampleRate == nil || *audio.SampleRate <= 0 {
		return errors.New("audio discard validation requires the source sample rate")
	}
	start, err := transform.project(plan.streams[stream].shift)
	if err != nil {
		return err
	}
	endTicks, err := sourceTicks(plan.end+plan.origin, transform.sourceBase)
	if err != nil {
		return err
	}
	end, err := transform.project(endTicks)
	if err != nil {
		return err
	}
	packetEnd, err := transform.project(reference.pts + reference.duration)
	if err != nil {
		return err
	}
	samples := domain.Rational{Numerator: 1, Denominator: *audio.SampleRate}
	head, err := domain.RescaleTicks(max(int64(0), start-*actual.PTS), transform.outputBase, samples)
	if err != nil {
		return err
	}
	tail, err := domain.RescaleTicks(max(int64(0), packetEnd-end), transform.outputBase, samples)
	if err != nil {
		return err
	}
	if skip-reference.skip > head || discard-reference.discard > tail {
		return errors.New("audio presentation discards samples inside the requested interval")
	}
	return nil
}
