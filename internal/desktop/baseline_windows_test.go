//go:build native_smoke && preview_baseline

package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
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
	Player         *playback.Player
	Ready, Stopped bool
	Error          string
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
	command := func(action string, target time.Duration) (uint64, error) {
		reply := make(chan uint64, 1)
		select {
		case requests <- baselineRequest{action, target, reply}:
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
	wait := func(predicate func(baselineView) bool) error {
		deadline := time.NewTimer(12 * time.Second)
		defer deadline.Stop()
		tick := time.NewTicker(5 * time.Millisecond)
		defer tick.Stop()
		for {
			s := view.Load().(baselineView)
			if s.Error != "" {
				return errors.New(s.Error)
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
	phase := func(name string, duration time.Duration) error {
		if err := hold(750 * time.Millisecond); err != nil {
			return err
		}
		p := baselinePhase{Name: name, HostStart: readBaselineHost(), VideoStart: playback.ReadBaselineCounters(), Start: time.Now().UTC()}
		start := time.Now()
		if err := hold(duration); err != nil {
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
	runErr := RunVideo(VideoOptions{LibraryPath: os.Getenv("VIDEO_EDITOR_MPV_DLL"), FFprobePath: os.Getenv("VIDEO_EDITOR_FFPROBE_PATH")}, func(v *Preview) {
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
		imgui.SetNextWindowSize(imgui.Vec2{X: 300, Y: 580})
		imgui.BeginV("Source", nil, imgui.WindowFlagsNoResize|imgui.WindowFlagsNoMove)
		v.DrawSource()
		imgui.End()
		s := baselineView{Player: v.player, Ready: v.controlsAvailable(), Stopped: v.stopped}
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
