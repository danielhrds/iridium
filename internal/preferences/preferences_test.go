package preferences

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/exportfile"
	"video-editor/internal/reencode"
	"video-editor/internal/shortcuts"
)

func testWorker(t *testing.T, path string) (*Worker, <-chan struct{}) {
	t.Helper()
	wake := make(chan struct{}, 1)
	w := Open(path, func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	})
	t.Cleanup(func() { finishWorker(t, w) })
	return w, wake
}

func finishWorker(t *testing.T, w *Worker) {
	t.Helper()
	w.Close()
	select {
	case <-w.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("preferences did not flush and close")
	}
}

func awaitPreferences(t *testing.T, w *Worker, wake <-chan struct{}) State {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for {
		state := w.Snapshot()
		if state.Processed == state.Revision {
			return state
		}
		select {
		case <-wake:
		case <-deadline.C:
			t.Fatal("preferences did not finish saving")
		}
	}
}

func fileConfig(t *testing.T, path string) Config {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	config, migrated, err := decode(data)
	if err != nil || migrated {
		t.Fatalf("saved preferences are not current: %v, migrated=%t", err, migrated)
	}
	return config
}

func TestPreferencesPersistLatestValidOptions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	w, _ := testWorker(t, path)
	if !w.Snapshot().Config.Equal(Defaults()) || w.Submit(Defaults()) {
		t.Fatal("unchanged defaults became a save request")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("opening unchanged defaults wrote a config file: %v", err)
	}
	want := Defaults()
	want.Export.Mode, want.Export.Container = domain.Reencode, domain.MKV
	want.Export.Profile.VideoEncoder, want.Export.Profile.Speed = "libx265", "fast"
	want.Export.Profile.RateControl = reencode.AverageBitrate
	want.Export.Profile.Resolution = reencode.Resolution{Width: 1280, Height: 720}
	want.Export.FPS, want.Export.LimitSize = 60, true
	want.Export.AudioOutput = domain.AudioOutput{Mix: true, SampleRate: 48000, Layout: "stereo"}
	for n := range 100 {
		want.Export.Profile.VideoKbps = 2000 + n
		if !w.Submit(want) {
			t.Fatal("new valid preferences rejected")
		}
	}
	invalid := want
	invalid.Export.FPS = 23
	if w.Submit(invalid) || !w.Snapshot().Config.Equal(want) {
		t.Fatal("invalid input replaced the latest valid preferences")
	}
	finishWorker(t, w)
	if state := w.Snapshot(); state.Error != "" || state.Revision != state.Processed {
		t.Fatalf("shutdown lost pending changes: %+v", state)
	}
	if got := fileConfig(t, path); !got.Equal(want) {
		t.Fatalf("latest options were not saved: %+v", got)
	}
	reopened, _ := testWorker(t, path)
	if !reopened.Snapshot().Config.Equal(want) {
		t.Fatal("preferences changed after relaunch")
	}
	if w.Submit(Defaults()) || w.Reset() {
		t.Fatal("closed preferences accepted changes")
	}
	if matches, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".settings-*")); len(matches) != 0 {
		t.Fatal("temporary settings files retained", matches)
	}
}

func TestPreferencesMigrateMissingFields(t *testing.T) {
	for _, raw := range []string{`{"export":{"fps":60}}`, `{"version":0,"export":{"fps":60}}`, `{"version":1,"export":{"fps":60}}`} {
		t.Run(raw, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "settings.json")
			if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
				t.Fatal(err)
			}
			w, _ := testWorker(t, path)
			want := Defaults()
			want.Export.FPS = 60
			if !w.Snapshot().Config.Equal(want) {
				t.Fatal("missing fields did not inherit defaults")
			}
			finishWorker(t, w)
			if got := fileConfig(t, path); !got.Equal(want) {
				t.Fatal("migration lost existing fields")
			}
		})
	}
}

func TestAppearanceMigrationFromVersionTwo(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	raw := `{"version":2,"export":{"fps":60},"shortcuts":{"split":{"primary":{"key":"K","ctrl":true}}}}`
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	w, _ := testWorker(t, path)
	finishWorker(t, w)
	want := Defaults()
	want.Export.FPS = 60
	want.Shortcuts.Split.Primary = shortcuts.Chord{Key: "K", Ctrl: true}
	if got := fileConfig(t, path); !got.Equal(want) {
		t.Fatalf("appearance migration changed existing settings: %+v", got)
	}
}

func TestNewShortcutsYieldToExistingKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	raw := `{"version":7,"export":{"fps":60},"shortcuts":{"previous_frame":{"primary":{"key":"Left","ctrl":true}},"split":{"primary":{"key":"K"}}}}`
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	w, _ := testWorker(t, path)
	finishWorker(t, w)
	got := fileConfig(t, path)
	b := got.Shortcuts
	if b.PreviousFrame.Primary != (shortcuts.Chord{Key: "Left", Ctrl: true}) || b.Split.Primary != (shortcuts.Chord{Key: "K"}) {
		t.Fatalf("migration changed the user's keys: %+v", b)
	}
	if b.PreviousVideo != (shortcuts.Binding{}) || b.PauseHere != (shortcuts.Binding{}) {
		t.Fatalf("new actions kept conflicting defaults: previous video %v, pause here %v", b.PreviousVideo, b.PauseHere)
	}
	if b.NextVideo != shortcuts.Defaults().NextVideo || !got.Playback.StopReturnsToStart {
		t.Fatalf("non-conflicting defaults were not applied: %+v", got)
	}
}

func TestDestinationMigrationAndPersistence(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	raw := `{"version":3,"export":{"fps":60},"appearance":{"text_size":125}}`
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	w, _ := testWorker(t, path)
	want := Defaults()
	want.Export.FPS, want.Appearance.TextSize = 60, 125
	if got := w.Snapshot().Config; !got.Equal(want) || got.Destination.Collision != exportfile.Rename {
		t.Fatalf("migration did not add Rename while preserving existing preferences: %+v", got)
	}
	want.Destination = Destination{Directory: dir, Collision: exportfile.Skip}
	if !w.Submit(want) {
		t.Fatal("destination preferences rejected")
	}
	invalid := want
	invalid.Destination.Directory = "relative"
	if w.Submit(invalid) || !w.Snapshot().Config.Equal(want) {
		t.Fatal("relative export folder was accepted")
	}
	finishWorker(t, w)
	if got := fileConfig(t, path); !got.Equal(want) {
		t.Fatalf("saved destination preferences = %+v", got.Destination)
	}
}

func TestShortcutPersistenceAndIndependentResets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	w, _ := testWorker(t, path)
	want := Defaults()
	want.Export.FPS = 60
	want.Shortcuts.Split.Primary = shortcuts.Chord{Key: "K", Ctrl: true, Shift: true}
	want.Shortcuts.Undo = shortcuts.Binding{}
	want.Appearance = Appearance{TextSize: 150, ShowQueue: true, Properties: PropertiesHidden}
	if !w.Submit(want) || w.Submit(want) {
		t.Fatal("changed shortcuts were rejected or unchanged settings were resubmitted")
	}
	invalid := want
	invalid.Shortcuts.Split.Primary = invalid.Shortcuts.PlayPause.Primary
	if w.Submit(invalid) || !w.Snapshot().Config.Equal(want) {
		t.Fatal("conflicting shortcuts replaced valid settings")
	}
	finishWorker(t, w)
	w, _ = testWorker(t, path)
	if !w.Snapshot().Config.Equal(want) {
		t.Fatal("relaunch lost shortcuts, export settings or appearance")
	}
	if !w.ResetExport() {
		t.Fatal("export reset rejected")
	}
	want.Export = Defaults().Export
	if !w.Snapshot().Config.Equal(want) {
		t.Fatal("export reset changed shortcuts or appearance")
	}
	want.Export.FPS = 30
	w.Submit(want)
	if !w.ResetShortcuts() {
		t.Fatal("shortcut reset rejected")
	}
	want.Shortcuts = shortcuts.Defaults()
	if !w.Snapshot().Config.Equal(want) {
		t.Fatal("shortcut reset changed export settings or appearance")
	}
	want.Shortcuts.Split.Primary = shortcuts.Chord{Key: "K", Ctrl: true}
	w.Submit(want)
	if !w.ResetAppearance() {
		t.Fatal("appearance reset rejected")
	}
	want.Appearance = DefaultAppearance()
	finishWorker(t, w)
	if !fileConfig(t, path).Equal(want) {
		t.Fatal("appearance reset changed export settings or shortcuts, or was not saved")
	}
}

