//go:build native_smoke && preview_baseline

package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/playback"
	"video-editor/internal/videogeometry"
)

type compositionPhase struct {
	Name                         string
	Elapsed                      time.Duration
	Frames                       []previewCompositionFrame
	VideoDrops, DecoderDrops     uint64
	Inputs, FocusLosses, Resizes uint64
	DragChanges                  int
}

func TestPreviewCompositionProfile(t *testing.T) {
	output, media := os.Getenv("VIDEO_EDITOR_COMPOSITION_PROFILE"), os.Getenv("VIDEO_EDITOR_SMOKE_VIDEO")
	if output == "" || media == "" {
		t.Skip("set VIDEO_EDITOR_COMPOSITION_PROFILE and VIDEO_EDITOR_SMOKE_VIDEO")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
	defer cancel()
	commands := make(chan func(*Preview), 1)
	call := func(action func(*Preview)) error {
		done := make(chan struct{})
		select {
		case commands <- func(v *Preview) { action(v); close(done) }:
			requestRedraw()
		case <-ctx.Done():
			return ctx.Err()
		}
		select {
		case <-done:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	hold := func(duration time.Duration) error {
		select {
		case <-time.After(duration):
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	wait := func(ready func(*Preview) bool) error {
		deadline := time.Now().Add(6 * time.Second)
		for time.Now().Before(deadline) {
			var matched bool
			if err := call(func(v *Preview) { matched = ready(v) }); err != nil || matched {
				return err
			}
			if err := hold(20 * time.Millisecond); err != nil {
				return err
			}
		}
		return errors.New("preview did not settle")
	}

	phases := []compositionPhase{{Name: "playback"}, {Name: "paused-crop-drag"}, {Name: "playing-crop-drag"}}
	if os.Getenv("VIDEO_EDITOR_COMPOSITION_PLAYBACK_ONLY") == "1" {
		phases = phases[:1]
	}
	var active *compositionPhase
	previewComposition = &previewCompositionTrace{now: playback.BaselineNowNS, record: func(frame previewCompositionFrame) {
		if active != nil && len(active.Frames) < cap(active.Frames) {
			active.Frames = append(active.Frames, frame)
		}
	}}
	defer func() { previewComposition = nil }()

	drive := func() error {
		if err := wait(func(v *Preview) bool {
			return v.controlsAvailable() && v.crop.sourceKnown && !v.state.Paused && v.state.Duration >= 25*time.Second
		}); err != nil {
			return fmt.Errorf("load source of at least 25 seconds: %w", err)
		}
		if err := call(func(v *Preview) {
			w, h := v.crop.width, v.crop.height
			v.crop.enabled, v.crop.applied = true, true
			v.crop.area = cropRect{w / 8, h / 6, w * 3 / 4, h * 7 / 8}
			v.visualChanged()
		}); err != nil {
			return err
		}

		for i := range phases {
			phase := &phases[i]
			phase.Frames = make([]previewCompositionFrame, 0, 4096)
			paused, drag := i == 1, i > 0
			if i > 0 {
				if err := call(func(v *Preview) { v.player.SetPaused(paused) }); err != nil {
					return err
				}
				if err := wait(func(v *Preview) bool { return v.state.Paused == paused }); err != nil {
					return fmt.Errorf("%s: %w", phase.Name, err)
				}
			}
			if err := hold(750 * time.Millisecond); err != nil {
				return err
			}
			var from, to videogeometry.Point
			var original cropRect
			var dx, dy, toleranceX, toleranceY int
			move := func(position videogeometry.Point) {
				imgui.CurrentIO().AddMousePosEvent(float32(position.X), float32(position.Y))
			}
			if drag {
				var projected bool
				if err := call(func(v *Preview) {
					viewport, clip, ok := smokePreviewBounds()
					if !ok {
						return
					}
					projection, ok := v.previewProjection(viewport, clip)
					if !ok {
						return
					}
					area := v.crop.area
					center := videogeometry.Point{X: float64(area.Left+area.Right) / 2, Y: float64(area.Top+area.Bottom) / 2}
					move(projection.ToScreen(center))
					projected = true
				}); err != nil {
					return err
				}
				if !projected {
					return fmt.Errorf("%s: preview projection unavailable", phase.Name)
				}
				if err := call(func(*Preview) { imgui.CurrentIO().AddMouseButtonEvent(0, true) }); err != nil {
					return err
				}
				if err := wait(func(v *Preview) bool { return v.crop.drag.edge == cropMove }); err != nil {
					return fmt.Errorf("%s: acquire crop gesture: %w", phase.Name, err)
				}
				if err := call(func(v *Preview) {
					gesture := v.crop.drag
					original = gesture.start
					dx, dy = v.crop.width/20, v.crop.height/25
					from = gesture.projection.ToScreen(gesture.origin)
					to = gesture.projection.ToScreen(videogeometry.Point{X: gesture.origin.X + float64(dx), Y: gesture.origin.Y + float64(dy)})
					x := gesture.projection.ScreenVector(videogeometry.Point{X: 1})
					y := gesture.projection.ScreenVector(videogeometry.Point{Y: 1})
					toleranceX = int(math.Ceil(1 / max(math.Abs(x.X), math.Abs(x.Y))))
					toleranceY = int(math.Ceil(1 / max(math.Abs(y.X), math.Abs(y.Y))))
				}); err != nil {
					return err
				}
			}
			var started time.Time
			var host baselineHostCounters
			var video playback.BaselineCounters
			if err := call(func(*Preview) {
				host, video = readBaselineHost(), playback.ReadBaselineCounters()
				started = time.Now()
				active = phase
			}); err != nil {
				return err
			}
			if drag {
				const dragHz = 30
				ticker := time.NewTicker(time.Second / dragHz)
				last := original
				var lost bool
				var err error
				for step := 0; time.Since(started) < 5*time.Second; step++ {
					select {
					case <-ticker.C:
						err = call(func(v *Preview) {
							lost = v.crop.drag.edge != cropMove
							if v.crop.area != last {
								phase.DragChanges++
								last = v.crop.area
							}
							fraction := float64(step % dragHz)
							fraction = min(fraction, dragHz-fraction) / (dragHz / 2)
							move(videogeometry.Point{X: from.X + (to.X-from.X)*fraction, Y: from.Y + (to.Y-from.Y)*fraction})
						})
					case <-ctx.Done():
						err = ctx.Err()
					}
					if err != nil || lost {
						break
					}
				}
				ticker.Stop()
				if err != nil {
					return err
				}
				if lost {
					return fmt.Errorf("%s: crop gesture lost", phase.Name)
				}
			} else if err := hold(5 * time.Second); err != nil {
				return err
			}
			if err := call(func(v *Preview) {
				active = nil
				phase.Elapsed = time.Since(started)
				afterHost, afterVideo := readBaselineHost(), playback.ReadBaselineCounters()
				phase.Inputs = afterHost.Inputs - host.Inputs
				phase.FocusLosses = afterHost.FocusLosses - host.FocusLosses
				phase.Resizes = afterHost.Resizes - host.Resizes
				phase.VideoDrops = afterVideo.VideoDrops - video.VideoDrops
				phase.DecoderDrops = afterVideo.DecoderDrops - video.DecoderDrops
				if drag {
					move(to)
				}
			}); err != nil {
				return err
			}
			if drag {
				want := cropRect{original.Left + dx, original.Top + dy, original.Right + dx, original.Bottom + dy}
				var actual cropRect
				if err := wait(func(v *Preview) bool {
					actual = v.crop.area
					return v.state.Paused == paused &&
						actual.Right-actual.Left == want.Right-want.Left && actual.Bottom-actual.Top == want.Bottom-want.Top &&
						math.Abs(float64(actual.Left-want.Left)) <= float64(toleranceX) && math.Abs(float64(actual.Top-want.Top)) <= float64(toleranceY)
				}); err != nil {
					return fmt.Errorf("%s: crop translation %+v, want %+v: %w", phase.Name, actual, want, err)
				}
				if err := call(func(*Preview) { imgui.CurrentIO().AddMouseButtonEvent(0, false) }); err != nil {
					return err
				}
				if err := wait(func(v *Preview) bool { return v.crop.drag.edge == 0 }); err != nil {
					return fmt.Errorf("%s: release crop gesture: %w", phase.Name, err)
				}
			}
		}
		return nil
	}
	finished := make(chan error, 1)
	go func() {
		finished <- drive()
		closeBaselineHost()
	}()
	shown := false
	err := RunVideo(VideoOptions{
		MediaPath: media, LibraryPath: os.Getenv("VIDEO_EDITOR_MPV_DLL"),
		FFmpegPath: os.Getenv("VIDEO_EDITOR_FFMPEG_PATH"), FFprobePath: os.Getenv("VIDEO_EDITOR_FFPROBE_PATH"),
	}, func(v *Preview) {
		if !shown {
			smokeWindow(2, 0, 0)
			smokeFocus(true)
			shown = true
		}
		v.DrawEditor()
		select {
		case action := <-commands:
			action(v)
		default:
		}
	})
	cancel()
	if err := errors.Join(err, <-finished); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(phases)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, data, 0600); err != nil {
		t.Fatal(err)
	}
	for _, phase := range phases {
		if len(phase.Frames) < 60 || len(phase.Frames) == cap(phase.Frames) || phase.FocusLosses != 0 || phase.Resizes != 0 || phase.Inputs != 0 {
			t.Fatalf("%s: invalid sample coverage or window interference: frames=%d inputs=%d focus losses=%d resizes=%d",
				phase.Name, len(phase.Frames), phase.Inputs, phase.FocusLosses, phase.Resizes)
		}
		videoFrames, cropFrames := 0, 0
		for _, frame := range phase.Frames {
			if frame.CropDrawn {
				cropFrames++
			}
			if frame.VideoFrame {
				videoFrames++
			}
		}
		if cropFrames != len(phase.Frames) {
			t.Fatalf("%s: crop overlay coverage %d/%d frames", phase.Name, cropFrames, len(phase.Frames))
		}
		paused := phase.Name == "paused-crop-drag"
		if (paused && videoFrames != 0) || (!paused && videoFrames < 60) || (phase.Name != "playback" && phase.DragChanges < 60) {
			t.Fatalf("%s: unexpected video frames or drag changes: %d/%d", phase.Name, videoFrames, phase.DragChanges)
		}
		t.Logf("%s: %.2f presents/s, %.2f video frames/s, %d crop changes, %d mpv/%d decoder drops",
			phase.Name, float64(len(phase.Frames))/phase.Elapsed.Seconds(), float64(videoFrames)/phase.Elapsed.Seconds(), phase.DragChanges, phase.VideoDrops, phase.DecoderDrops)
		logCompositionStages(t, phase)
	}
}

func logCompositionStages(t *testing.T, phase compositionPhase) {
	t.Helper()
	logPercentiles := func(name string, values []time.Duration) {
		if n := len(values); n > 0 {
			slices.Sort(values)
			t.Logf("%s %s n=%d p50=%s p95=%s", phase.Name, name, n, values[(n+1)/2-1], values[(n*95+99)/100-1])
		}
	}
	for _, stage := range []struct {
		name     string
		duration func(previewCompositionFrame) time.Duration
	}{
		{"video render", func(f previewCompositionFrame) time.Duration {
			if f.VideoFrame {
				return f.VideoNS
			}
			return 0
		}},
		{"host setup", func(f previewCompositionFrame) time.Duration { return f.SetupNS }},
		{"other update", func(f previewCompositionFrame) time.Duration { return f.UpdateNS - f.VideoNS }},
		{"widgets", func(f previewCompositionFrame) time.Duration { return f.WidgetsNS - f.CropNS }},
		{"crop", func(f previewCompositionFrame) time.Duration { return f.CropNS }},
		{"ImGui", func(f previewCompositionFrame) time.Duration { return f.ImGuiNS }},
		{"D3D11 submission", func(f previewCompositionFrame) time.Duration { return f.SubmitNS }},
		{"Present", func(f previewCompositionFrame) time.Duration { return f.PresentNS }},
	} {
		values := make([]time.Duration, 0, len(phase.Frames))
		for _, frame := range phase.Frames {
			if value := stage.duration(frame); value > 0 {
				values = append(values, value)
			}
		}
		logPercentiles(stage.name, values)
	}
	intervals := make([]time.Duration, 0, len(phase.Frames)-1)
	for i := 1; i < len(phase.Frames); i++ {
		intervals = append(intervals, time.Duration(phase.Frames[i].PresentedNS-phase.Frames[i-1].PresentedNS))
	}
	logPercentiles("Present interval", intervals)
}
