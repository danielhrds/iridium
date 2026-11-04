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
	"video-editor/internal/videogeometry"
)

const (
	Extension = ".veproj"
	version   = 10
	maxBytes  = 4 << 20
)

type Document struct {
	Version       int                      `json:"version"`
	Source        string                   `json:"source"`
	Ranges        []domain.TimeRange       `json:"kept_ranges"`
	Selection     domain.TimeRange         `json:"selection"`
	Selected      int                      `json:"selected_clip"`
	Export        Export                   `json:"export"`
	Audio         editing.AudioMutes       `json:"audio_mutes,omitzero"`
	Gains         editing.AudioGains       `json:"audio_gains,omitzero"`
	Detachments   editing.AudioDetachments `json:"audio_detachments,omitzero"`
	ImportedAudio []domain.AudioReference  `json:"imported_audio,omitempty"`
	Video         domain.VideoTransform    `json:"video,omitzero"`
}

type Export struct {
	Container             domain.Container   `json:"container"`
	Mode                  domain.ExportMode  `json:"mode"`
	Profile               reencode.Profile   `json:"profile"`
	Preset                int                `json:"preset"`
	FPS                   int64              `json:"fps"`
	LimitSize             bool               `json:"limit_size"`
	SizePresetMB          int                `json:"size_preset_mb"`
	CustomSizeLimit       bool               `json:"custom_size_limit"`
	CustomMaxMB           string             `json:"custom_max_mb"`
	CustomResolution      bool               `json:"custom_resolution"`
	CustomSize            [2]int32           `json:"custom_size"`
	ExcludedAudio         []int              `json:"excluded_audio"`
	ExcludedImportedAudio []uint64           `json:"excluded_imported_audio,omitempty"`
	AudioOutput           domain.AudioOutput `json:"audio_output,omitzero"`
}

func (d Document) validate() error {
	if err := d.Video.Validate(); err != nil {
		return err
	}
	if !validMediaReference(d.Source) {
		return errors.New("project has an invalid video reference")
	}
	if len(d.ImportedAudio) > domain.MaxImportedAudioClips {
		return fmt.Errorf("project supports at most %d imported audio fragments", domain.MaxImportedAudioClips)
	}
	ids := make(map[uint64]bool)
	tracks := make(map[uint64]string)
	trackCount := 0
	for _, audio := range d.ImportedAudio {
		if !validMediaReference(audio.Path) {
			return errors.New("project has an invalid imported audio reference")
		}
		if audio.SourceStart < 0 || audio.SourceEnd != 0 && audio.SourceEnd <= audio.SourceStart || audio.GainDB < domain.MinCombinedAudioGainDB || audio.GainDB > domain.MaxCombinedAudioGainDB || audio.SourceStream < -1 || audio.Detached && audio.SourceStream < 0 {
			return errors.New("project has invalid imported audio settings")
		}
		if audio.ID != 0 {
			if ids[audio.ID] {
				return errors.New("project contains duplicated audio clip identities")
			}
			ids[audio.ID] = true
		}
		path, found := tracks[audio.Track]
		if audio.Track == 0 || !found {
			trackCount++
			tracks[audio.Track] = audio.Path
		} else if path != audio.Path {
			return errors.New("project audio fragments on a track reference different files")
		}
	}
	if trackCount > domain.MaxImportedAudio {
		return fmt.Errorf("project supports at most %d imported audio tracks", domain.MaxImportedAudio)
	}
	if d.Selected < -1 || d.Selected >= len(d.Ranges) {
		return errors.New("project has an invalid selected clip")
	}
	e := d.Export
	if e.Profile.ScaleMode > videogeometry.Stretch {
		return errors.New("project has an invalid output scaling mode")
	}
	if err := e.AudioOutput.Validate(); err != nil {
		return err
	}
	excluded := make(map[uint64]bool, len(e.ExcludedImportedAudio))
	for _, track := range e.ExcludedImportedAudio {
		if _, found := tracks[track]; track == 0 || !found || excluded[track] {
			return errors.New("project contains an invalid or duplicated excluded audio track")
		}
		excluded[track] = true
	}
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

func validMediaReference(path string) bool {
	return path != "" && !strings.ContainsRune(path, 0) &&
		(filepath.Separator != '\\' || !strings.HasPrefix(filepath.ToSlash(path), "//")) &&
		(filepath.IsAbs(path) || filepath.IsLocal(path))
}

func relativeMediaReference(projectPath, mediaPath string) string {
	if relative, err := filepath.Rel(filepath.Dir(projectPath), mediaPath); err == nil && filepath.IsLocal(relative) {
		return relative
	}
	return mediaPath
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
	if d.Version < 6 {
		for i := range d.ImportedAudio {
			d.ImportedAudio[i].SourceStream = -1
		}
	}
	if d.Version < 7 {
		seen := make(map[uint64]bool)
		for _, audio := range d.ImportedAudio {
			if audio.Detached && slices.Contains(d.Export.ExcludedAudio, audio.SourceStream) && !seen[audio.Track] {
				d.Export.ExcludedImportedAudio = append(d.Export.ExcludedImportedAudio, audio.Track)
				seen[audio.Track] = true
			}
		}
	}
	if err := d.validate(); err != nil {
		return Document{}, err
	}
	if !filepath.IsAbs(d.Source) {
		d.Source = filepath.Join(filepath.Dir(path), d.Source)
	}
	for i, audio := range d.ImportedAudio {
		if !filepath.IsAbs(audio.Path) {
			d.ImportedAudio[i].Path = filepath.Join(filepath.Dir(path), audio.Path)
		}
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
	d.ImportedAudio = slices.Clone(d.ImportedAudio)
	for i := range d.ImportedAudio {
		d.ImportedAudio[i].Path, err = filepath.Abs(d.ImportedAudio[i].Path)
		if err != nil {
			return err
		}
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
		for _, audio := range d.ImportedAudio {
			if info, err := os.Stat(audio.Path); err == nil && os.SameFile(info, existing) {
				return errors.New("choose a project file separate from the imported audio")
			}
		}
		if _, err := Read(path); err != nil {
			return fmt.Errorf("refusing to replace an unreadable project: %w", err)
		}
	}
	d.Source = relativeMediaReference(path, d.Source)
	for i, audio := range d.ImportedAudio {
		d.ImportedAudio[i].Path = relativeMediaReference(path, audio.Path)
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
