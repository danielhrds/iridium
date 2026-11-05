//go:build native_smoke

package desktop

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/exportfile"
	"video-editor/internal/exportqueue"
	"video-editor/internal/preferences"
	"video-editor/internal/probe"
	"video-editor/internal/reencode"
)

func TestImportProfileNativeConflict(t *testing.T) {
	dir := t.TempDir()
	w := nativePreferences(t, filepath.Join(dir, "settings.json"))
	h := newPreviewHarnessOptions(t, VideoOptions{preferences: w})
	v := h.v
	original := preferences.ExportProfile{Name: "Review", Export: preferences.Defaults().Export, Collision: exportfile.Skip}
	if err := v.addExportProfile(original); err != nil {
		t.Fatal(err)
	}
	shared := original
	shared.Name, shared.Collision = "review", exportfile.Rename
	shared.Export.Mode, shared.Export.FPS = domain.Reencode, 60
	path := filepath.Join(dir, "shared.veprofile")
	if err := preferences.WriteProfile(context.Background(), path, shared); err != nil {
		t.Fatal(err)
	}
	v.requestProfileTransfer(nil)
	if v.picker == nil || v.picker.profile == nil {
		t.Fatal("profile import did not open its picker")
	}
	transfer := v.picker.profile
	v.cancelPicker()
	h.wait(func() bool { v.pickFile(); return v.picker == nil })
	if profiles := w.Snapshot().Config.Profiles; !slices.Equal(profiles, []preferences.ExportProfile{original}) {
		t.Fatal("cancelled picker changed the library")
	}
	transfer.transfer(context.Background(), path)
	v.finishProfileTransfer(1, transfer, "")
	if v.profiles.imported == nil || v.profiles.name != "review" {
		t.Fatalf("duplicate import did not ask for a name: %+v", v.profiles)
	}
	if err := v.confirmProfileName(); !errors.Is(err, preferences.ErrProfileNameInUse) {
		t.Fatalf("duplicate profile name accepted: %v", err)
	}
	v.profiles.name = "Review from file"
	if err := v.confirmProfileName(); err != nil {
		t.Fatal(err)
	}
	shared.Name = v.profiles.name
	config := w.Snapshot().Config
	if !slices.Equal(config.Profiles, []preferences.ExportProfile{original, shared}) ||
		v.exportPreferences() != preferences.Defaults().Export || v.destination.settings != preferences.DefaultDestination() {
		t.Fatalf("import changed the original profile or active settings: %+v", config)
	}
}

func TestInvalidProfileImportPreservesLibrary(t *testing.T) {
	dir := t.TempDir()
	w := nativePreferences(t, filepath.Join(dir, "settings.json"))
	h := newPreviewHarnessOptions(t, VideoOptions{preferences: w})
	v := h.v
	original := preferences.ExportProfile{Name: "Review", Export: preferences.Defaults().Export, Collision: exportfile.Skip}
	if err := v.addExportProfile(original); err != nil {
		t.Fatal(err)
	}
	before := w.Snapshot()
	shared := original
	shared.Export.Mode, shared.Export.FPS = domain.Reencode, 60
	path := filepath.Join(dir, "invalid.veprofile")
	if err := preferences.WriteProfile(context.Background(), path, shared); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	invalid := strings.Replace(string(data), `"profile": {`, `"profile": {"directory": "foreign folder",`, 1)
	if invalid == string(data) {
		t.Fatal("could not add the unsupported property to the fixture")
	}
	if err := os.WriteFile(path, []byte(invalid), 0600); err != nil {
		t.Fatal(err)
	}
	transfer := &profileTransfer{}
	transfer.transfer(context.Background(), path)
	v.finishProfileTransfer(1, transfer, "")
	if !strings.Contains(v.profiles.status, `unknown field "directory"`) || v.profiles.imported != nil {
		t.Fatalf("invalid profile was not rejected before name resolution: %+v", v.profiles)
	}
	after := w.Snapshot()
	if after.Revision != before.Revision || !after.Config.Equal(before.Config) ||
		v.exportPreferences() != before.Config.Export || v.destination.settings != before.Config.Destination {
		t.Fatal("invalid import changed the library or active settings")
	}
}