func TestInvalidShortcutFilesArePreserved(t *testing.T) {
	for _, raw := range []string{
		`{"version":2,"shortcuts":{"split":{"primary":{"key":"Space"}}}}`,
		`{"version":2,"shortcuts":{"split":{"primary":{"key":"Escape"}}}}`,
		`{"version":2,"shortcuts":{"unknown":{}}}`,
	} {
		t.Run(raw, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "settings.json")
			if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
				t.Fatal(err)
			}
			w, _ := testWorker(t, path)
			if state := w.Snapshot(); !state.Config.Equal(Defaults()) || state.Notice == "" {
				t.Fatalf("invalid bindings were not diagnosed: %+v", state)
			}
			finishWorker(t, w)
			backups, _ := filepath.Glob(path + ".backup-*")
			if len(backups) != 1 {
				t.Fatal("missing invalid-shortcut backup")
			}
			data, err := os.ReadFile(backups[0])
			if err != nil || string(data) != raw {
				t.Fatal("invalid shortcuts were not preserved")
			}
		})
	}
}

func TestInvalidPreferencesAreBackedUp(t *testing.T) {
	for _, raw := range []string{
		`null`, `[]`, `{"version":1`, `{"version":1,"unknown":true}`, `{"export":{"fps":23}}`,
		`{"version":3,"appearance":{"text_size":200}}`, `{"version":3,"appearance":{"properties":"unknown"}}`,
		strings.Repeat("x", maxBytes+1),
	} {
		t.Run(strings.TrimSpace(raw[:min(len(raw), 40)]), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "settings.json")
			if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
				t.Fatal(err)
			}
			w, _ := testWorker(t, path)
			if state := w.Snapshot(); !state.Config.Equal(Defaults()) || state.Notice == "" || state.Error != "" {
				t.Fatalf("invalid file did not recover safely: %+v", state)
			}
			finishWorker(t, w)
			if !fileConfig(t, path).Equal(Defaults()) {
				t.Fatal("invalid preferences were not replaced with defaults")
			}
			backups, err := filepath.Glob(path + ".backup-*")
			if err != nil || len(backups) != 1 {
				t.Fatalf("missing recovery backup: %v, %v", backups, err)
			}
			data, err := os.ReadFile(backups[0])
			if err != nil || string(data) != raw {
				t.Fatal("backup did not preserve the original contents")
			}
		})
	}
}

func TestNewerPreferencesRequireExplicitReset(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	raw := fmt.Sprintf(`{"version":%d,"future":{"data":true},"export":"a different schema"}`, Version+1)
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	w, wake := testWorker(t, path)
	if state := w.Snapshot(); !state.Config.Equal(Defaults()) || state.Notice == "" {
		t.Fatal("newer version was not diagnosed")
	}
	config := Defaults()
	config.Export.FPS = 60
	w.Submit(config)
	if state := awaitPreferences(t, w, wake); state.Error == "" {
		t.Fatal("saving over a newer version was accepted")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != raw {
		t.Fatal("newer file was modified")
	}
	if !w.Reset() {
		t.Fatal("explicit reset rejected")
	}
	finishWorker(t, w)
	if !fileConfig(t, path).Equal(Defaults()) || w.Snapshot().Error != "" || w.Snapshot().Notice != "" {
		t.Fatal("explicit reset did not recover preferences")
	}
	backups, _ := filepath.Glob(path + ".backup-*")
	if len(backups) != 1 {
		t.Fatal("newer version was not preserved")
	}
	if data, err := os.ReadFile(backups[0]); err != nil || string(data) != raw {
		t.Fatal("newer-version backup changed contents")
	}
}

func TestPreferencesLockAndExternalChanges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	w, wake := testWorker(t, path)
	config := Defaults()
	config.Export.FPS = 30
	w.Submit(config)
	if state := awaitPreferences(t, w, wake); state.Error != "" {
		t.Fatal(state.Error)
	}
	other, _ := testWorker(t, path)
	if other.Snapshot().Error == "" {
		t.Fatal("second instance acquired the same preferences")
	}
	if !other.Snapshot().Config.Equal(config) {
		t.Fatal("second instance could not read the saved preferences")
	}
	other.Reset()
	finishWorker(t, other)
	if !fileConfig(t, path).Equal(config) {
		t.Fatal("second instance overwrote preferences")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	external := strings.Replace(string(data), `"fps": 30`, `"fps": 60`, 1)
	if external == string(data) || len(external) != len(data) {
		t.Fatal("external fixture must retain the same byte count")
	}
	replacement := path + ".replacement"
	if err := os.WriteFile(replacement, []byte(external), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(replacement, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, path); err != nil {
		t.Fatal(err)
	}
	config.Export.FPS = 120
	w.Submit(config)
	if state := awaitPreferences(t, w, wake); !strings.Contains(state.Error, "changed outside") {
		t.Fatalf("external changes were not protected: %+v", state)
	}
	finishWorker(t, w)
	if data, err := os.ReadFile(path); err != nil || string(data) != external {
		t.Fatal("external configuration was overwritten")
	}
}
