//go:build native_smoke && preview_baseline

package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
}

type baselinePresent struct{ Count, EndNS uint64 }
type baselineView struct {
	Player                  *playback.Player
	Ready, Stopped          bool
	Error                   string
	ExportReady, ExportBusy bool
	ExportPath, ExportError string
	ExportBytes             int64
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
	Presents             []baselinePresent
	FinalVideo           playback.BaselineCounters
	TraceTruncated       bool
	ExportBytes          int64
	ExportSkipped        bool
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
	skipExport := os.Getenv("VIDEO_EDITOR_BASELINE_SKIP_EXPORT") == "1"
	exportPath := filepath.Join(filepath.Dir(output), "export.mp4")
	playTime := 30 * time.Second
	phaseTime, warmup, seekCount := 5*time.Second, 3*time.Second, 32
	if os.Getenv("VIDEO_EDITOR_BASELINE_QUICK") == "1" {
		playTime = 3 * time.Second
		phaseTime = time.Second
		warmup = time.Second
		seekCount = 4
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var view atomic.Value
	view.Store(baselineView{})
	requests := make(chan baselineRequest, 1)
	report := baselineReport{Media: media, PID: os.Getpid(), Layout: "960x640 host; fixed 620x580 preview with transport/selection; 300x580 source metadata", Phases: make([]baselinePhase, 0, 5), Seeks: make([]baselineSeek, 0, seekCount), Presents: make([]baselinePresent, 0, 16384)}
	report.ExportSkipped = skipExport
	if p0 {
		report.Layout = "960x640 host; 620x580 preview with transport/selection; source, segments and export panels; resize-only phase alternates 800x600 and 1200x800"
	}
	command := func(action string, target time.Duration) (uint64, error) {
		reply := make(chan uint64, 1)
		select {
		case requests <- baselineRequest{Action: action, Target: target, Reply: reply}:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
		smokeWake()
		select {
		case id := <-reply:
			return id, nil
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
		return nil
	}
	phase := func(name string, duration time.Duration) error {
		return measure(name, func() error { return hold(duration) })
	}
	done := make(chan error, 1)
	go func() {
		run := func() error {
			if err := wait(func(baselineView) bool { return readBaselineHost().Presents >= 3 }); err != nil {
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
				start := time.Now()
				id, err := command("seek", target)
				if err != nil {
					return err
				}
				if id == 0 {
					return errors.New("seek rejected")
				}
				if err := wait(func(s baselineView) bool {
					state := s.Player.Snapshot()
					return state.CompletedMove == id && !state.Moving && !state.Seeking
				}); err != nil {
					return err
				}
				elapsed := time.Since(start)
				state, counts := player.Snapshot(), playback.ReadBaselineCounters()
				if state.ControlError != "" {
					return errors.New(state.ControlError)
				}
				if absTime(state.Position-target) > 50*time.Millisecond {
					return fmt.Errorf("seek %d missed target: %s vs %s", id, state.Position, target)
				}
				if counts.SeekID != id || counts.SeekRestartNS < counts.SeekSentNS {
					return errors.New("missing correlated playback-restart event")
				}
				report.Seeks = append(report.Seeks, baselineSeek{id, target.Seconds(), state.Position.Seconds(), float64(counts.SeekRestartNS-counts.SeekSentNS) / 1e6, float64(elapsed) / float64(time.Millisecond)})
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
						if _, err := command("open", 0); err != nil {
							return err
						}
						if err := wait(func(s baselineView) bool { return s.Ready && s.Player != old }); err != nil {
							return err
						}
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
						return nil
					}); err != nil {
						return err
					}
					if err := phase("paused-after-export", phaseTime); err != nil {
						return err
					}
				}
			}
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
		err := run()
		select {
		case requests <- baselineRequest{Action: "close"}:
		default:
		}
		smokeWake()
		done <- err
	}()
	appendPresent := func() {
		s := readBaselineHost()
		if s.Presents == 0 || (len(report.Presents) > 0 && report.Presents[len(report.Presents)-1].Count == s.Presents) {
			return
		}
		if len(report.Presents) >= 16384 {
			report.TraceTruncated = true
			return
		}
		report.Presents = append(report.Presents, baselinePresent{s.Presents, s.LastPresentNS})
	}
	shown := false
	runErr := RunVideo(VideoOptions{LibraryPath: os.Getenv("VIDEO_EDITOR_MPV_DLL"), FFprobePath: os.Getenv("VIDEO_EDITOR_FFPROBE_PATH"), FFmpegPath: os.Getenv("VIDEO_EDITOR_FFMPEG_PATH")}, func(v *Preview) {
		if !shown {
			smokeWindow(2, 0, 0)
			smokeFocus(true)
			shown = true
		}
		appendPresent()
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
			case "close":
				smokeWindow(3, 0, 0)
			}
			if request.Reply != nil {
				request.Reply <- id
			}
		default:
		}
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
		s := baselineView{Player: v.player, Ready: v.controlsAvailable(), Stopped: v.stopped}
		if v.encoding.worker != nil {
			state := v.encoding.worker.Snapshot()
			s.ExportReady, s.ExportBusy = state.Plan != nil, state.Busy
			s.ExportPath, s.ExportError, s.ExportBytes = state.Result.Path, state.Error, state.Result.Bytes
		}
		if v.failure != nil {
			s.Error = v.failure.Error()
		}
		view.Store(s)
	})
	cancel()
	driverErr := <-done
	appendPresent()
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