func TestSendToStartupLoadsProfile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	primary := nativePreferences(t, path)
	config := preferences.Defaults()
	config.Destination.Directory = t.TempDir()
	profile := preferences.ExportProfile{Name: "Review 60 FPS", Export: config.Export, Collision: exportfile.Skip}
	profile.Export.Mode, profile.Export.FPS = domain.Reencode, 60
	config.Profiles = []preferences.ExportProfile{profile}
	if !primary.Submit(config) {
		t.Fatal("could not save the profile for launch")
	}
	deadline := time.Now().Add(5 * time.Second)
	for state := primary.Snapshot(); state.Processed < state.Revision; state = primary.Snapshot() {
		if time.Now().After(deadline) {
			t.Fatal("preferences did not finish saving")
		}
		time.Sleep(10 * time.Millisecond)
	}
	reader := nativePreferences(t, path)
	h := newPreviewHarnessOptions(t, VideoOptions{preferences: reader, StartupProfile: profile.Name})
	v := h.v
	if v.exportPreferences() != profile.Export || v.destination.settings.Collision != profile.Collision ||
		v.destination.settings.Directory != config.Destination.Directory || v.importError != "" {
		t.Fatal("launch did not apply the saved profile and keep the current folder")
	}
	if state := reader.Snapshot(); !state.Config.Equal(config) || state.Revision != 0 || state.Error == "" {
		t.Fatal("opening with a profile changed the saved preferences or acquired the writer lock")
	}
}

func TestSendToStartupWithMissingProfile(t *testing.T) {
	fixture := filepath.Join("..", "..", ".cache", "media-fixtures", "fnd07-final", "first", "long-gop-60.mp4")
	if _, err := os.Stat(fixture); os.IsNotExist(err) {
		t.Skip("media fixtures unavailable")
	} else if err != nil {
		t.Fatal(err)
	}
	video := silentTransportVideo(t, fixture)
	dir := t.TempDir()
	w := nativePreferences(t, filepath.Join(dir, "settings.json"))
	config := preferences.Defaults()
	config.Export.Mode, config.Export.FPS = domain.Reencode, 24
	config.Destination = preferences.Destination{Directory: dir, Collision: exportfile.Ask}
	config.Appearance.Properties = preferences.PropertiesHidden
	config.Profiles = []preferences.ExportProfile{{Name: "Other profile", Export: config.Export, Collision: exportfile.Skip}}
	if !w.Submit(config) {
		t.Fatal("could not seed the saved preferences")
	}
	before := w.Snapshot()
	const missing = "Removed profile"
	h := newPreviewHarnessOptions(t, VideoOptions{MediaPath: video, preferences: w, StartupProfile: missing})
	h.editor = true
	v := h.v
	h.wait(func() bool { return v.controlsAvailable() && !v.Source().Loading && v.Source().Path == video })
	if !strings.Contains(v.importError, missing) || !v.layout.showInspector {
		t.Fatal("the unavailable profile was not reported on launch")
	}
	if v.exportPreferences() != config.Export || v.destination.settings != config.Destination ||
		v.encoding.worker != nil || v.trim.worker != nil {
		t.Fatal("launch did not retain the active preferences or started an export")
	}
	if after := w.Snapshot(); after.Revision != before.Revision || !after.Config.Equal(config) {
		t.Fatal("launch with a missing profile changed the saved preferences")
	}
}

