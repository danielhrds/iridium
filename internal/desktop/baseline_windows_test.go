//go:build native_smoke && preview_baseline

package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/domain"
	"video-editor/internal/playback"
)

type baselinePhase struct {
	Name                 string
	Start, End           time.Time
	Seconds              float64
	HostStart, HostEnd   baselineHostCounters
	VideoStart, VideoEnd playback.BaselineCounters
	State                playback.State
	HeapBytes            uint64
}

type baselineSeek struct {
	ID                                                              uint64
	TargetSeconds, PositionSeconds, RestartMS, ObservedCompletionMS float64
	FramePresentMS                                                  *float64 `json:",omitempty"`
}

type baselinePresent struct{ Count, EndNS uint64 }
type baselineReopen struct {
	Requested          time.Time
	RetiredMS, ReadyMS float64
}

type baselineFrame struct {
	id, afterFrame, present, presentNS uint64
	marker                             int
}

func baselineFrameMarker() (int, error) {
	var points [6]image.Point
	for bit := range points {
		points[bit] = image.Pt(16+32*bit, 16)
	}
	pixels, err := smokePixels(true, points[:])
	if err != nil {
		return -1, err
	}
	marker := 0
	for bit, pixel := range pixels {
		switch value := pixel & 255; {
		case value >= 192:
			marker |= 1 << bit
		case value > 64:
			return -1, nil
		}
	}
	return marker, nil
}

type baselineView struct {
	Player                  *playback.Player
	FrameID, FramePresentNS uint64
	Ready, Stopped          bool
	Error                   string
	ExportReady, ExportBusy bool
	ExportPath, ExportError string
	ExportBytes             int64
	ExportDuration          time.Duration
}
type baselineRequest struct {
	Action string
	Target time.Duration
	Reply  chan uint64
}
type baselineReport struct {
	Media, Layout, Error string
	PID                  int
	Phases               []baselinePhase
	Seeks                []baselineSeek
	Reopens              []baselineReopen `json:",omitempty"`
	Presents             []baselinePresent
	FinalVideo           playback.BaselineCounters
	TraceTruncated       bool
	ExportBytes          int64
	ExportDuration       time.Duration
	ExportSkipped        bool
	MarkedSeeks          bool
	MixedCycles          int
}

func TestBaselineDropCounterResets(t *testing.T) {
	if !playback.BaselineCounterRegression() {
		t.Fatal("counter increments were lost across resets")
	}
}

