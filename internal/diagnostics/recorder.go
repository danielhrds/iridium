// Package diagnostics collects bounded, opt-in samples from the editor.
package diagnostics

import (
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

type Stage uint8

const (
	WindowReady Stage = iota
	MediaReady
	SeekPresent
	FrameSetup
	PreviewUpdate
	VideoRender
	Widgets
	ImGui
	Submit
	Present
	PresentInterval
	RecordFrame
	ExportPrepare
	ExportReference
	ExportEncode
	ExportVerify
	ExportPublish
	ExportTotal
	stageCount
)

var stageNames = [...]string{
	"Host start to first Present", "Media to first Present", "Seek to resolved Present",
	"Frame setup", "Preview update", "Video render", "Widgets", "ImGui",
	"D3D11 submission", "Present", "Present interval", "Record frame", "Export preparation",
	"Export reference / first pass", "Export encode / stream copy",
	"Export verification", "Export publication", "Export total",
}

func (s Stage) String() string { return stageNames[s] }

const (
	Window       = 512
	ExportWindow = 128
)

type series struct {
	written atomic.Uint64
	values  [Window]atomic.Uint64
}

type Recorder struct {
	started                          time.Time
	series                           [stageCount]series
	stopped                          atomic.Bool
	videoDrops, decoderDrops, resets atomic.Uint64
	exportID                         atomic.Uint64
	exportMu                         sync.Mutex
	exports                          [ExportWindow]ExportEvent
	exportWritten                    uint64
}

var active atomic.Pointer[Recorder]

func Active() *Recorder { return active.Load() }

func Start() *Recorder {
	r := &Recorder{started: time.Now()}
	if old := active.Swap(r); old != nil {
		old.stopped.Store(true)
	}
	return r
}

func (r *Recorder) Stop() {
	active.CompareAndSwap(r, nil)
	r.stopped.Store(true)
}

func (r *Recorder) Observe(stage Stage, elapsed time.Duration) {
	if r.stopped.Load() || elapsed < 0 {
		return
	}
	s := &r.series[stage]
	index := s.written.Add(1) - 1
	// Zero identifies each slot that has never received a sample.
	s.values[index%Window].Store(uint64(elapsed) + 1)
}

func (r *Recorder) AddDrops(video, decoder uint64, reset bool) {
	r.videoDrops.Add(video)
	r.decoderDrops.Add(decoder)
	if reset {
		r.resets.Add(1)
	}
}

type Counts struct {
	VideoDrops   uint64 `json:"video_drops"`
	DecoderDrops uint64 `json:"decoder_drops"`
	Resets       uint64 `json:"counter_resets"`
}

func (r *Recorder) Counts() Counts {
	return Counts{r.videoDrops.Load(), r.decoderDrops.Load(), r.resets.Load()}
}

type Statistics struct {
	Total    uint64        `json:"total_samples"`
	Retained int           `json:"retained_samples"`
	P50      time.Duration `json:"p50_ns"`
	P95      time.Duration `json:"p95_ns"`
	P99      time.Duration `json:"p99_ns"`
}

func (s *series) samples(buffer *[Window]time.Duration) (uint64, []time.Duration) {
	end := s.written.Load()
	result := buffer[:0]
	for i := end - min(end, Window); i < end; i++ {
		if value := s.values[i%Window].Load(); value != 0 {
			result = append(result, time.Duration(value-1))
		}
	}
	return end, result
}

func summarize(total uint64, samples []time.Duration) Statistics {
	result := Statistics{Total: total, Retained: len(samples)}
	if len(samples) > 0 {
		slices.Sort(samples)
		result.P50 = samples[(len(samples)*50+99)/100-1]
		result.P95 = samples[(len(samples)*95+99)/100-1]
		result.P99 = samples[(len(samples)*99+99)/100-1]
	}
	return result
}

func (r *Recorder) Summary(stage Stage, buffer *[Window]time.Duration) Statistics {
	total, samples := r.series[stage].samples(buffer)
	return summarize(total, samples)
}

type StageReport struct {
	Stage string `json:"stage"`
	Statistics
	Samples []time.Duration `json:"samples_ns"`
}

type Report struct {
	Version      int           `json:"version"`
	StartedAt    time.Time     `json:"started_at"`
	Counts       Counts        `json:"counts"`
	Stages       []StageReport `json:"stages"`
	Exports      []ExportEvent `json:"exports"`
	ExportEvents uint64        `json:"total_export_events"`
}

func (r *Recorder) Report() Report {
	report := Report{Version: 1, StartedAt: r.started, Counts: r.Counts(), Stages: make([]StageReport, 0, stageCount)}
	var buffer [Window]time.Duration
	for stage := range stageCount {
		total, samples := r.series[stage].samples(&buffer)
		retained := slices.Clone(samples)
		report.Stages = append(report.Stages, StageReport{stage.String(), summarize(total, samples), retained})
	}
	r.exportMu.Lock()
	report.ExportEvents = r.exportWritten
	report.Exports = make([]ExportEvent, 0, min(r.exportWritten, ExportWindow))
	for i := r.exportWritten - uint64(cap(report.Exports)); i < r.exportWritten; i++ {
		report.Exports = append(report.Exports, r.exports[i%ExportWindow])
	}
	r.exportMu.Unlock()
	return report
}
