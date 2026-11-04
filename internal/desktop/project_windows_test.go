//go:build native_smoke

package desktop

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/reencode"
	"video-editor/internal/videogeometry"
)

func TestProjectReopenAndLocate(t *testing.T) {
	fixture, err := filepath.Abs(filepath.Join("..", "..", ".cache", "media-fixtures", "fnd07-final", "first", "long-gop-60.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(fixture); err != nil {
		t.Skip("media fixture unavailable")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "edição com espaços.veproj")
	original := filepath.Join(dir, "gravação.mp4")
	moved := filepath.Join(dir, "vídeo movido.mp4")
	data, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(original, data, 0600); err != nil {
		t.Fatal(err)
	}
	var kept []domain.TimeRange
	var selected domain.TimeRange
	var visual domain.VideoTransform
	t.Run("save and close", func(t *testing.T) {
		h := newPreviewHarness(t, original)
		h.editor = true
		v := h.v
		h.wait(func() bool { return v.controlsAvailable() && v.selection.rangeValue.ready() })
		for _, bounds := range [][2]time.Duration{{3 * time.Second, 4 * time.Second}, {time.Second, 2 * time.Second}} {
			if err := v.segments.list.Add(bounds[0], bounds[1], v.selection.rangeValue.duration); err != nil {
				t.Fatal(err)
			}
		}
		v.loadSegment(1)
		v.segments.list.ToggleAudioMute(-1, 1)
		v.segments.list.ToggleAudioMute(0, 1)
		v.segments.list.SetAudioGainDB(-1, 1, -3)
		v.segments.list.SetAudioGainDB(1, 1, -6)
		kept, selected = v.segments.list.Ranges(), v.selection.rangeValue.interval
		v.encoding.initialize()
		v.encoding.mode, v.encoding.fps, v.cuts.format = domain.Reencode, 30, domain.MKV
		v.encoding.profile.Speed = "veryfast"
		v.encoding.customSize, v.encoding.customResolution = [2]int32{1024, 576}, true
		v.encoding.profile.Resolution = reencode.Resolution{Width: 1024, Height: 576}
		v.encoding.limitSize, v.encoding.customSizeLimit, v.encoding.customMaxMB = true, true, "35.5"
		v.encoding.profile.ScaleMode = videogeometry.Fill
		v.encoding.audioGeneration = v.Source().Generation
		v.encoding.excludedAudio = map[int]bool{1: true}
		v.crop.area = cropRect{2, 4, v.width - 4, v.height - 6}
		v.crop.applied, v.crop.turns, v.crop.flipH = true, 1, true
		visual = v.videoTransform()
		v.finishProjectPicker(projectSave, 1, path, "")
		h.wait(func() bool { return v.project.task == nil })
		if v.project.path != path {
			t.Fatalf("save failed: %s", v.project.status)
		}
	})
	if t.Failed() {
		return
	}
	t.Run("reopen in a fresh session", func(t *testing.T) {
		h := newPreviewHarness(t, "")
		h.editor = true
		v := h.v
		v.finishProjectPicker(projectOpen, 1, path, "")
		h.wait(func() bool {
			return v.project.task == nil && v.controlsAvailable() && v.state.Paused &&
				v.state.Position == time.Second && !v.state.Moving
		})
		if v.Source().Path != original || !slices.Equal(v.segments.list.Ranges(), kept) || v.selection.rangeValue.interval != selected ||
			!v.segments.list.TrackMuted(1) || !v.segments.list.ClipMuted(0, 1) || v.segments.list.ClipMuted(1, 1) ||
			v.segments.list.AudioGainDB(-1, 1) != -3 || v.segments.list.AudioGainDB(1, 1) != -6 {
			t.Fatalf("reopening did not restore the original edit: %s", v.project.status)
		}
		if v.videoTransform() != visual {
			t.Fatal("reopening lost image transformations")
		}
	})
	if err := os.Rename(original, moved); err != nil {
		t.Fatal(err)
	}
	t.Run("preserve session until replacement is valid", func(t *testing.T) {
		h := newTransportHarness(t, fixture)
		h.editor = true
		v := h.v
		h.wait(func() bool { return v.controlsAvailable() && v.selection.rangeValue.ready() })
		before := v.Source()
		v.finishProjectPicker(projectOpen, 1, path, "")
		h.wait(func() bool { return v.project.task == nil })
		if v.project.missing == nil || v.picker == nil || v.picker.project != projectLocate || v.Source().Generation != before.Generation {
			t.Fatalf("missing source did not preserve the session and request a replacement: %s", v.project.status)
		}
		v.cancelPicker()
		h.wait(func() bool { v.pickFile(); return v.picker == nil })
		v.finishProjectPicker(projectLocate, 1, path, "")
		h.wait(func() bool { return v.project.task == nil })
		if v.project.missing == nil || v.Source().Generation != before.Generation {
			t.Fatal("invalid replacement discarded the current session")
		}
		v.finishProjectPicker(projectLocate, 1, moved, "")
		h.wait(func() bool { return v.project.task == nil && v.controlsAvailable() })
		if v.Source().Path != moved || v.project.path != path || v.project.missing != nil {
			t.Fatalf("project did not open with relocated video: %s", v.project.status)
		}
		if !slices.Equal(v.segments.list.Ranges(), kept) || v.segments.selected != 1 || v.selection.rangeValue.interval != selected {
			t.Fatal("kept ranges, order or active selection changed")
		}
		if v.videoTransform() != visual {
			t.Fatal("relocating the source lost image transformations")
		}
		e := v.encoding
		if e.mode != domain.Reencode || e.fps != 30 || v.cuts.format != domain.MKV || e.profile.Speed != "veryfast" ||
			e.profile.Resolution != (reencode.Resolution{Width: 1024, Height: 576}) || e.profile.ScaleMode != videogeometry.Fill ||
			!e.limitSize || !e.customSizeLimit || e.customMaxMB != "35.5" ||
			!e.excludedAudio[1] || e.audioGeneration != v.Source().Generation {
			t.Fatalf("project did not restore export settings: %+v", e)
		}
	})
}
