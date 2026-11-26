//go:build native_smoke

package desktop

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
)

type transportHarness struct {
	t                    *testing.T
	v                    *Preview
	draws                uint64
	before, after        func()
	editor               bool
	afterDraw            func()
	input                func()
	traceInput           func(string)
	capture              bool
	pixel                uint32
	sliderMin, sliderMax imgui.Vec2
	rangeMin, rangeMax   imgui.Vec2
	origin, size         imgui.Vec2
}

func newTransportHarness(t *testing.T, video string) *transportHarness {
	t.Helper()
	return newPreviewHarness(t, silentTransportVideo(t, video))
}

func newPreviewHarness(t *testing.T, video string) *transportHarness {
	return newPreviewHarnessOptions(t, VideoOptions{MediaPath: video})
}

func newPreviewHarnessOptions(t *testing.T, options VideoOptions) *transportHarness {
	t.Helper()
	dll := os.Getenv("VIDEO_EDITOR_MPV_DLL")
	if dll == "" {
		t.Skip("set VIDEO_EDITOR_MPV_DLL")
	}
	closeHost, err := openSmokeHost()
	if err != nil {
		t.Fatal(err)
	}
	smokeFocus(true)
	options.LibraryPath = dll
	options.FFprobePath = os.Getenv("VIDEO_EDITOR_FFPROBE_PATH")
	options.FFmpegPath = os.Getenv("VIDEO_EDITOR_FFMPEG_PATH")
	h := &transportHarness{t: t, v: newPreview(&options)}
	t.Cleanup(func() {
		smokeFocus(true)
		if err := h.v.close(); err != nil {
			t.Error(err)
		}
		if err := closeHost(); err != nil {
			t.Error(err)
		}
	})
	return h
}

func silentTransportVideo(t *testing.T, video string) string {
	t.Helper()
	ffmpeg := os.Getenv("VIDEO_EDITOR_FFMPEG_PATH")
	if ffmpeg == "" {
		t.Skip("set VIDEO_EDITOR_FFMPEG_PATH")
	}
	path := filepath.Join(t.TempDir(), filepath.Base(video))
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if output, err := exec.CommandContext(ctx, ffmpeg, "-v", "error", "-nostdin", "-i", video, "-map", "0:v:0", "-an", "-c:v", "copy", path).CombinedOutput(); err != nil {
		t.Fatalf("create silent transport fixture: %v; %s", err, output)
	}
	return path
}

func (h *transportHarness) step() {
	h.t.Helper()
	smokeEvents(10)
	frame := smokeFrame()
	if frame < 0 {
		h.t.Fatal(nativeError())
	}
	h.v.update(frame == 0)
	if frame == 0 {
		return
	}
	if h.input != nil {
		h.input()
	}
	h.v.beginFrame()
	if h.before != nil {
		h.before()
	}
	var origin, size imgui.Vec2
	if h.editor {
		h.v.DrawEditor()
	} else {
		imgui.SetNextWindowPos(imgui.Vec2{})
		imgui.SetNextWindowSize(imgui.Vec2{X: 700, Y: 500})
		imgui.BeginV("Preview", nil, imgui.WindowFlagsNoDecoration)
		h.v.DrawTransport()
		h.sliderMin, h.sliderMax = imgui.ItemRectMin(), imgui.ItemRectMax()
		h.rangeMin = imgui.CursorScreenPos()
		h.rangeMax = imgui.Vec2{X: h.rangeMin.X + imgui.ContentRegionAvail().X, Y: h.rangeMin.Y + imgui.FrameHeight()}
		h.v.DrawSelection()
		h.v.HandleTransportShortcuts()
		origin, size = imgui.CursorScreenPos(), imgui.ContentRegionAvail()
		h.origin, h.size = origin, size
		h.v.Draw()
		imgui.End()
	}
	if h.after != nil {
		h.after()
	}
	smokeDraw()
	if h.afterDraw != nil {
		h.afterDraw()
	}
	if h.capture {
		h.pixel = smokePixel(int(origin.X+size.X/2), int(origin.Y+size.Y/2))
	}
	if err := smokePresentDrawn(); err != nil {
		h.t.Fatal(err)
	}
	h.v.presented()
	h.draws++
}

func (h *transportHarness) wait(condition func() bool) {
	h.t.Helper()
	h.waitFor(6*time.Second, condition)
}

