//go:build native_smoke

package desktop

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/playback"
)

func TestProductionPreview(t *testing.T) {
	dll := os.Getenv("VIDEO_EDITOR_MPV_DLL")
	if dll == "" {
		t.Skip("set VIDEO_EDITOR_MPV_DLL for native preview tests")
	}
	malformed := filepath.Join(t.TempDir(), "invalid media.mp4")
	if err := os.WriteFile(malformed, []byte("invalid media"), 0600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, path string
		invalid    bool
	}{{"malformed", malformed, true}, {"missing", filepath.Join(t.TempDir(), "missing.mp4"), true}}
	for _, name := range []string{"1080p60.mp4", "1440p60.mkv", "odd-height-1082.mp4", "mpeg4-24.mkv"} {
		path, err := filepath.Abs(filepath.Join("..", "..", ".cache", "media-fixtures", "fnd07-final", "first", name))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(path); err == nil {
			cases = append(cases, struct {
				name, path string
				invalid    bool
			}{name, path, false})
		}
	}
	if path := os.Getenv("VIDEO_EDITOR_SMOKE_VIDEO"); path != "" {
		cases = append(cases, struct {
			name, path string
			invalid    bool
		}{"OBS", path, false})
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			closeHost, err := openSmokeHost()
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := closeHost(); err != nil {
					t.Error(err)
				}
			}()
			v := newPreview(&VideoOptions{MediaPath: test.path, LibraryPath: dll})
			defer func() {
				if err := v.close(); err != nil {
					t.Error(err)
				}
			}()
			renders := 0
			draw := func() {
				ready := smokeFrame()
				if ready < 0 {
					t.Fatal(nativeError())
				}
				v.update(ready == 0)
				if ready == 0 {
					return
				}
				imgui.NewFrame()
				imgui.SetNextWindowPos(imgui.Vec2{})
				imgui.SetNextWindowSize(imgui.Vec2{X: 700, Y: 500})
				imgui.BeginV("Preview", nil, imgui.WindowFlagsNoDecoration)
				v.Draw()
				imgui.End()
				if err := smokePresent(); err != nil {
					t.Fatal(err)
				}
				v.presented()
				renders++
			}
			step := func() { smokeEvents(30); draw() }
			resizeFrame = draw
			defer func() { resizeFrame = nil }()
			deadline := time.Now().Add(12 * time.Second)
			for time.Now().Before(deadline) {
				step()
				if v.failure != nil {
					break
				}
				if v.frames >= 35 {
					break
				}
			}
			if test.invalid {
				if v.failure == nil {
					t.Fatal("invalid media did not surface an error")
				}
				t.Logf("reported: %v", v.failure)
			} else {
				if v.failure != nil {
					t.Fatal(v.failure)
				}
				if v.frames < 2 {
					t.Fatalf("no video composed: %+v", v.state)
				}
				t.Logf("frames=%d UI=%d state=%+v", v.frames, renders, v.state)
				smokeWindow(4, 0, 0)
				smokeWindow(0, 860, 620)
				until := time.Now().Add(150 * time.Millisecond)
				for time.Now().Before(until) {
					smokeEvents(30)
				}
				smokeWindow(5, 0, 0)
				smokeWindow(1, 0, 0)
				for i := 0; i < 5; i++ {
					step()
				}
				smokeWindow(2, 0, 0)
				for i := 0; i < 5; i++ {
					step()
				}
				if v.failure != nil {
					t.Fatal(v.failure)
				}
				v.player.Stop()
				deadline = time.Now().Add(3 * time.Second)
				for !v.stopped && time.Now().Before(deadline) {
					step()
				}
				if !v.stopped || v.texture != nil || v.renderer != nil {
					t.Fatal("unloaded preview retained video resources")
				}
			}
		})
	}
}

func TestPreviewCloseDuringStartup(t *testing.T) {
	dll := os.Getenv("VIDEO_EDITOR_MPV_DLL")
	if dll == "" {
		t.Skip("set VIDEO_EDITOR_MPV_DLL")
	}
	closeHost, err := openSmokeHost()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := closeHost(); err != nil {
			t.Error(err)
		}
	}()
	v := newPreview(&VideoOptions{MediaPath: "unused.mp4", LibraryPath: dll})
	if err := v.close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-v.player.Done():
	default:
		t.Fatal("startup worker remained active")
	}
}

func TestRunVideoPacing(t *testing.T) {
	dll, video := os.Getenv("VIDEO_EDITOR_MPV_DLL"), os.Getenv("VIDEO_EDITOR_SMOKE_VIDEO")
	if dll == "" || video == "" {
		t.Skip("set local DLL and media paths")
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	finished := make(chan struct{})
	go func() {
		select {
		case <-timer.C:
			smokeWindow(3, 0, 0)
		case <-finished:
		}
	}()
	defer close(finished)
	var first time.Time
	var last time.Time
	var initialDrops int64
	var startFrames, startUI, ui uint64
	var finalFrames uint64
	var finalState playback.State
	err := RunVideo(VideoOptions{MediaPath: video, LibraryPath: dll}, func(v *Preview) {
		ui++
		imgui.Begin("Preview")
		v.Draw()
		imgui.End()
		if v.frames >= 30 && first.IsZero() {
			first = time.Now()
			startFrames = v.frames
			startUI = ui
			initialDrops = v.state.Drops
		}
		last = time.Now()
		finalFrames = v.frames
		finalState = v.Snapshot()
	})
	if err != nil {
		t.Fatal(err)
	}
	if first.IsZero() {
		t.Fatalf("video never reached steady playback: %+v", finalState)
	}
	seconds := last.Sub(first).Seconds()
	t.Logf("steady interval %.2fs: video renders %.2f/s, UI submissions %.2f/s; drops=%d->%d; final=%+v", seconds, float64(finalFrames-startFrames)/seconds, float64(ui-startUI)/seconds, initialDrops, finalState.Drops, finalState)
}

func TestRunVideoPausedIdle(t *testing.T) {
	dll := os.Getenv("VIDEO_EDITOR_MPV_DLL")
	video, err := filepath.Abs(filepath.Join("..", "..", ".cache", "media-fixtures", "fnd07-final", "first", "1080p60.mp4"))
	if dll == "" {
		t.Skip("set VIDEO_EDITOR_MPV_DLL")
	}
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(video); err != nil {
		t.Skip("1080p60 fixture not available")
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	finished := make(chan struct{})
	defer close(finished)
	go func() {
		select {
		case <-timer.C:
			smokeWindow(3, 0, 0)
		case <-finished:
		}
	}()
	var lastDraw time.Time
	var state playback.State
	var frames uint64
	err = RunVideo(VideoOptions{MediaPath: video, LibraryPath: dll}, func(v *Preview) {
		imgui.Begin("Preview")
		v.Draw()
		imgui.End()
		state = v.Snapshot()
		frames = v.frames
		lastDraw = time.Now()
	})
	if err != nil {
		t.Fatal(err)
	}
	if frames < 2 || !state.Paused {
		t.Fatalf("did not reach EOF pause: frames=%d %+v", frames, state)
	}
	quiet := time.Since(lastDraw)
	if quiet < time.Second {
		t.Fatalf("no idle interval after EOF pause: %s", quiet)
	}
	t.Logf("paused without UI submissions for %s; video renders=%d drops=%d", quiet, frames, state.Drops)
}
