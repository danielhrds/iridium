package desktop

import (
	"context"
	"math"
	"math/bits"
	"time"

	"video-editor/internal/editing"
	"video-editor/internal/ffmpeg"
	"video-editor/internal/mediatools"
)

const (
	maxTimelineThumbnails         = 32
	DefaultThumbnailCacheCapacity = 128
	MaxThumbnailCacheCapacity     = 512
)

type thumbnailSlot struct {
	clip               int
	start, end, source time.Duration
}

func timelineThumbnailSlots(slots []thumbnailSlot, timeline *editing.Timeline, start, span time.Duration, columns int) []thumbnailSlot {
	slots = slots[:0]
	if span <= 0 || columns <= 0 {
		return slots
	}
	// A finer level keeps the coarser grid's sample times and inserts new ones.
	// Leave one slot for the partial cell at the left edge.
	minimum := (span-1)/time.Duration(min(columns, maxTimelineThumbnails-1)) + 1
	power := bits.Len64(uint64(minimum - 1))
	step := time.Duration(math.MaxInt64)
	if power < 63 {
		step = time.Duration(1) << power
	}
	for cell := start / step * step; cell < start+span; {
		end := cell + min(step, timeline.Duration()-cell)
		if end <= cell {
			break
		}
		middle := cell + (end-cell)/2
		if _, index, ok := timeline.SourceTime(middle); ok {
			clip := timeline.At(index)
			from, to := max(cell, clip.Start), min(end, clip.End)
			if from < start+span && to > start {
				slots = append(slots, thumbnailSlot{clip: index, start: from, end: to, source: clip.SourceStart + (from - clip.Start)})
			}
		}
		cell = end
	}
	return slots
}

type thumbnailBatch struct {
	ctx    context.Context
	source uint64
	path   string
	stream int
	times  []time.Duration
}

type thumbnailResult struct {
	source uint64
	at     time.Duration
	pixels []byte
}

// The render thread is the sole producer. There is one running batch and one replacement.
type thumbnailWorker struct {
	requests chan thumbnailBatch
	results  chan thumbnailResult
	done     chan struct{}
	cancel   context.CancelFunc
}

func newThumbnailWorker(ffmpegPath string, wake func()) *thumbnailWorker {
	w := &thumbnailWorker{
		requests: make(chan thumbnailBatch, 1),
		results:  make(chan thumbnailResult, 2),
		done:     make(chan struct{}),
	}
	go w.run(ffmpegPath, wake)
	return w
}

func (w *thumbnailWorker) stopBatch() {
	if w.cancel != nil {
		w.cancel()
		w.cancel = nil
	}
}

func (w *thumbnailWorker) replace(source uint64, path string, stream int, times []time.Duration) {
	w.stopBatch()
	if len(times) == 0 {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	w.cancel = cancel
	select {
	case <-w.requests:
	default:
	}
	w.requests <- thumbnailBatch{ctx: ctx, source: source, path: path, stream: stream, times: times}
}

func (w *thumbnailWorker) close() {
	w.stopBatch()
	close(w.requests)
}

func (w *thumbnailWorker) run(ffmpegPath string, wake func()) {
	defer close(w.done)
	var executable string
	for batch := range w.requests {
		timer := time.NewTimer(90 * time.Millisecond)
		select {
		case <-batch.ctx.Done():
			timer.Stop()
			continue
		case <-timer.C:
		}
		if executable == "" {
			ctx, cancel := context.WithTimeout(batch.ctx, 8*time.Second)
			binary, err := mediatools.DiscoverFFmpeg(ctx, ffmpegPath)
			cancel()
			if err == nil {
				executable = binary.Path
			}
		}
		for _, at := range batch.times {
			if batch.ctx.Err() != nil {
				break
			}
			var pixels []byte
			if executable != "" {
				ctx, cancel := context.WithTimeout(batch.ctx, 8*time.Second)
				pixels, _ = ffmpeg.ReadThumbnail(ctx, executable, batch.path, batch.stream, at)
				cancel()
			}
			select {
			case <-batch.ctx.Done():
			case w.results <- thumbnailResult{source: batch.source, at: at, pixels: pixels}:
				wake()
			}
		}
	}
}