func (h *transportHarness) waitFor(timeout time.Duration, condition func() bool) {
	h.t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		h.step()
		if h.v.failure != nil {
			h.t.Fatal(h.v.failure)
		}
		if h.v.state.ControlError != "" {
			h.t.Fatal(h.v.state.ControlError)
		}
		if condition() {
			return
		}
	}
	h.t.Fatalf("transport did not settle: %+v", h.v.state)
}

func (h *transportHarness) move(id, before uint64) {
	h.t.Helper()
	if id == 0 {
		h.t.Fatal("move was rejected")
	}
	h.wait(func() bool {
		return h.v.state.CompletedMove >= id && !h.v.player.Moving() && !h.v.state.Seeking && h.v.frames > before
	})
}

func fixtureFrameTimes(t *testing.T, video string) []time.Duration {
	t.Helper()
	ffprobe := os.Getenv("VIDEO_EDITOR_FFPROBE_PATH")
	if ffprobe == "" {
		t.Skip("set VIDEO_EDITOR_FFPROBE_PATH")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	data, err := exec.CommandContext(ctx, ffprobe, "-v", "error", "-select_streams", "v:0", "-show_entries", "frame=best_effort_timestamp_time", "-of", "json", "-i", video).Output()
	if err != nil {
		t.Fatal(err)
	}
	var info struct {
		Frames []struct {
			Timestamp string `json:"best_effort_timestamp_time"`
		}
	}
	if err := json.Unmarshal(data, &info); err != nil {
		t.Fatal(err)
	}
	var times []time.Duration
	for _, frame := range info.Frames {
		seconds, err := strconv.ParseFloat(frame.Timestamp, 64)
		if err != nil {
			t.Fatal(err)
		}
		times = append(times, time.Duration(math.Round(seconds*float64(time.Second))))
	}
	if len(times) < 10 {
		t.Fatal("fixture has too few frames")
	}
	return times
}

func TestPreviewTransport(t *testing.T) {
	for _, name := range []string{"1080p60.mp4", "variable-fps.mp4", "long-gop-60.mp4"} {
		t.Run(name, func(t *testing.T) {
			video, err := filepath.Abs(filepath.Join("..", "..", ".cache", "media-fixtures", "fnd07-final", "first", name))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(video); err != nil {
				t.Skip("media fixture not available")
			}
			times := fixtureFrameTimes(t, video)
			h := newTransportHarness(t, video)
			v := h.v
			h.wait(func() bool {
				return v.controlsAvailable() && v.state.HasPosition && v.state.HasDuration && v.state.Seekable && !v.state.Paused
			})
			v.TogglePlayback()
			h.wait(func() bool { return v.state.Paused && v.player.Paused() })
			for i := 0; i < 3; i++ {
				h.step()
			}
			before := v.frames
			h.move(v.Seek(times[len(times)/2]), before)
			index := -1
			for i, stamp := range times {
				if absTime(stamp-v.state.Position) <= 2*time.Millisecond {
					index = i
					break
				}
			}
			if index < 1 || index+1 >= len(times) {
				t.Fatalf("seek did not reach a decoded fixture frame: position=%s", v.state.Position)
			}
			before = v.frames
			h.move(v.Step(1), before)
			if !v.state.Paused || absTime(v.state.Position-times[index+1]) > 2*time.Millisecond {
				t.Fatalf("forward step: got %s, want %s", v.state.Position, times[index+1])
			}
			before = v.frames
			h.move(v.Step(-1), before)
			if !v.state.Paused || absTime(v.state.Position-times[index]) > 2*time.Millisecond {
				t.Fatalf("backward step: got %s, want %s", v.state.Position, times[index])
			}
			before = v.frames
			var last uint64
			for i := 0; i < 100; i++ {
				last = v.Seek(time.Duration(i%15) * 100 * time.Millisecond)
			}
			last = v.Seek(500 * time.Millisecond)
			h.move(last, before)
			if absTime(v.state.Position-500*time.Millisecond) > 50*time.Millisecond {
				t.Fatalf("latest seek lost: %+v", v.state)
			}
			before = v.frames
			h.move(v.Seek(v.state.Duration+time.Second), before)
			// VFR container duration can precede the last frame timestamp; let playback reach EOF.
			v.player.SetPaused(false)
			h.wait(func() bool { return v.state.EOF && v.state.Paused && v.player.Paused() })
			if v.Step(1) != 0 {
				t.Fatal("forward step accepted at EOF")
			}
			v.TogglePlayback()
			h.wait(func() bool { return !v.state.Paused && !v.state.EOF && v.state.Position < v.state.Duration/2 })
			v.player.SetPaused(true)
			h.wait(func() bool { return v.state.Paused })
			before = v.frames
			h.move(v.Seek(0), before)
			if v.Step(-1) != 0 || v.Step(0) != 0 || v.Seek(-time.Second) != 0 {
				t.Fatal("invalid boundary control accepted")
			}
			t.Logf("pause/seek/forward/back/EOF/replay passed; fixture frames=%d; UI draws=%d; decoder=%s; drops=%d", len(times), h.draws, v.state.Decoder, v.state.Drops)
			v.Seek(time.Second)
		})
	}
}

func absTime(value time.Duration) time.Duration {
	if value < 0 {
		return -value
	}
	return value
}

func TestTransportSourceReplacement(t *testing.T) {
	first, err := filepath.Abs(filepath.Join("..", "..", ".cache", "media-fixtures", "fnd07-final", "first", "1080p60.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	second := filepath.Join(filepath.Dir(first), "mpeg4-24.mkv")
	if _, err := os.Stat(first); err != nil {
		t.Skip("fixtures not available")
	}
	h := newTransportHarness(t, first)
	v := h.v
	h.wait(func() bool { return v.controlsAvailable() && v.state.Seekable && !v.state.Paused })
	old := v.player
	io := imgui.CurrentIO()
	h.input = func() {
		io.AddMousePosEvent(h.sliderMin.X+(h.sliderMax.X-h.sliderMin.X)*0.75, (h.sliderMin.Y+h.sliderMax.Y)/2)
		io.AddMouseButtonEvent(0, true)
	}
	h.wait(func() bool { return v.scrubbing && v.seekResume && v.player.Paused() })
	h.input = func() { io.AddMouseButtonEvent(0, false) }
	t.Cleanup(func() { io.AddMouseButtonEvent(0, false) })
	v.Open(second)
	if v.Step(1) != 0 || v.Seek(time.Second) != 0 {
		t.Fatal("control accepted during source replacement")
	}
	h.wait(func() bool { return v.controlsAvailable() && v.state.Width == 160 })
	if v.player == old || v.state.CompletedMove != 0 || v.state.ControlError != "" || v.scrubbing || v.seekResume || v.seekFinish != 0 {
		t.Fatalf("old transport survived source replacement: %+v", v.state)
	}
	select {
	case <-old.Done():
	default:
		t.Fatal("old player worker still running")
	}
}

func TestOBSSeekResponsiveness(t *testing.T) {
	video := os.Getenv("VIDEO_EDITOR_SMOKE_VIDEO")
	if video == "" {
		t.Skip("set VIDEO_EDITOR_SMOKE_VIDEO")
	}
	h := newTransportHarness(t, video)
	v := h.v
	h.wait(func() bool {
		return v.controlsAvailable() && v.state.Seekable && v.state.HasDuration && !v.state.Paused
	})
	v.player.SetPaused(true)
	h.wait(func() bool { return v.state.Paused })
	var maximum time.Duration
	busyDraws := 0
	for i := 0; i < 32; i++ {
		target := v.state.Duration / 8
		if i%2 == 1 {
			target = v.state.Duration * 7 / 8
		}
		if v.Seek(target) == 0 {
			t.Fatal("OBS seek rejected")
		}
		start := time.Now()
		h.step()
		if elapsed := time.Since(start); elapsed > maximum {
			maximum = elapsed
		}
		if v.player.Moving() || v.state.Seeking {
			busyDraws++
		}
	}
	before := v.frames
	target := v.state.Duration / 3
	h.move(v.Seek(target), before)
	if absTime(v.state.Position-target) > 50*time.Millisecond {
		t.Fatalf("latest OBS target lost: got %s, want %s", v.state.Position, target)
	}
	if busyDraws == 0 || maximum > 500*time.Millisecond {
		t.Fatalf("UI stalled during seek requests: busy draws=%d max frame=%s", busyDraws, maximum)
	}
	t.Logf("32 alternating OBS seeks; UI draws while busy=%d; longest draw including message wait/Present=%s; final=%s; decoder=%s; drops=%d", busyDraws, maximum, v.state.Position, v.state.Decoder, v.state.Drops)
}

type timelineTestMouse struct {
	position imgui.Vec2
	down     bool
}

func newTimelineTestMouse(h *transportHarness) *timelineTestMouse {
	mouse := &timelineTestMouse{}
	io := imgui.CurrentIO()
	h.input = func() {
		io.AddMousePosEvent(mouse.position.X, mouse.position.Y)
		io.AddMouseButtonEvent(int32(imgui.MouseButtonLeft), mouse.down)
	}
	return mouse
}
