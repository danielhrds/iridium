package desktop

import (
	"context"
	"math"
	"math/bits"
	"slices"
	"sync"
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

const thumbnailDebounce = 90 * time.Millisecond
const thumbnailResultSlots = 2

type thumbnailBatch struct {
	ctx         context.Context
	ready       time.Time
	source      uint64
	path        string
	stream      int
	inputFilter string
	times       []time.Duration
}

type thumbnailResult struct {
	source uint64
	at     time.Duration
	pixels []byte
}

type thumbnailDecode struct {
	source uint64
	path   string
	stream int
	at     time.Duration
	cancel context.CancelFunc
}

// The render thread is the sole producer. There is one running batch and one replacement.
type thumbnailWorker struct {
	requests chan thumbnailBatch
	results  chan thumbnailResult
	done     chan struct{}
	cancel   context.CancelFunc

	activeMu sync.Mutex
	active   thumbnailDecode
}

func newThumbnailWorker(ffmpegPath string, wake func()) *thumbnailWorker {
	w := &thumbnailWorker{
		requests: make(chan thumbnailBatch, 1),
		results:  make(chan thumbnailResult, thumbnailResultSlots),
		done:     make(chan struct{}),
	}
	go w.run(ffmpegPath, wake)
	return w
}

func (w *thumbnailWorker) cancelPending() {
	if w.cancel != nil {
		w.cancel()
		w.cancel = nil
	}
}

func (w *thumbnailWorker) cancelActiveLocked() {
	if w.active.cancel != nil {
		w.active.cancel()
		w.active = thumbnailDecode{}
	}
}

func (w *thumbnailWorker) stopBatch() {
	w.cancelPending()
	w.activeMu.Lock()
	w.cancelActiveLocked()
	w.activeMu.Unlock()
}

func (w *thumbnailWorker) replace(source uint64, path string, stream int, inputFilter string, times []time.Duration) {
	w.cancelPending()
	w.activeMu.Lock()
	active := w.active
	if active.cancel != nil {
		if active.source == source && active.path == path && active.stream == stream && slices.Contains(times, active.at) {
			times = slices.DeleteFunc(times, func(at time.Duration) bool { return at == active.at })
		} else {
			w.cancelActiveLocked()
		}
	}
	w.activeMu.Unlock()
	select {
	case <-w.requests:
	default:
	}
	if len(times) == 0 {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	w.cancel = cancel
	w.requests <- thumbnailBatch{ctx: ctx, ready: time.Now().Add(thumbnailDebounce), source: source, path: path, stream: stream, inputFilter: inputFilter, times: times}
}

func (w *thumbnailWorker) close() {
	w.stopBatch()
	close(w.requests)
}

func (w *thumbnailWorker) run(ffmpegPath string, wake func()) {
	defer close(w.done)
	var executable string
	for batch := range w.requests {
		timer := time.NewTimer(time.Until(batch.ready))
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
			if !w.decode(batch, executable, at, wake) {
				break
			}
		}
	}
}

func (w *thumbnailWorker) decode(batch thumbnailBatch, executable string, at time.Duration, wake func()) bool {
	w.activeMu.Lock()
	if batch.ctx.Err() != nil {
		w.activeMu.Unlock()
		return false
	}
	// A viewport replacement can cancel the batch while retaining its current frame.
	decode, stop := context.WithCancel(context.Background())
	w.active = thumbnailDecode{source: batch.source, path: batch.path, stream: batch.stream, at: at, cancel: stop}
	w.activeMu.Unlock()

	var pixels []byte
	if executable != "" {
		ctx, cancel := context.WithTimeout(decode, 8*time.Second)
		pixels, _ = ffmpeg.ReadThumbnail(ctx, executable, batch.path, batch.stream, batch.inputFilter, at)
		cancel()
	}
	select {
	case <-decode.Done():
	case w.results <- thumbnailResult{source: batch.source, at: at, pixels: pixels}:
		wake()
	}
	w.activeMu.Lock()
	w.active = thumbnailDecode{}
	w.activeMu.Unlock()
	stop()
	return true
}
