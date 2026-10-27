//go:build native_smoke

package desktop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
)

func TestImportWorkflow(t *testing.T) {
	dll, ffprobe := os.Getenv("VIDEO_EDITOR_MPV_DLL"), os.Getenv("VIDEO_EDITOR_FFPROBE_PATH")
	if dll == "" || ffprobe == "" {
		t.Skip("set libmpv and ffprobe paths")
	}
	fixtures, err := filepath.Abs(filepath.Join("..", "..", ".cache", "media-fixtures", "fnd07-final", "first"))
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(fixtures, "two-audio.mkv"))
	if err != nil {
		t.Skip("media fixtures not available")
	}
	directory := t.TempDir()
	unicode := filepath.Join(directory, "vídeo com espaço 試験.mkv")
	if err := os.WriteFile(unicode, data, 0600); err != nil {
		t.Fatal(err)
	}
	invalid := filepath.Join(directory, "broken.mp4")
	if err := os.WriteFile(invalid, []byte("not a video"), 0600); err != nil {
		t.Fatal(err)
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
	v := newPreview(&VideoOptions{LibraryPath: dll, FFprobePath: ffprobe})
	defer func() {
		if err := v.close(); err != nil {
			t.Error(err)
		}
	}()
	step := func() {
		smokeEvents(20)
		ready := smokeFrame()
		if ready < 0 {
			t.Fatal(nativeError())
		}
		v.update(ready == 0)
		if ready == 0 {
			return
		}
		imgui.NewFrame()
		imgui.Begin("Preview")
		v.Draw()
		imgui.End()
		imgui.Begin("Source")
		v.DrawSource()
		imgui.End()
		if err := smokePresent(); err != nil {
			t.Fatal(err)
		}
		v.presented()
	}
	wait := func(condition func() bool) {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			step()
			if condition() {
				return
			}
		}
		t.Fatalf("import did not settle: playback=%+v source=%+v failure=%v retiring=%t", v.Snapshot(), v.Source(), v.failure, v.retiring)
	}
	if err := smokeDrop(unicode, ""); err != nil {
		t.Fatal(err)
	}
	wait(func() bool { return v.ready && v.frames >= 3 && !v.Source().Loading })
	s := v.Source()
	if s.Path != unicode || s.Error != "" || len(s.Metadata.Streams) != 3 {
		t.Fatalf("Unicode path or independent streams lost: %+v", s)
	}
	t.Logf("native drop: %s; streams=%d; decoder=%s", s.Path, len(s.Metadata.Streams), v.state.Decoder)
	if err := smokeDrop(unicode, invalid); err != nil {
		t.Fatal(err)
	}
	step()
	if !strings.Contains(v.importError, "one video") || v.Source().Generation != s.Generation || !v.ready {
		t.Fatal("multiple-file drop did not preserve the current source")
	}
	previous := v.player
	v.Open(invalid)
	wait(func() bool { return v.failure != nil && !v.Source().Loading })
	if v.Source().Error == "" || v.Source().Metadata.Path != "" {
		t.Fatalf("invalid source retained stale metadata: %+v", v.Source())
	}
	select {
	case <-previous.Done():
	default:
		t.Fatal("previous player remained active after replacement")
	}
	for _, path := range []string{unicode, directory, filepath.Join(fixtures, "1080p60.mp4"), unicode} {
		v.Open(path)
	}
	wait(func() bool { return !v.retiring && v.ready && v.frames >= 3 && !v.Source().Loading })
	if v.failure != nil || v.Source().Path != unicode || v.Source().Error != "" || v.Source().Generation != 6 {
		t.Fatalf("latest source did not recover: %+v; %v", v.Source(), v.failure)
	}
	// Same-sized reloads must recreate the released video texture too.
	v.Open(unicode)
	wait(func() bool { return !v.retiring && v.ready && v.frames >= 3 && !v.Source().Loading })
	if v.texture == nil || v.renderer == nil || v.Source().Generation != 7 {
		t.Fatal("same-sized replacement lost its native resources")
	}
	v.Open(directory)
	wait(func() bool { return v.failure != nil && !v.Source().Loading })
	if !strings.Contains(v.failure.Error(), "regular local") || v.Source().Error == "" {
		t.Fatalf("directory not rejected: %v; %+v", v.failure, v.Source())
	}
	v.Open(filepath.Join(fixtures, "1440p60.mkv"))
	wait(func() bool { return !v.retiring && v.ready && v.frames >= 3 && !v.Source().Loading })
	if v.state.Width != 2560 || v.state.Height != 1440 || v.Source().Error != "" {
		t.Fatalf("resolution switch failed: %+v; %+v", v.state, v.Source())
	}
	t.Logf("recovered and switched to 1440p60: generation=%d decoder=%s drops=%d", v.Source().Generation, v.state.Decoder, v.state.Drops)
	v.Open(unicode)
	// Deferred close exercises shutdown during a pending replacement.
}

