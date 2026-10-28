package cut

import (
	"fmt"
	"math"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/probe"
)

type timingRange struct {
	min, max time.Duration
	known    bool
}

func (r *timingRange) include(value time.Duration) {
	if !r.known {
		r.min, r.max, r.known = value, value, true
		return
	}
	r.min, r.max = min(r.min, value), max(r.max, value)
}

func (r timingRange) outside(expected timingRange, tolerance time.Duration) bool {
	if !r.known || !expected.known {
		return false
	}
	// Unsigned differences also represent distances spanning negative timestamps.
	return r.min < expected.min && uint64(expected.min)-uint64(r.min) > uint64(tolerance) ||
		r.max > expected.max && uint64(r.max)-uint64(expected.max) > uint64(tolerance)
}

func (r timingRange) covers(expected timingRange, tolerance time.Duration) bool {
	if !r.known || !expected.known {
		return false
	}
	return !(r.min > expected.min && uint64(r.min)-uint64(expected.min) > uint64(tolerance) ||
		r.max < expected.max && uint64(expected.max)-uint64(r.max) > uint64(tolerance))
}

// Packet timing envelopes are bounded independently of the number of packets.
// DTS intervals permit VFR; PTS need not increase in B-frame decode order.
type packetTiming struct {
	interval, presentation, offset, duration timingRange
	lastPTS, lastDTS                         int64
	hasPTS, hasDTS                           bool
}

func (t *packetTiming) observe(packet probe.Packet, base domain.Rational) error {
	duration, err := timestampDuration(domain.Timestamp{Ticks: *packet.Duration, TimeBase: base})
	if err != nil {
		return err
	}
	t.duration.include(duration)
	difference := func(a, b int64) (time.Duration, error) {
		if b > 0 && a < math.MinInt64+b || b < 0 && a > math.MaxInt64+b {
			return 0, domain.ErrTimeOverflow
		}
		return timestampDuration(domain.Timestamp{Ticks: a - b, TimeBase: base})
	}
	if t.hasPTS {
		interval, err := difference(*packet.PTS, t.lastPTS)
		if err != nil {
			return err
		}
		t.presentation.include(interval)
	}
	t.lastPTS, t.hasPTS = *packet.PTS, true
	if packet.DTS == nil {
		t.hasDTS = false
		return nil
	}
	offset, err := difference(*packet.PTS, *packet.DTS)
	if err != nil {
		return err
	}
	t.offset.include(offset)
	if t.hasDTS {
		interval, err := difference(*packet.DTS, t.lastDTS)
		if err != nil {
			return err
		}
		t.interval.include(interval)
	}
	t.lastDTS, t.hasDTS = *packet.DTS, true
	return nil
}

func (t packetTiming) check(expected packetTiming, tolerance time.Duration, audio, storedDTS bool) error {
	for _, metric := range []struct {
		name     string
		observed timingRange
		expected timingRange
		needsDTS bool
	}{{"presentation interval", t.presentation, expected.presentation, false}, {"decode interval", t.interval, expected.interval, true}, {"presentation offset", t.offset, expected.offset, true}} {
		// Matroska video DTS are reconstructed, especially around B-frame joins.
		if !storedDTS && metric.needsDTS {
			continue
		}
		if metric.observed.outside(metric.expected, tolerance) {
			return fmt.Errorf("%s outside source range [%s, %s]: observed [%s, %s]", metric.name, metric.expected.min, metric.expected.max, metric.observed.min, metric.observed.max)
		}
	}
	// Video sample durations may include a separately verified hold at an MP4 join.
	if audio && t.duration.outside(expected.duration, tolerance) {
		return fmt.Errorf("audio packet duration outside source range [%s, %s]: observed [%s, %s]", expected.duration.min, expected.duration.max, t.duration.min, t.duration.max)
	}
	return nil
}
