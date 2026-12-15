package desktop

/*
#include "native_windows.h"
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/update"
)

// updateCheckInterval is how often a running app looks for a new release after the check at start.
const updateCheckInterval = 24 * time.Hour

type updateState int

const (
	updateIdle updateState = iota
	updateChecking
	updateCurrent
	updateAvailable
	updateDownloading
	updateFailed
)

// updateControls runs the release checks on one goroutine owned by the Preview, which cancels it
// on close. The UI thread reads results from channels; the checker wakes the host only when a
// result arrives, so an idle app has no periodic frames.
type updateControls struct {
	cancel   context.CancelFunc
	requests chan struct{}
	results  chan updateResult
	done     chan error

	state      updateState
	plan       update.Plan
	installDir string
	writable   bool
	err        string
	manual     bool
	open       bool
	dismissed  update.Version
	progress   atomic.Int64

	chipVersion update.Version
	chipText    string
	sizeText    string
	notes       releaseNotesView
}

type updateResult struct {
	plan       update.Plan
	newer      bool
	installDir string
	writable   bool
	err        error
}

// startUpdates begins checking for releases in the background when this build can install them.
func (v *Preview) startUpdates() {
	u := &v.updates
	if !update.Available() || u.cancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	u.cancel = cancel
	u.requests = make(chan struct{}, 1)
	u.results = make(chan updateResult, 1)
	u.requests <- struct{}{}
	go runUpdateChecks(ctx, u.requests, u.results)
}

func (v *Preview) stopUpdates() {
	if u := &v.updates; u.cancel != nil {
		u.cancel()
		u.cancel = nil
	}
}

func runUpdateChecks(ctx context.Context, requests <-chan struct{}, results chan<- updateResult) {
	exe, err := os.Executable()
	installDir := ""
	if err == nil {
		installDir = filepath.Dir(exe)
		update.CleanUp(installDir)
	}
	client := update.NewClient()
	timer := time.NewTimer(updateCheckInterval)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-requests:
		case <-timer.C:
		}
		timer.Reset(updateCheckInterval)
		result := updateResult{installDir: installDir, err: err}
		if err == nil {
			result = checkRelease(ctx, client, installDir)
		}
		select {
		case results <- result:
			C.host_wake()
		case <-ctx.Done():
			return
		}
	}
}

func checkRelease(ctx context.Context, client *update.Client, installDir string) updateResult {
	result := updateResult{installDir: installDir, writable: update.Writable(installDir)}
	release, err := client.Latest(ctx)
	if err != nil {
		result.err = err
		return result
	}
	current, _ := update.ParseVersion(update.CurrentVersion())
	if !release.Version.Newer(current) {
		result.plan.Release = release
		return result
	}
	result.newer = true
	result.plan, result.err = client.Prepare(ctx, release, installDir)
	return result
}

// syncUpdates applies finished checks and downloads on the UI thread.
func (v *Preview) syncUpdates() {
	u := &v.updates
	select {
	case result := <-u.results:
		u.installDir, u.writable = result.installDir, result.writable
		switch {
		case result.err != nil:
			// A failed automatic check stays quiet; only a check the person asked for reports it.
			if u.manual {
				u.state, u.err = updateFailed, result.err.Error()
			} else if u.state == updateChecking {
				u.state = updateIdle
			}
		case result.newer && len(result.plan.Files) > 0:
			u.state, u.plan, u.err = updateAvailable, result.plan, ""
		default:
			u.state, u.plan, u.err = updateCurrent, result.plan, ""
		}
		u.manual = false
	default:
	}
	if u.done != nil {
		select {
		case err := <-u.done:
			u.done = nil
			if err != nil {
				u.state, u.err = updateFailed, err.Error()
				return
			}
			v.restartAfterUpdate()
		default:
		}
	}
}

// requestUpdateCheck runs a check now, for Help › Check for updates.
func (v *Preview) requestUpdateCheck() {
	u := &v.updates
	u.open, u.manual, u.err = true, true, ""
	if u.state == updateDownloading {
		return
	}
	u.state = updateChecking
	select {
	case u.requests <- struct{}{}:
	default:
	}
}

func (v *Preview) updateBlocked() string {
	switch {
	case v.unsavedEdits():
		return "Save or discard your edits first; updating restarts Iridium."
	case v.exportRunning():
		return "Wait for the export to finish; updating restarts Iridium."
	case !v.updates.writable:
		return "Iridium's folder is read-only, so the update cannot replace its files. Download the release from GitHub instead."
	}
	return ""
}

func (v *Preview) beginUpdateDownload() {
	u := &v.updates
	if u.state != updateAvailable || v.updateBlocked() != "" {
		return
	}
	staging := filepath.Join(u.installDir, ".update-staging")
	plan, installDir := u.plan, u.installDir
	u.state, u.err = updateDownloading, ""
	u.progress.Store(0)
	u.done = make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	previous := u.cancel
	u.cancel = func() { cancel(); previous() }
	go func(done chan<- error) {
		os.RemoveAll(staging)
		err := update.NewClient().Download(ctx, plan, staging, func(n int64) {
			u.progress.Store(n)
			C.host_wake()
		})
		if err == nil {
			err = update.Install(plan, staging, installDir)
		}
		os.RemoveAll(staging)
		if errors.Is(err, context.Canceled) {
			err = errors.New("the update was cancelled")
		}
		done <- err
		C.host_wake()
	}(u.done)
}

// restartAfterUpdate starts the updated executable and closes this one. updateBlocked already
// made sure there is nothing to save or wait for.
func (v *Preview) restartAfterUpdate() {
	exe, err := os.Executable()
	if err == nil {
		err = exec.Command(exe).Start()
	}
	if err != nil {
		v.updates.state = updateFailed
		v.updates.err = "The update is installed, but Iridium could not restart: " + err.Error() + ". Open it again."
		return
	}
	v.exit.approved = true
}

// drawUpdateChip shows "Update x.y.z" left of right when a release is ready. It returns the new
// right edge.
func (v *Preview) drawUpdateChip(right, y, height float32, record func()) float32 {
	u := &v.updates
	if u.state != updateAvailable && u.state != updateDownloading || u.plan.Release.Version == u.dismissed && u.state == updateAvailable {
		return right
	}
	s := uiScale()
	if u.chipText == "" || u.chipVersion != u.plan.Release.Version {
		u.chipVersion = u.plan.Release.Version
		u.chipText = "Update " + u.chipVersion.String()
	}
	w := imgui.CalcTextSize(u.chipText).X + 30*s
	right -= w
	imgui.SetCursorScreenPos(imgui.Vec2{X: right, Y: y})
	if drawFilledButton("###toolbar_update", "", imgui.Vec2{X: w, Y: height}) {
		u.open = true
	}
	record()
	if imgui.IsItemHovered() {
		imgui.SetTooltip("Iridium " + u.chipVersion.String() + " is available")
	}
	dl := imgui.WindowDrawList()
	min := imgui.ItemRectMin()
	r := 3 * s
	dl.AddCircleFilled(imgui.Vec2{X: min.X + 11*s, Y: min.Y + height*0.5}, r, themeU32(themeColAccent, 1))
	ts := imgui.CalcTextSize(u.chipText)
	dl.AddTextVec2(imgui.Vec2{X: min.X + 20*s, Y: min.Y + (height-ts.Y)*0.5}, themeU32(themeColText, 1), u.chipText)
	return right - 6*s
}

func (v *Preview) drawUpdateDialog() {
	u := &v.updates
	const popupID = "Update Iridium###update_dialog"
	if u.open {
		imgui.OpenPopupStr(popupID)
		u.open = false
	}
	if !imgui.IsPopupOpenStr(popupID) {
		return
	}
	s := uiScale()
	prepareModalPopup(460 * s)
	pushModalDialogStyle()
	open := imgui.BeginPopupModalV(popupID, nil, imgui.WindowFlagsAlwaysAutoResize|imgui.WindowFlagsNoSavedSettings)
	popModalDialogStyle()
	if !open {
		return
	}
	defer imgui.EndPopup()
	current := update.CurrentVersion()
	closeLabel := "Close###update_close"
	switch u.state {
	case updateChecking:
		imgui.TextUnformatted("Checking GitHub for a new release…")
	case updateCurrent:
		imgui.TextWrapped("Iridium " + current + " is up to date.")
	case updateFailed:
		drawNoticeCard(u.err, themeColDanger)
	case updateIdle:
		imgui.TextWrapped("Iridium " + current + ". Updates are checked when Iridium starts and once a day.")
	case updateAvailable, updateDownloading:
		release := u.plan.Release
		imgui.TextWrapped("Iridium " + release.Version.String() + " is available. You have " + current + ".")
		if u.sizeText == "" || u.chipVersion != release.Version {
			files := "files"
			if len(u.plan.Files) == 1 {
				files = "file"
			}
			u.sizeText = fmt.Sprintf("Downloads %.1f MB (%d %s). Each file is checked against the release signature before anything is replaced.", float64(u.plan.Bytes)/(1<<20), len(u.plan.Files), files)
		}
		drawMutedWrapped(u.sizeText)
		if release.Notes != "" {
			imgui.Dummy(imgui.Vec2{Y: 6 * s})
			drawSectionLabel("WHAT'S NEW")
			imgui.BeginChildStrV("##update_notes", imgui.Vec2{X: 440 * s, Y: 180 * s}, imgui.ChildFlagsBorders, 0)
			u.notes.draw(release.Notes, imgui.ContentRegionAvail().X)
			imgui.EndChild()
		}
		imgui.Dummy(imgui.Vec2{Y: 8 * s})
		if u.state == updateDownloading {
			fraction := float32(0)
			if u.plan.Bytes > 0 {
				fraction = float32(u.progress.Load()) / float32(u.plan.Bytes)
			}
			imgui.ProgressBarV(fraction, imgui.Vec2{X: 440 * s, Y: 0}, "")
			imgui.TextDisabled("Downloading and checking the update…")
		} else if blocked := v.updateBlocked(); blocked != "" {
			drawNoticeCard(blocked, themeColWarn)
			if !u.writable && release.Page != "" {
				imgui.Dummy(imgui.Vec2{Y: 4 * s})
				if drawFilledButton("###update_open_page", "Open release page", imgui.Vec2{}) {
					openURL(release.Page)
				}
			}
		} else {
			if accentButton("Download and restart###update_install", imgui.Vec2{X: 180 * s, Y: 28 * s}) {
				v.beginUpdateDownload()
			}
			imgui.SameLineV(0, 6*s)
			if drawFilledButton("###update_later", "Later", imgui.Vec2{X: 80 * s}) {
				u.dismissed = release.Version
				imgui.CloseCurrentPopup()
			}
			return
		}
	}
	imgui.Dummy(imgui.Vec2{Y: 8 * s})
	if u.state == updateDownloading {
		if drawFilledButton("###update_cancel", "Cancel", imgui.Vec2{X: 80 * s}) {
			v.stopUpdates()
			v.startUpdates()
		}
		return
	}
	if drawFilledButton(closeLabel, "Close", imgui.Vec2{X: 80 * s}) || imgui.IsKeyPressedBoolV(imgui.KeyEscape, false) {
		imgui.CloseCurrentPopup()
	}
}

func openURL(url string) {
	verb, _ := syscall.UTF16PtrFromString("open")
	target, err := syscall.UTF16PtrFromString(url)
	if err != nil {
		return
	}
	syscall.NewLazyDLL("shell32.dll").NewProc("ShellExecuteW").Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(target)), 0, 0, 1)
}
