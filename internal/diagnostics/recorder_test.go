package diagnostics

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestRecorderRetainsFixedWindow(t *testing.T) {
	r := Start()
	t.Cleanup(r.Stop)
	for i := range Window + 2 {
		r.Observe(Present, time.Duration(i))
	}
	r.AddDrops(2, 1, true)
	var scratch [Window]time.Duration
	stats := r.Summary(Present, &scratch)
	if stats.Total != Window+2 || stats.Retained != Window || stats.P50 != 257 || stats.P95 != 488 || stats.P99 != 508 {
		t.Fatalf("unexpected summary: %+v", stats)
	}
	r.Stop()
	r.Observe(Present, 0)
	if Active() != nil || r.Summary(Present, &scratch) != stats {
		t.Fatal("stopped recorder accepted a sample")
	}
	if counts := r.Counts(); counts.VideoDrops != 2 || counts.DecoderDrops != 1 || counts.Resets != 1 {
		t.Fatalf("unexpected counters: %+v", counts)
	}
}

func TestExportEventsKeepJobAndAttempt(t *testing.T) {
	r := Start()
	t.Cleanup(r.Stop)
	ctx := context.Background()
	queue := WithExport(ctx, "queue", "hevc_amf")
	direct := WithExport(ctx, "direct", "libx264")
	var workers sync.WaitGroup
	for _, job := range []context.Context{queue, direct} {
		workers.Go(func() {
			defer BeginExportStage(WithAttempt(job, 2), ExportEncode).End()
			defer BeginExportStage(WithAttempt(job, 1), ExportEncode).End()
		})
	}
	workers.Wait()
	report := r.Report()
	if report.ExportEvents != 4 || len(report.Exports) != 4 {
		t.Fatalf("unexpected export count: %d", report.ExportEvents)
	}
	jobs := make(map[uint64][]ExportEvent)
	for _, e := range report.Exports {
		jobs[e.ID] = append(jobs[e.ID], e)
	}
	if len(jobs) != 2 {
		t.Fatalf("expected two jobs, got %+v", jobs)
	}
	for _, events := range jobs {
		if len(events) != 2 || events[0].Origin != events[1].Origin || events[0].Encoder != events[1].Encoder ||
			events[0].Attempt != 1 || events[1].Attempt != 2 {
			t.Fatalf("events lost their attribution: %+v", events)
		}
	}
}

func BenchmarkRecorder(b *testing.B) {
	for _, active := range []bool{false, true} {
		name := "disabled"
		var r *Recorder
		if active {
			name = "enabled"
			r = new(Recorder)
		}
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if r != nil {
					start := time.Now()
					for stage := FrameSetup; stage <= PresentInterval; stage++ {
						r.Observe(stage, time.Since(start))
					}
				}
			}
		})
	}
}