func TestPreviewBaseline(t *testing.T) {
	output, media := os.Getenv("VIDEO_EDITOR_BASELINE_OUTPUT"), os.Getenv("VIDEO_EDITOR_SMOKE_VIDEO")
	if output == "" || media == "" {
		t.Skip("run scripts/preview-baseline.ps1")
	}
	if os.Getenv("VIDEO_EDITOR_MPV_DLL") == "" {
		t.Fatal("missing pinned mpv DLL")
	}
	p0 := os.Getenv("VIDEO_EDITOR_BASELINE_P0") == "1"
	mixed := os.Getenv("VIDEO_EDITOR_BASELINE_MIXED") == "1"
	sustained := os.Getenv("VIDEO_EDITOR_BASELINE_SUSTAINED") == "1"
	marked := os.Getenv("VIDEO_EDITOR_BASELINE_MARKED") == "1"
	skipExport := os.Getenv("VIDEO_EDITOR_BASELINE_SKIP_EXPORT") == "1"
	exportPath := filepath.Join(filepath.Dir(output), "export.mp4")
	playTime := 30 * time.Second
	mixedTime := 15 * time.Minute
	phaseTime, warmup, seekCount := 5*time.Second, 3*time.Second, 32
	if os.Getenv("VIDEO_EDITOR_BASELINE_QUICK") == "1" {
		playTime = 3 * time.Second
		mixedTime = 12 * time.Second
		phaseTime = 2 * time.Second
		warmup = time.Second
		seekCount = 4
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var view atomic.Value
	view.Store(baselineView{})
	requests := make(chan baselineRequest, 1)
	report := baselineReport{Media: media, PID: os.Getpid(), Layout: "960x640 host; fixed 620x580 preview with transport/selection; 300x580 source metadata", Phases: make([]baselinePhase, 0, 5), Seeks: make([]baselineSeek, 0, seekCount), Presents: make([]baselinePresent, 0, 16384)}
	report.ExportSkipped = skipExport || sustained
	report.MarkedSeeks = marked
	if p0 {
		report.Layout = "960x640 host; 620x580 preview with transport/selection; source, segments and export panels; resize-only phase alternates 800x600 and 1200x800"
	}
	if mixed {
		report.Layout = "Full editor; resize-only phase alternates 800x600 and 1200x800"
	}
	command := func(action string, target time.Duration) (uint64, error) {
		deadline := time.NewTimer(12 * time.Second)
		defer deadline.Stop()
		reply := make(chan uint64, 1)
		select {
		case requests <- baselineRequest{Action: action, Target: target, Reply: reply}:
		case <-deadline.C:
			return 0, fmt.Errorf("baseline command %s could not be queued", action)
		case <-ctx.Done():
			return 0, ctx.Err()
		}
		smokeWake()
		select {
		case id := <-reply:
			return id, nil
		case <-deadline.C:
			return 0, fmt.Errorf("baseline command %s did not receive a reply", action)
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	waitFor := func(timeout time.Duration, predicate func(baselineView) bool) error {
		deadline := time.NewTimer(timeout)
		defer deadline.Stop()
		tick := time.NewTicker(5 * time.Millisecond)
		defer tick.Stop()
		for {
			s := view.Load().(baselineView)
			if s.Error != "" {
				return errors.New(s.Error)
			}
			if s.ExportError != "" {
				return errors.New(s.ExportError)
			}
			if s.Player != nil && s.Player.Snapshot().Error != "" {
				return errors.New(s.Player.Snapshot().Error)
			}
			if predicate(s) {
				return nil
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-deadline.C:
				return errors.New("baseline operation timed out")
			case <-tick.C:
			}
		}
	}
	wait := func(predicate func(baselineView) bool) error {
		return waitFor(12*time.Second, predicate)
	}
	hold := func(duration time.Duration) error {
		timer := time.NewTimer(duration)
		defer timer.Stop()
		select {
		case <-timer.C:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	measure := func(name string, work func() error) error {
		if err := hold(750 * time.Millisecond); err != nil {
			return err
		}
		p := baselinePhase{Name: name, HostStart: readBaselineHost(), VideoStart: playback.ReadBaselineCounters(), Start: time.Now().UTC()}
		t.Logf("starting %s at %s", name, p.Start.Format(time.RFC3339Nano))
		start := time.Now()
		if err := work(); err != nil {
			return err
		}
		p.Seconds = time.Since(start).Seconds()
		p.End = time.Now().UTC()
		p.HostEnd, p.VideoEnd = readBaselineHost(), playback.ReadBaselineCounters()
		if player := view.Load().(baselineView).Player; player != nil {
			p.State = player.Snapshot()
		}
		var memory runtime.MemStats
		runtime.ReadMemStats(&memory)
		p.HeapBytes = memory.HeapAlloc
		report.Phases = append(report.Phases, p)
		t.Logf("completed %s in %.2fs", name, p.Seconds)
		return nil
	}
	phase := func(name string, duration time.Duration) error {
		return measure(name, func() error { return hold(duration) })
	}
	seek := func(player *playback.Player, target time.Duration, sampleFrame bool) (baselineSeek, error) {
		start := time.Now()
		action := "seek"
		if sampleFrame {
			action = "marked-seek"
		}
		id, err := command(action, target)
		if err != nil {
			return baselineSeek{}, err
		}
		if id == 0 {
			return baselineSeek{}, errors.New("seek rejected")
		}
		if err := wait(func(baselineView) bool {
			state := player.Snapshot()
			return state.CompletedMove == id && !state.Moving && !state.Seeking
		}); err != nil {
			return baselineSeek{}, err
		}
		elapsed := time.Since(start)
		state, counts := player.Snapshot(), playback.ReadBaselineCounters()
		if state.ControlError != "" {
			return baselineSeek{}, errors.New(state.ControlError)
		}
		if absTime(state.Position-target) > 50*time.Millisecond {
			return baselineSeek{}, fmt.Errorf("seek %d missed target: %s vs %s", id, state.Position, target)
		}
		if counts.SeekID != id || counts.SeekRestartNS < counts.SeekSentNS {
			return baselineSeek{}, errors.New("missing correlated playback-restart event")
		}
		result := baselineSeek{ID: id, TargetSeconds: target.Seconds(), PositionSeconds: state.Position.Seconds(),
			RestartMS: float64(counts.SeekRestartNS-counts.SeekSentNS) / 1e6, ObservedCompletionMS: float64(elapsed) / 1e6}
		if sampleFrame {
			deadline := time.Now().Add(500 * time.Millisecond)
			for {
				s := view.Load().(baselineView)
				if s.FrameID == id && s.FramePresentNS > counts.SeekSentNS {
					ms := float64(s.FramePresentNS-counts.SeekSentNS) / 1e6
					result.FramePresentMS = &ms
					break
				}
				if time.Now().After(deadline) {
					break
				}
				if err := hold(5 * time.Millisecond); err != nil {
					return result, err
				}
			}
		}
		return result, nil
	}
	runMixed := func(player *playback.Player) error {
		if _, err := command("begin-mixed", 0); err != nil {
			return err
		}
		if err := measure("mixed-audio", func() error {
			start := time.Now()
			for cycle := 0; time.Since(start) < mixedTime; cycle++ {
				target := player.Snapshot().Duration * time.Duration(5+(cycle*37)%65) / 100
				if _, err := seek(player, target, false); err != nil {
					return err
				}
				if id, err := command("crop", 0); err != nil || id == 0 {
					return errors.Join(err, errors.New("mixed crop unavailable"))
				}
				if _, err := command("play", 0); err != nil {
					return err
				}
				if err := wait(func(baselineView) bool { return !player.Snapshot().Paused }); err != nil {
					return err
				}
				if err := hold(5 * time.Second); err != nil {
					return err
				}
				if player.Snapshot().Paused || player.Snapshot().EOF {
					return errors.New("mixed playback stopped early")
				}
				if !playback.ReadBaselineCounters().AudioActive {
					return errors.New("mixed playback did not activate an audio device")
				}
				if _, err := command("pause", 0); err != nil {
					return err
				}
				if err := wait(func(baselineView) bool { return player.Snapshot().Paused }); err != nil {
					return err
				}
				report.MixedCycles++
			}
			return nil
		}); err != nil {
			return err
		}
		return phase("paused-after-mixed", phaseTime)
	}
	unload := func(player *playback.Player) error {
		if _, err := command("stop", 0); err != nil {
			return err
		}
		if err := wait(func(s baselineView) bool { return s.Stopped }); err != nil {
			return err
		}
		select {
		case <-player.Done():
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(12 * time.Second):
			return errors.New("player survived unload")
		}
		return phase("unloaded-device-alive", phaseTime)
	}
	done := make(chan error, 1)
	go func() {
		run := func() error {
			resources := filepath.Join(filepath.Dir(output), "resources.jsonl")
			if err := wait(func(baselineView) bool {
				info, err := os.Stat(resources)
				return err == nil && info.Size() > 0 && readBaselineHost().Presents >= 3
			}); err != nil {
				return err
			}
			if err := phase("idle", phaseTime); err != nil {
				return err
			}
			if _, err := command("open", 0); err != nil {
				return err
			}
			if err := wait(func(s baselineView) bool {
				return s.Ready && s.Player.Snapshot().Seekable && !s.Player.Snapshot().Paused
			}); err != nil {
				return err
			}
			player := view.Load().(baselineView).Player
			if player.Snapshot().Duration < playTime+5*time.Second {
				return errors.New("source is too short for uninterrupted playback phase")
			}
			if _, err := command("pause", 0); err != nil {
				return err
			}
			if err := wait(func(s baselineView) bool { return s.Player.Snapshot().Paused }); err != nil {
				return err
			}
			if err := phase("loaded-paused", phaseTime); err != nil {
				return err
			}
			if sustained {
				if err := runMixed(player); err != nil {
					return err
				}
				return unload(player)
			}
			if _, err := command("play", 0); err != nil {
				return err
			}
			if err := wait(func(s baselineView) bool { return !s.Player.Snapshot().Paused }); err != nil {
				return err
			}
			if err := hold(warmup); err != nil {
				return err
			}
			if err := phase("playback", playTime); err != nil {
				return err
			}
			if player.Snapshot().EOF || player.Snapshot().Paused {
				return errors.New("playback phase reached EOF or unexpectedly paused")
			}
			if _, err := command("pause", 0); err != nil {
				return err
			}
			if err := wait(func(s baselineView) bool { return s.Player.Snapshot().Paused }); err != nil {
				return err
			}
			if err := phase("paused-after-playback", phaseTime); err != nil {
				return err
			}
			for i := 0; i < seekCount; i++ {
				target := player.Snapshot().Duration * time.Duration(5+(i*37)%90) / 100
				if marked {
					target = time.Duration(5+(i*19)%34)*time.Second + 500*time.Millisecond
				}
				result, err := seek(player, target, marked)
				if err != nil {
					return err
				}
				report.Seeks = append(report.Seeks, result)
			}
			if p0 {
				if err := phase("paused-before-reopen", phaseTime); err != nil {
					return err
				}
				cycles := 12
				if os.Getenv("VIDEO_EDITOR_BASELINE_QUICK") == "1" {
					cycles = 2
				}
				reopenCycles := cycles
				if value := os.Getenv("VIDEO_EDITOR_BASELINE_REOPEN_CYCLES"); value != "" {
					var err error
					reopenCycles, err = strconv.Atoi(value)
					if err != nil || reopenCycles < 1 || reopenCycles > 128 {
						return errors.New("reopen cycle count must be between 1 and 128")
					}
				}
				if err := measure("reopen-only", func() error {
					for range reopenCycles {
						old := player
						start := time.Now()
						if _, err := command("open", 0); err != nil {
							return err
						}
						var retired time.Time
						if err := wait(func(s baselineView) bool {
							if retired.IsZero() {
								select {
								case <-old.Done():
									retired = time.Now()
								default:
								}
							}
							return s.Ready && s.Player != old
						}); err != nil {
							return err
						}
						if retired.IsZero() {
							return errors.New("new preview became ready before the old player retired")
						}
						report.Reopens = append(report.Reopens, baselineReopen{
							Requested: start.UTC(),
							RetiredMS: float64(retired.Sub(start)) / float64(time.Millisecond),
							ReadyMS:   float64(time.Since(start)) / float64(time.Millisecond),
						})
						player = view.Load().(baselineView).Player
						if _, err := command("pause", 0); err != nil {
							return err
						}
						if err := wait(func(s baselineView) bool { return s.Player.Snapshot().Paused }); err != nil {
							return err
						}
						if err := hold(250 * time.Millisecond); err != nil {
							return err
						}
					}
					return nil
				}); err != nil {
					return err
				}
				if err := phase("paused-after-reopen", phaseTime); err != nil {
					return err
				}
				if err := measure("resize-only", func() error {
					for index := range cycles * 4 {
						action := "resize-small"
						if index%2 == 1 {
							action = "resize-large"
						}
						if _, err := command(action, 0); err != nil {
							return err
						}
						if err := hold(125 * time.Millisecond); err != nil {
							return err
						}
					}
					return nil
				}); err != nil {
					return err
				}
				if err := phase("paused-after-resize", phaseTime); err != nil {
					return err
				}
				if !skipExport {
					if err := measure("export-60fps-20mb", func() error {
						if _, err := command("prepare-export", 0); err != nil {
							return err
						}
						if err := wait(func(s baselineView) bool { return s.ExportReady && !s.ExportBusy }); err != nil {
							return err
						}
						if _, err := command("export", 0); err != nil {
							return err
						}
						if err := waitFor(3*time.Minute, func(s baselineView) bool { return !s.ExportBusy && s.ExportPath == exportPath }); err != nil {
							return err
						}
						s := view.Load().(baselineView)
						if s.ExportBytes <= 0 || s.ExportBytes > 20_000_000 {
							return errors.New("export exceeded the 20 MB limit")
						}
						report.ExportBytes = s.ExportBytes
						report.ExportDuration = s.ExportDuration
						return nil
					}); err != nil {
						return err
					}
					if err := phase("paused-after-export", phaseTime); err != nil {
						return err
					}
				}
			}
			return unload(player)
		}
		err := run()
		closeBaselineHost()
		done <- err
	}()
	tracePresents := true
	appendPresent := func(s baselineHostCounters) {
		if !tracePresents || s.Presents == 0 || (len(report.Presents) > 0 && report.Presents[len(report.Presents)-1].Count == s.Presents) {
			return
		}
		if len(report.Presents) >= 16384 {
			report.TraceTruncated = true
			return
		}
		report.Presents = append(report.Presents, baselinePresent{s.Presents, s.LastPresentNS})
	}
	shown := false
	var frame baselineFrame
	var frameErr error
	runErr := RunVideo(VideoOptions{LibraryPath: os.Getenv("VIDEO_EDITOR_MPV_DLL"), FFprobePath: os.Getenv("VIDEO_EDITOR_FFPROBE_PATH"), FFmpegPath: os.Getenv("VIDEO_EDITOR_FFMPEG_PATH")}, func(v *Preview) {
		if !shown {
			smokeWindow(2, 0, 0)
			smokeFocus(true)
			shown = true
		}
		var host baselineHostCounters
		if tracePresents {
			host = readBaselineHost()
			appendPresent(host)
		}
		if frame.present != 0 && host.Presents == frame.present {
			frame.presentNS = host.LastPresentNS
		}
		select {
		case request := <-requests:
			var id uint64
			switch request.Action {
			case "open":
				v.Open(media)
			case "pause":
				v.player.SetPaused(true)
			case "play":
				v.player.SetPaused(false)
			case "seek":
				id = v.Seek(request.Target)
			case "marked-seek":
				id = v.Seek(request.Target)
				frame = baselineFrame{id: id, afterFrame: v.frames, marker: int(request.Target / time.Second)}
			case "begin-mixed":
				tracePresents = false
				frame = baselineFrame{}
			case "crop":
				if v.crop.sourceKnown && v.crop.width >= 16 && v.crop.height >= 16 {
					v.crop.enabled = true
					v.crop.applied = !v.crop.applied
					v.crop.area = cropRect{Left: v.crop.width / 8, Top: v.crop.height / 16, Right: v.crop.width, Bottom: v.crop.height}
					v.visualChanged()
					id = 1
				}
			case "stop":
				v.player.Stop()
			case "resize-small":
				smokeWindow(0, 800, 600)
			case "resize-large":
				smokeWindow(0, 1200, 800)
			case "prepare-export":
				v.setExportMode(domain.Reencode)
				v.encoding.initialize()
				v.encoding.fps, v.encoding.limitSize, v.encoding.sizePresetMB = 60, true, 20
				v.encodeSettingsChanged()
				v.prepareEncode(true)
			case "export":
				v.startEncode(exportPath)
			}
			if request.Reply != nil {
				request.Reply <- id
			}
		default:
		}
		if frame.id != 0 && frame.present == 0 && v.submitted && v.frames > frame.afterFrame {
			marker, err := baselineFrameMarker()
			if err != nil {
				frameErr, frame = err, baselineFrame{}
			} else if marker == frame.marker {
				frame.present = host.Presents + 1
				smokeWake()
			}
		}
		if mixed {
			v.DrawEditor()
		} else {
			imgui.SetNextWindowPos(imgui.Vec2{X: 10, Y: 10})
			imgui.SetNextWindowSize(imgui.Vec2{X: 620, Y: 580})
			imgui.BeginV("Preview", nil, imgui.WindowFlagsNoResize|imgui.WindowFlagsNoMove)
			v.DrawTransport()
			v.DrawSelection()
			v.Draw()
			imgui.End()
			imgui.SetNextWindowPos(imgui.Vec2{X: 640, Y: 10})
			sourceHeight := float32(580)
			if p0 {
				sourceHeight = 160
			}
			imgui.SetNextWindowSize(imgui.Vec2{X: 300, Y: sourceHeight})
			imgui.BeginV("Source", nil, imgui.WindowFlagsNoResize|imgui.WindowFlagsNoMove)
			v.DrawSource()
			imgui.End()
			if p0 {
				imgui.SetNextWindowPos(imgui.Vec2{X: 640, Y: 180})
				imgui.SetNextWindowSize(imgui.Vec2{X: 300, Y: 160})
				imgui.Begin("Segments")
				v.DrawSegments()
				imgui.End()
				imgui.SetNextWindowPos(imgui.Vec2{X: 640, Y: 350})
				imgui.SetNextWindowSize(imgui.Vec2{X: 300, Y: 240})
				imgui.Begin("Export")
				v.DrawCutAnalysis()
				imgui.End()
			}
		}
		s := baselineView{Player: v.player, Ready: v.controlsAvailable(), Stopped: v.stopped}
		s.FrameID, s.FramePresentNS = frame.id, frame.presentNS
		if v.encoding.worker != nil {
			state := v.encoding.worker.Snapshot()
			s.ExportReady, s.ExportBusy = state.Plan != nil, state.Busy
			s.ExportPath, s.ExportError, s.ExportBytes = state.Result.Path, state.Error, state.Result.Bytes
			s.ExportDuration = state.Result.Duration
		}
		if v.failure != nil {
			s.Error = v.failure.Error()
		}
		if frameErr != nil {
			s.Error = frameErr.Error()
		}
		view.Store(s)
	})
	cancel()
	driverErr := <-done
	appendPresent(readBaselineHost())
	report.FinalVideo = playback.ReadBaselineCounters()
	if report.TraceTruncated {
		driverErr = errors.Join(driverErr, errors.New("present trace exceeded bounded capacity"))
	}
	if err := errors.Join(runErr, driverErr); err != nil {
		report.Error = err.Error()
	}
	data, err := json.MarshalIndent(report, "", "  ")
	if err == nil {
		err = os.WriteFile(output, data, 0600)
	}
	if err != nil {
		t.Fatal(err)
	}
	if report.Error != "" {
		t.Fatal(report.Error)
	}
	t.Logf("recorded %d phases, %d seeks, %d Presents; video drops=%d resets=%d", len(report.Phases), len(report.Seeks), len(report.Presents), report.FinalVideo.VideoDrops, report.FinalVideo.VideoResets)
}
