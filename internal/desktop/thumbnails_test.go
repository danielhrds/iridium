package desktop

import (
	"context"
	"slices"
	"testing"
	"time"
)

func TestThumbnailReplacementRetainsVisibleDecode(t *testing.T) {
	const at = time.Second
	for _, test := range []struct {
		name   string
		source uint64
		times  []time.Duration
		queued []time.Duration
		keep   bool
	}{
		{name: "overlap", source: 1, times: []time.Duration{0, at, 2 * at}, queued: []time.Duration{0, 2 * at}, keep: true},
		{name: "only active", source: 1, times: []time.Duration{at}, keep: true},
		{name: "offscreen", source: 1, times: []time.Duration{2 * at}, queued: []time.Duration{2 * at}},
		{name: "new source", source: 2, times: []time.Duration{at}, queued: []time.Duration{at}},
	} {
		t.Run(test.name, func(t *testing.T) {
			pending, cancelPending := context.WithCancel(context.Background())
			active, cancelActive := context.WithCancel(context.Background())
			worker := thumbnailWorker{
				requests: make(chan thumbnailBatch, 1),
				cancel:   cancelPending,
				active:   thumbnailDecode{source: 1, path: "source.mp4", at: at, cancel: cancelActive},
			}
			t.Cleanup(worker.stopBatch)
			worker.requests <- thumbnailBatch{ctx: pending, source: 1, times: []time.Duration{3 * at}}
			worker.replace(test.source, "source.mp4", 0, "", test.times)

			if pending.Err() == nil || (active.Err() == nil) != test.keep {
				t.Fatalf("unexpected cancellation: pending=%v active=%v", pending.Err(), active.Err())
			}
			select {
			case batch := <-worker.requests:
				if !slices.Equal(batch.times, test.queued) || batch.source != test.source || batch.ctx.Err() != nil {
					t.Fatalf("unexpected replacement: %+v", batch)
				}
			default:
				if len(test.queued) != 0 {
					t.Fatal("missing replacement batch")
				}
			}
			worker.stopBatch()
			if active.Err() == nil {
				t.Fatal("stopping thumbnails kept the active decode")
			}
		})
	}
}