func TestImportWithoutFFprobePreservesPreview(t *testing.T) {
	dll := os.Getenv("VIDEO_EDITOR_MPV_DLL")
	video, err := filepath.Abs(filepath.Join("..", "..", ".cache", "media-fixtures", "fnd07-final", "first", "1080p60.mp4"))
	if dll == "" {
		t.Skip("set libmpv path")
	}
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(video); err != nil {
		t.Skip("media fixtures not available")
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
	v := newPreview(&VideoOptions{MediaPath: video, LibraryPath: dll, FFprobePath: filepath.Join(t.TempDir(), "missing.exe")})
	defer func() {
		if err := v.close(); err != nil {
			t.Error(err)
		}
	}()
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		smokeEvents(20)
		if smokeFrame() != 1 {
			continue
		}
		v.update(false)
		imgui.NewFrame()
		imgui.Begin("Preview")
		v.Draw()
		imgui.End()
		if err := smokePresent(); err != nil {
			t.Fatal(err)
		}
		v.presented()
		if v.frames >= 3 && !v.Source().Loading {
			if v.failure != nil || !strings.Contains(v.Source().Error, "-ffprobe") {
				t.Fatalf("missing inspector broke preview or lacks guidance: %v; %+v", v.failure, v.Source())
			}
			return
		}
	}
	t.Fatalf("preview not available without ffprobe: %+v", v.state)
}

func TestRunVideoWhilePickerIsOpen(t *testing.T) {
	dll, video := os.Getenv("VIDEO_EDITOR_MPV_DLL"), os.Getenv("VIDEO_EDITOR_SMOKE_VIDEO")
	if dll == "" || video == "" {
		t.Skip("set local DLL and long media paths")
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
	var requested bool
	var first, last uint64
	var drops int64
	err := RunVideo(VideoOptions{MediaPath: video, LibraryPath: dll}, func(v *Preview) {
		imgui.Begin("Preview")
		v.Draw()
		imgui.End()
		last = v.Frames()
		drops = v.Snapshot().Drops
		if !requested && last >= 10 {
			requested = true
			first = last
			v.RequestOpen()
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if !requested || last < first+30 {
		t.Fatalf("modal picker blocked rendering: frames=%d->%d", first, last)
	}
	t.Logf("modal picker kept composing: frames=%d->%d drops=%d; owner close cancelled the picker", first, last, drops)
}

func TestPickerCloseDuringStartup(t *testing.T) {
	closeHost, err := openSmokeHost()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := closeHost(); err != nil {
			t.Error(err)
		}
	}()
	for i := 0; i < 3; i++ {
		v := newPreview(&VideoOptions{})
		v.RequestOpen()
		v.pickFile()
		if v.picker == nil {
			t.Fatal("file picker did not start")
		}
		v.RequestOpen()
		if v.wantDialog {
			t.Fatal("accepted a second simultaneous picker")
		}
		if err := v.close(); err != nil {
			t.Fatal(err)
		}
		if v.picker != nil {
			t.Fatal("picker remained active after closing")
		}
	}
}
