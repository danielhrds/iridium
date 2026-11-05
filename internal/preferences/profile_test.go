package preferences

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"video-editor/internal/domain"
	"video-editor/internal/exportfile"
	"video-editor/internal/reencode"
	"video-editor/internal/videogeometry"
)

func TestProfilesPersistWithExistingPreferences(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	config := Defaults()
	config.Version = 4
	config.Destination = Destination{Directory: dir, Collision: exportfile.Ask}
	config.Appearance.TextSize = 125
	data, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	w, _ := testWorker(t, path)
	config.Version = Version
	if got := w.Snapshot().Config; !got.Equal(config) {
		t.Fatalf("v4 migration changed existing preferences: %+v", got)
	}
	export := config.Export
	export.Mode, export.Container, export.FPS = domain.Reencode, domain.MKV, 60
	export.LimitSize, export.CustomSizeLimit, export.CustomMaxMB = true, true, "32.5"
	export.CustomResolution, export.CustomSize = true, [2]int32{1280, 720}
	export.Profile.Resolution = reencode.Resolution{Width: 1280, Height: 720}
	export.Profile.ScaleMode = videogeometry.Fill
	export.AudioOutput = domain.AudioOutput{Mix: true, SampleRate: 44100, Layout: "mono", Average: true}
	profile := ExportProfile{Name: "Revisão ##1", Export: export, Collision: exportfile.Rename}
	config.Profiles = []ExportProfile{profile}
	if !w.Submit(config) || w.Submit(config) {
		t.Fatal("valid profile was rejected or unchanged profile was resubmitted")
	}
	config.Profiles[0].Name = "Changed by caller"
	snapshot := w.Snapshot()
	snapshot.Config.Profiles[0].Name = "Changed in snapshot"
	finishWorker(t, w)
	reopened, _ := testWorker(t, path)
	config.Profiles[0] = profile
	if got := reopened.Snapshot().Config; !got.Equal(config) {
		t.Fatalf("profile or preferences changed after relaunch: %+v", got)
	}
	config.Export.FPS = 30
	if !reopened.Submit(config) || !reopened.ResetExport() {
		t.Fatal("could not change and reset export settings")
	}
	config.Export = Defaults().Export
	finishWorker(t, reopened)
	if got := fileConfig(t, path); !got.Equal(config) {
		t.Fatal("resetting export settings changed the saved profile or destination")
	}
}

func TestProfileValidation(t *testing.T) {
	base := ExportProfile{Name: "Review", Export: Defaults().Export, Collision: exportfile.Rename}
	base.Export.Mode = domain.Reencode
	for _, test := range []struct {
		name   string
		change func(*ExportProfile)
		want   string
	}{
		{"multiline name", func(p *ExportProfile) { p.Name = "Bad\nname" }, "profile name"},
		{"oversized name", func(p *ExportProfile) { p.Name = strings.Repeat("界", 65) }, "profile name"},
		{"unknown collision policy", func(p *ExportProfile) { p.Collision = "" }, "collision policy"},
		{"copy with FPS", func(p *ExportProfile) { p.Export.Mode, p.Export.FPS = domain.StreamCopy, 60 }, "Source FPS"},
		{"hybrid with size limit", func(p *ExportProfile) { p.Export.Mode, p.Export.LimitSize = domain.Hybrid, true }, "no maximum-size"},
		{"copy with resize", func(p *ExportProfile) {
			p.Export.Mode = domain.StreamCopy
			p.Export.Profile.Resolution = reencode.Resolution{Width: 320, Height: 180}
		}, "Source resolution"},
		{"MP4 with PCM", func(p *ExportProfile) { p.Export.Profile.AudioEncoder = "pcm_s16le" }, "PCM 16-bit audio requires MKV"},
		{"GPU with maximum size", func(p *ExportProfile) {
			p.Export.Profile.VideoEncoder, p.Export.Profile.Speed = "h264_amf", "balanced"
			p.Export.Profile.RateControl = reencode.ConstantQP
			p.Export.LimitSize = true
		}, "maximum file size requires"},
	} {
		t.Run(test.name, func(t *testing.T) {
			profile := base
			test.change(&profile)
			if err := profile.validate(); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("validation = %v, want %q", err, test.want)
			}
		})
	}
	same := base
	same.Name = "review"
	if err := validateProfiles([]ExportProfile{base, same}); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("duplicate name validation = %v", err)
	}
	if err := validateProfiles(make([]ExportProfile, maxProfiles+1)); err == nil || !strings.Contains(err.Error(), "up to 32") {
		t.Fatalf("oversized profile library validation = %v", err)
	}
	for _, mode := range []domain.ExportMode{domain.StreamCopy, domain.Hybrid, domain.Reencode} {
		profile := base
		profile.Export.Mode = mode
		if err := profile.validate(); err != nil {
			t.Errorf("valid %s profile rejected: %v", mode, err)
		}
	}
}
