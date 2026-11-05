package preferences

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"video-editor/internal/domain"
	"video-editor/internal/exportfile"
)

func TestProfileFileRoundTripAndCollision(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "Revisão ##1.VEPROFILE")
	config := Defaults()
	config.Destination.Directory = dir
	profile := ExportProfile{Name: "Revisão ##1", Export: config.Export, Collision: exportfile.Overwrite}
	profile.Export.Mode, profile.Export.Container, profile.Export.FPS = domain.Reencode, domain.MKV, 60
	profile.Export.LimitSize, profile.Export.CustomSizeLimit, profile.Export.CustomMaxMB = true, true, "25.5"
	profile.Export.AudioOutput = domain.AudioOutput{Mix: true, SampleRate: 48000, Layout: "stereo", Average: true}
	if err := WriteProfile(ctx, path, profile); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"version": 1`) || strings.Contains(string(data), `"directory"`) {
		t.Fatalf("profile did not use the portable schema: %s", data)
	}
	if got, err := ReadProfile(ctx, path); err != nil || got != profile {
		t.Fatalf("profile round trip: %+v, %v", got, err)
	}
	profile.Name = "Replacement"
	if err := WriteProfile(ctx, path, profile); !errors.Is(err, os.ErrExist) {
		t.Fatalf("existing profile was accepted as a destination: %v", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != string(data) {
		t.Fatalf("existing file changed: %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := WriteProfile(cancelled, filepath.Join(dir, "cancelled.veprofile"), profile); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled export: %v", err)
	}
	if _, err := ReadProfile(cancelled, path); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled import: %v", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatalf("unexpected files after profile transfers: %v, %v", entries, err)
	}
}

func TestProfileFileRejectsUnsupportedData(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "test.veprofile")
	profile := ExportProfile{Name: "Review", Export: Defaults().Export, Collision: exportfile.Rename}
	if err := WriteProfile(ctx, path, profile); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	valid := string(data)
	for _, tc := range []struct {
		name, raw, errorText string
	}{
		{"future version", strings.Replace(valid, `"version": 1`, `"version": 2`, 1), "unsupported profile version 2"},
		{"missing version", strings.Replace(valid, `"version": 1,`, "", 1), "unsupported profile version 0"},
		{"unknown property", strings.Replace(valid, `"collision":`, `"directory": "elsewhere", "collision":`, 1), `unknown field "directory"`},
		{"nested unknown property", strings.Replace(valid, `"CRF":`, `"extra": true, "CRF":`, 1), `unknown field "extra"`},
		{"unsupported options", strings.Replace(valid, `"fps": 0`, `"fps": 60`, 1), "stream copy requires Source FPS"},
		{"trailing document", valid + "{}", "unexpected trailing profile data"},
		{"oversized", valid + strings.Repeat(" ", maxProfileBytes), "16 KiB"},
		{"invalid UTF-8", strings.Replace(valid, "Review", "\xff", 1), "UTF-8"},
		{"malformed", `{"version":1,"profile":`, "unexpected EOF"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.raw == valid {
				t.Fatal("test fixture was not changed")
			}
			if err := os.WriteFile(path, []byte(tc.raw), 0600); err != nil {
				t.Fatal(err)
			}
			if got, err := ReadProfile(ctx, path); got != (ExportProfile{}) || err == nil || !strings.Contains(err.Error(), tc.errorText) {
				t.Fatalf("import = %+v, %v, want %q", got, err, tc.errorText)
			}
		})
	}
	badExtension := filepath.Join(dir, "test.json")
	if err := WriteProfile(ctx, badExtension, profile); err == nil {
		t.Fatal("invalid output extension accepted")
	}
	if _, err := ReadProfile(ctx, badExtension); err == nil {
		t.Fatal("invalid input extension accepted")
	}
}
