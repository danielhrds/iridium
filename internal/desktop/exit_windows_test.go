//go:build native_smoke

package desktop

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/project"
)

// runExitScenario runs the editor until it closes; step returns true once the scenario ends.
// A forced close after the deadline reports scenarios that leave the window open.
func runExitScenario(t *testing.T, step func(v *Preview, prompt bool) bool) {
	t.Helper()
	timedOut := false
	watchdog := time.AfterFunc(20*time.Second, func() { timedOut = true; smokeWindow(7, 0, 0) })
	defer watchdog.Stop()
	finished := false
	err := RunVideo(VideoOptions{MediaPath: silentTransportVideo(t, lifecycleVideo(t)), LibraryPath: os.Getenv("VIDEO_EDITOR_MPV_DLL"), FFprobePath: os.Getenv("VIDEO_EDITOR_FFPROBE_PATH")}, func(v *Preview) {
		imgui.Begin("Preview")
		v.Draw()
		imgui.End()
		if !finished && v.controlsAvailable() && !v.exit.needsBaseline {
			finished = step(v, imgui.IsPopupOpenStr(exitPromptTitle))
		}
		smokeWake()
	})
	if err != nil {
		t.Fatal(err)
	}
	if timedOut || !finished {
		t.Fatalf("editor did not close as expected (timed out: %t, finished: %t)", timedOut, finished)
	}
}

func activateExitButton(label string) {
	if window := imgui.InternalFindWindowByName(exitPromptTitle); window != nil {
		imgui.InternalActivateItemByID(window.InternalIDStr(label))
	}
}

func TestExitWithoutEditsClosesImmediately(t *testing.T) {
	requested := false
	runExitScenario(t, func(v *Preview, prompt bool) bool {
		if prompt {
			t.Fatal("unchanged edit asked for confirmation")
		}
		if !requested {
			requested = true
			smokeWindow(3, 0, 0)
		}
		return true
	})
}

func TestExitPromptCancelAndDiscard(t *testing.T) {
	phase := 0
	runExitScenario(t, func(v *Preview, prompt bool) bool {
		switch phase {
		case 0:
			v.crop.flipH = !v.crop.flipH
			smokeWindow(3, 0, 0)
			phase = 1
		case 1:
			if prompt {
				imgui.CurrentIO().AddKeyEvent(imgui.KeyEscape, true)
				phase = 2
			}
		case 2:
			imgui.CurrentIO().AddKeyEvent(imgui.KeyEscape, false)
			phase = 3
		case 3:
			if !prompt {
				if v.closing || v.exit.approved {
					t.Fatal("Cancel closed the editor")
				}
				smokeWindow(3, 0, 0)
				phase = 4
			}
		case 4:
			if prompt {
				activateExitButton("Close without saving")
				return true
			}
		}
		return false
	})
}

func TestExitPromptSavesBeforeClosing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "close edição"+project.Extension)
	phase := 0
	runExitScenario(t, func(v *Preview, prompt bool) bool {
		switch phase {
		case 0:
			if !v.canSaveProject() {
				return false
			}
			v.crop.flipV = true
			smokeWindow(3, 0, 0)
			phase = 1
		case 1:
			if prompt {
				// The save picker result path, without the native dialog.
				v.exit.saving = true
				v.saveProject(path)
				if v.project.task == nil {
					t.Fatal("save did not start from the close prompt")
				}
				return true
			}
		}
		return false
	})
	document, err := project.Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if !document.Video.FlipV {
		t.Fatalf("saved project lost the edit: %+v", document.Video)
	}
}

func TestExitAfterSaveDoesNotAsk(t *testing.T) {
	path := filepath.Join(t.TempDir(), "saved"+project.Extension)
	phase := 0
	runExitScenario(t, func(v *Preview, prompt bool) bool {
		if prompt {
			t.Fatal("saved edit asked for confirmation")
		}
		switch phase {
		case 0:
			if !v.canSaveProject() {
				return false
			}
			v.crop.flipH = true
			v.saveProject(path)
			phase = 1
		case 1:
			if v.project.task == nil {
				if v.project.status != "Project saved." {
					t.Fatalf("save failed: %s", v.project.status)
				}
				smokeWindow(3, 0, 0)
				return true
			}
		}
		return false
	})
}

func TestExitPromptWarnsAboutRunningExport(t *testing.T) {
	phase := 0
	runExitScenario(t, func(v *Preview, prompt bool) bool {
		switch phase {
		case 0:
			v.frame.pending = true
			smokeWindow(3, 0, 0)
			phase = 1
		case 1:
			if prompt {
				v.frame.pending = false
				activateExitButton("Close anyway")
				return true
			}
		}
		return false
	})
}
