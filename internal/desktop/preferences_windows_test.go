//go:build native_smoke

package desktop

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/domain"
	"video-editor/internal/preferences"
)

func nativePreferences(t *testing.T, path string) *preferences.Worker {
	t.Helper()
	w := preferences.Open(path, requestRedraw)
	t.Cleanup(func() {
		w.Close()
		select {
		case <-w.Done():
		case <-time.After(5 * time.Second):
			t.Error("preferences worker survived shutdown")
		}
	})
	return w
}

func TestPreferencesNativeRelaunchAndProjectPriority(t *testing.T) {
	fixture, err := filepath.Abs(filepath.Join("..", "..", ".cache", "media-fixtures", "fnd07-final", "first", "long-gop-60.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	video := silentTransportVideo(t, fixture)
	path := filepath.Join(t.TempDir(), "settings.json")
	var want preferences.Export
	t.Run("change export controls and close", func(t *testing.T) {
		w := nativePreferences(t, path)
		h := newPreviewHarnessOptions(t, VideoOptions{MediaPath: video, preferences: w})
		v := h.v
		h.wait(func() bool { return v.controlsAvailable() && v.selection.rangeValue.ready() })
		h.after = func() { drawJoinTestWindow(v) }
		activateJoinControl(h, "Precise / Re-encode", nil)
		choose := func(label string, index int) {
			activateJoinControl(h, "##"+label, nil)
			selectionKey(h, imgui.KeyHome)
			for range index {
				selectionKey(h, imgui.KeyDownArrow)
			}
			selectionKey(h, imgui.KeyEnter)
		}
		choose("Video encoder", 1)
		choose("Rate control", 1)
		choose("Encoder speed", 4)
		choose("Output FPS", 3)
		choose("Resolution", 1)
		choose("Rate control", 2)
		choose("Maximum file size", 0)
		activateJoinControl(h, "mkv", nil)
		want = v.exportPreferences()
		if want.Mode != domain.Reencode || want.Container != domain.MKV || want.Profile.VideoEncoder != "libx265" || want.Profile.Speed != "fast" || want.FPS != 60 || want.Profile.Resolution.Width != 1280 || !want.LimitSize || want.SizePresetMB != 20 {
			t.Fatalf("native export controls were not applied: %+v", want)
		}
		if w.Snapshot().Config.Export != want {
			t.Fatal("export controls did not submit preferences")
		}
	})
	if t.Failed() {
		return
	}
	t.Run("relaunch project and reset", func(t *testing.T) {
		w := nativePreferences(t, path)
		h := newPreviewHarnessOptions(t, VideoOptions{MediaPath: video, preferences: w})
		v := h.v
		h.wait(func() bool { return v.controlsAvailable() && v.selection.rangeValue.ready() })
		if got := v.exportPreferences(); got != want {
			t.Fatalf("relaunch lost preferences: %+v", got)
		}
		projectSettings := preferences.Defaults().Export
		projectSettings.Mode, projectSettings.FPS = domain.Reencode, 24
		v.applyExportPreferences(projectSettings)
		if err := v.segments.list.Add(time.Second, 2*time.Second, v.state.Duration); err != nil {
			t.Fatal(err)
		}
		v.crop.turns, v.crop.flipH = 1, true
		projectPath := filepath.Join(t.TempDir(), "priority.veproj")
		v.saveProject(projectPath)
		h.wait(func() bool { return v.project.task == nil })
		if v.project.path != projectPath {
			t.Fatalf("save project: %s", v.project.status)
		}
		v.applyExportPreferences(want)
		v.openProject(projectPath, "", nil)
		h.wait(func() bool { return v.project.task == nil && v.controlsAvailable() && !v.Source().Loading })
		if v.exportPreferences() != projectSettings {
			t.Fatal("global preferences overrode the opened project")
		}
		if w.Snapshot().Config.Export != want {
			t.Fatal("opening a project overwrote global preferences")
		}
		ranges, visual, source := v.segments.list.Ranges(), v.videoTransform(), v.Source().Path
		v.restoreDefaultPreferences()
		if v.exportPreferences() != preferences.Defaults().Export {
			t.Fatal("restore did not apply export defaults")
		}
		if !reflect.DeepEqual(v.segments.list.Ranges(), ranges) || v.videoTransform() != visual || v.Source().Path != source {
			t.Fatal("reset modified source editing state")
		}
	})
	if t.Failed() {
		return
	}
	t.Run("relaunch defaults without media", func(t *testing.T) {
		w := nativePreferences(t, path)
		h := newPreviewHarnessOptions(t, VideoOptions{preferences: w})
		h.editor = true
		h.step()
		if h.v.exportPreferences() != preferences.Defaults().Export || h.v.Source().Path != "" {
			t.Fatal("restored defaults did not survive relaunch")
		}
	})
}
