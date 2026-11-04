package project

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"video-editor/internal/domain"
	"video-editor/internal/editing"
	"video-editor/internal/exportfile"
	"video-editor/internal/reencode"
)

const (
	Extension = ".veproj"
	version   = 3
	maxBytes  = 4 << 20
)

type Document struct {
	Version   int                `json:"version"`
	Source    string             `json:"source"`
	Ranges    []domain.TimeRange `json:"kept_ranges"`
	Selection domain.TimeRange   `json:"selection"`
	Selected  int                `json:"selected_clip"`
	Export    Export             `json:"export"`
	Audio     editing.AudioMutes `json:"audio_mutes,omitzero"`
	Gains     editing.AudioGains `json:"audio_gains,omitzero"`
}

type Export struct {
	Container        domain.Container  `json:"container"`
	Mode             domain.ExportMode `json:"mode"`
	Profile          reencode.Profile  `json:"profile"`
	Preset           int               `json:"preset"`
	FPS              int64             `json:"fps"`
	LimitSize        bool              `json:"limit_size"`
	SizePresetMB     int               `json:"size_preset_mb"`
	CustomSizeLimit  bool              `json:"custom_size_limit"`
	CustomMaxMB      string            `json:"custom_max_mb"`
	CustomResolution bool              `json:"custom_resolution"`
	CustomSize       [2]int32          `json:"custom_size"`
	ExcludedAudio    []int             `json:"excluded_audio"`
}

func (d Document) validate() error {
	if d.Source == "" || strings.ContainsRune(d.Source, 0) ||
		(filepath.Separator == '\\' && strings.HasPrefix(filepath.ToSlash(d.Source), "//")) ||
		(!filepath.IsAbs(d.Source) && !filepath.IsLocal(d.Source)) {
		return errors.New("project has an invalid video reference")
	}
	if d.Selected < -1 || d.Selected >= len(d.Ranges) {
		return errors.New("project has an invalid selected clip")
	}
	e := d.Export
	if err := (domain.ExportSettings{Container: e.Container, Mode: e.Mode}).Validate(); err != nil {
		return err
	}
	if e.Profile.Name == "" || e.Preset < -1 || e.Preset >= len(reencode.BuiltinProfiles()) ||
		!slices.Contains([]int{20, 50, 200, 500}, e.SizePresetMB) {
		return errors.New("project has an invalid export preset")
	}
	if e.FPS != 0 && !slices.Contains(reencode.FrameRates(), domain.Rational{Numerator: e.FPS, Denominator: 1}) {
		return errors.New("project has an invalid output frame rate")
	}
	return nil
}

func Read(path string) (Document, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return Document{}, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return Document{}, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxBytes {
		return Document{}, errors.New("project must be a regular file of at most 4 MiB")
	}
	file, err := os.Open(path)
	if err != nil {
		return Document{}, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil {
		return Document{}, err
	}
	if len(data) > maxBytes {
		return Document{}, errors.New("project exceeds 4 MiB")
	}
	var header struct{ Version int }
	if err := json.Unmarshal(data, &header); err != nil {
		return Document{}, err
	}
	if header.Version < 1 || header.Version > version {
		return Document{}, fmt.Errorf("unsupported project version %d", header.Version)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var d Document
	if err := decoder.Decode(&d); err != nil {
		return Document{}, err
	}
	if err := d.validate(); err != nil {
		return Document{}, err
	}
	if !filepath.IsAbs(d.Source) {
		d.Source = filepath.Join(filepath.Dir(path), d.Source)
	}
	return d, nil
}

func Save(ctx context.Context, path string, d Document) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !strings.EqualFold(filepath.Ext(path), Extension) {
		return fmt.Errorf("project extension must be %s", Extension)
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	d.Source, err = filepath.Abs(d.Source)
	if err != nil {
		return err
	}
	if err := d.validate(); err != nil {
		return err
	}
	original, err := os.Stat(d.Source)
	if err != nil {
		return err
	}
	if !original.Mode().IsRegular() {
		return errors.New("the project video must be a regular file")
	}
	existing, err := os.Lstat(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if existing != nil {
		if !existing.Mode().IsRegular() || os.SameFile(original, existing) {
			return errors.New("choose a project file separate from the original video")
		}
		if _, err := Read(path); err != nil {
			return fmt.Errorf("refusing to replace an unreadable project: %w", err)
		}
	}
	if relative, err := filepath.Rel(filepath.Dir(path), d.Source); err == nil && filepath.IsLocal(relative) {
		d.Source = relative
	}
	d.Version = version
	data, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	if len(data) > maxBytes {
		return errors.New("project exceeds 4 MiB")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".project-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(data)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if err := errors.Join(writeErr, file.Close(), ctx.Err()); err != nil {
		return err
	}
	if existing == nil {
		return exportfile.Publish(file.Name(), path)
	}
	current, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !os.SameFile(existing, current) {
		return errors.New("project destination changed while saving")
	}
	return os.Rename(file.Name(), path)
}