func TestExportProfileNativeWorkflow(t *testing.T) {
	fixture, err := filepath.Abs(filepath.Join("..", "..", ".cache", "media-fixtures", "fnd07-final", "first", "long-gop-60.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(fixture); err != nil {
		t.Skip("media fixtures unavailable")
	}
	dir := t.TempDir()
	alternateFolder := t.TempDir()
	h := newPreviewHarness(t, fixture)
	v := h.v
	h.wait(func() bool { return v.controlsAvailable() && v.selection.rangeValue.ready() && !v.Source().Loading })
	v.player.SetPaused(true)
	h.wait(func() bool { return v.state.Paused })
	v.preferences = nativePreferences(t, filepath.Join(dir, "settings.json"))
	v.options.QueuePath = filepath.Join(dir, "queue.json")
	v.saveDestinationSettings(preferences.Destination{Directory: dir, Collision: exportfile.Rename})
	settings := preferences.Defaults().Export
	settings.Mode, settings.FPS = domain.Reencode, 30
	settings.Profile.Resolution = reencode.Resolution{Width: 320, Height: 180}
	settings.Profile.Speed = "veryfast"
	settings.LimitSize, settings.CustomSizeLimit, settings.CustomMaxMB = true, true, "0.75"
	settings.AudioOutput = domain.AudioOutput{Mix: true, SampleRate: 44100, Layout: "mono"}
	v.applyExportPreferences(settings)
	if err := v.saveExportProfile("Review"); err != nil {
		t.Fatal(err)
	}
	if err := v.saveExportProfile(" review "); err == nil {
		t.Fatal("duplicate profile name was accepted")
	}
	v.applyExportPreferences(preferences.Defaults().Export)
	v.saveDestinationSettings(preferences.Destination{Directory: alternateFolder, Collision: exportfile.Skip})
	if err := v.segments.list.Add(time.Second, 3*time.Second, v.state.Duration); err != nil {
		t.Fatal(err)
	}
	v.segments.selected = 0
	v.crop.flipH = true
	ranges, transform, source := v.segments.list.Ranges(), v.videoTransform(), v.Source().Path
	profile := v.preferences.Snapshot().Config.Profiles[0]
	v.applyExportProfile(profile)
	if v.exportPreferences() != settings || v.destination.settings.Collision != exportfile.Rename || v.destination.settings.Directory != alternateFolder {
		t.Fatal("applying the profile did not restore export options with the current folder")
	}
	if !slices.Equal(ranges, v.segments.list.Ranges()) || transform != v.videoTransform() || source != v.Source().Path {
		t.Fatal("applying the profile changed the project")
	}
	exportPath := func(name string) (string, string) {
		t.Helper()
		path := filepath.Join(alternateFolder, name+".mp4")
		if err := os.WriteFile(path, []byte("existing video"), 0600); err != nil {
			t.Fatal(err)
		}
		return path, filepath.Join(alternateFolder, name+" (2).mp4")
	}
	submit := func(path string) {
		t.Helper()
		picker := v.picker
		if picker == nil || picker.video == nil || picker.video.target.Policy != exportfile.Rename {
			t.Fatal("export picker did not capture the profile's policy")
		}
		v.cancelPicker()
		h.wait(func() bool { v.pickFile(); return v.picker == nil })
		picker.video.inspect(context.Background(), path)
		picker.status = 1
		v.finishVideoSave(picker, "")
	}
	v.prepareEncode(true)
	worker := v.encoding.worker
	if worker == nil {
		t.Fatal(v.encoding.error)
	}
	h.wait(func() bool { return !worker.Snapshot().Busy })
	if state := worker.Snapshot(); state.Plan == nil || state.Plan.Timeline().MaxBytes() != 750_000 {
		t.Fatalf("direct export did not prepare the saved size limit: %+v", state)
	}
	directPath, directResult := exportPath("direct")
	v.requestEncodeSave()
	submit(directPath)
	h.waitFor(20*time.Second, func() bool { return !worker.Snapshot().Busy })
	if state := worker.Snapshot(); state.Result.Path != directResult || state.Error != "" {
		t.Fatalf("direct export failed: %+v", state)
	}
	m := v.ensureQueue()
	h.wait(func() bool { return m.Snapshot().Loaded })
	queuePath, queueResult := exportPath("queued")
	v.requestQueueEncode(true)
	submit(queuePath)
	v.setExportMode(domain.StreamCopy)
	v.saveDestinationSettings(preferences.Destination{Directory: alternateFolder, Collision: exportfile.Skip})
	if input, ok := m.CopyInput(1); !ok || input.Collision != exportfile.Rename || input.Request.Settings.FrameRate == nil ||
		input.Request.Settings.FrameRate.Numerator != 30 || input.Request.Settings.Audio != settings.AudioOutput || input.Profile != settings.Profile {
		t.Fatalf("queue did not preserve the applied settings: %+v", input)
	}
	m.Start()
	h.waitFor(20*time.Second, func() bool { return !m.Snapshot().Enabled && m.Snapshot().RunningID == 0 })
	if rows := m.Rows(); len(rows) != 1 || rows[0].State != exportqueue.Completed {
		t.Fatalf("queued export failed: %+v", rows)
	}
	for _, path := range []string{directPath, queuePath} {
		if data, err := os.ReadFile(path); err != nil || string(data) != "existing video" {
			t.Fatalf("existing destination was changed: %v", err)
		}
	}
	for _, path := range []string{directResult, queueResult} {
		metadata, err := probe.Read(context.Background(), v.options.FFprobePath, path)
		if err != nil {
			t.Fatal(err)
		}
		if len(metadata.Streams) != 2 || metadata.Size == nil || *metadata.Size > 750_000 {
			t.Fatalf("unexpected export streams or size: %+v", metadata)
		}
		video, audio := metadata.Streams[0].Video, metadata.Streams[1].Audio
		if video == nil || video.Width != 320 || video.Height != 180 || video.AverageFrameRate == nil ||
			*video.AverageFrameRate != (domain.Rational{Numerator: 30, Denominator: 1}) ||
			audio == nil || audio.Channels != 1 || audio.SampleRate == nil || *audio.SampleRate != 44100 {
			t.Fatalf("export lost video or audio settings: %+v", metadata.Streams)
		}
	}
}
