package preferences

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"video-editor/internal/domain"
	"video-editor/internal/exportfile"
	"video-editor/internal/reencode"
	"video-editor/internal/shortcuts"
)

const Version = 9

var ErrNewerVersion = errors.New("preferences use a newer version; the file was preserved; restore defaults to replace it with a backup")

type Config struct {
	Version     int                `json:"version"`
	Export      Export             `json:"export"`
	Shortcuts   shortcuts.Bindings `json:"shortcuts"`
	Appearance  Appearance         `json:"appearance"`
	Playback    Playback           `json:"playback"`
	Proxy       Proxy              `json:"proxy"`
	Destination Destination        `json:"destination"`
	Profiles    []ExportProfile    `json:"profiles,omitempty"`
}

func (c Config) Equal(other Config) bool {
	return c.Version == other.Version && c.Export == other.Export && c.Shortcuts == other.Shortcuts &&
		c.Appearance == other.Appearance && c.Playback == other.Playback && c.Proxy == other.Proxy &&
		c.Destination == other.Destination && slices.Equal(c.Profiles, other.Profiles)
}

// Playback holds transport behavior shared by the editor and the viewer.
type Playback struct {
	// StopReturnsToStart makes Play/stop return to where playback started; Pause here keeps the position.
	StopReturnsToStart bool `json:"stop_returns_to_start"`
	// Volume is the listening volume in percent (0–100); it does not change exports.
	Volume int `json:"volume"`
}

func DefaultPlayback() Playback { return Playback{StopReturnsToStart: true, Volume: 100} }

type Destination struct {
	Directory string                     `json:"directory"`
	Collision exportfile.CollisionPolicy `json:"collision"`
}

func DefaultDestination() Destination { return Destination{Collision: exportfile.Rename} }

func (d Destination) Validate() error {
	if !d.Collision.Valid() {
		return errors.New("unknown export collision policy")
	}
	if d.Directory != "" && (!filepath.IsAbs(d.Directory) || strings.ContainsRune(d.Directory, 0)) {
		return errors.New("default export folder must be an absolute path")
	}
	return nil
}

type PropertiesVisibility string

const (
	PropertiesAuto   PropertiesVisibility = "auto"
	PropertiesShown  PropertiesVisibility = "shown"
	PropertiesHidden PropertiesVisibility = "hidden"
)

type Appearance struct {
	TextSize     int                  `json:"text_size"`
	ShowPreview  bool                 `json:"show_preview"`
	ShowTimeline bool                 `json:"show_timeline"`
	ShowQueue    bool                 `json:"show_queue"`
	Properties   PropertiesVisibility `json:"properties"`
}

func TextSizes() [3]int { return [3]int{100, 125, 150} }

func DefaultAppearance() Appearance {
	return Appearance{TextSize: 100, ShowPreview: true, ShowTimeline: true, Properties: PropertiesAuto}
}

func (a Appearance) validate() error {
	sizes := TextSizes()
	if !slices.Contains(sizes[:], a.TextSize) {
		return errors.New("unsupported text size")
	}
	switch a.Properties {
	case PropertiesAuto, PropertiesShown, PropertiesHidden:
		return nil
	default:
		return errors.New("unsupported Properties visibility")
	}
}

type Export struct {
	Mode             domain.ExportMode  `json:"mode"`
	Container        domain.Container   `json:"container"`
	Profile          reencode.Profile   `json:"profile"`
	FPS              int64              `json:"fps"`
	LimitSize        bool               `json:"limit_size"`
	SizePresetMB     int                `json:"size_preset_mb"`
	CustomSizeLimit  bool               `json:"custom_size_limit"`
	CustomMaxMB      string             `json:"custom_max_mb"`
	CustomResolution bool               `json:"custom_resolution"`
	CustomSize       [2]int32           `json:"custom_size"`
	AudioOutput      domain.AudioOutput `json:"audio_output,omitzero"`
}

func Defaults() Config {
	return Config{Version: Version, Shortcuts: shortcuts.Defaults(), Appearance: DefaultAppearance(), Playback: DefaultPlayback(), Destination: DefaultDestination(), Proxy: DefaultProxy(), Export: Export{
		Mode: domain.StreamCopy, Container: domain.MP4, Profile: reencode.BuiltinProfiles()[1],
		SizePresetMB: 50, CustomMaxMB: "50", CustomSize: [2]int32{1920, 1080},
	}}
}

func (c Config) Validate() error {
	if c.Version != Version {
		return errors.New("unsupported preferences version")
	}
	if err := c.Export.validate(); err != nil {
		return err
	}
	if err := c.Shortcuts.Validate(); err != nil {
		return err
	}
	if err := c.Appearance.validate(); err != nil {
		return err
	}
	if err := c.Destination.Validate(); err != nil {
		return err
	}
	if err := c.Proxy.Validate(); err != nil {
		return err
	}
	if c.Playback.Volume < 0 || c.Playback.Volume > 100 {
		return errors.New("listening volume must be between 0 and 100")
	}
	return validateProfiles(c.Profiles)
}

func (e Export) validate() error {
	if err := (domain.ExportSettings{Mode: e.Mode, Container: e.Container}).Validate(); err != nil {
		return err
	}
	if len(e.Profile.Name) > 128 {
		return errors.New("export profile name is too long")
	}
	if err := e.Profile.Validate(); err != nil {
		return err
	}
	if e.FPS != 0 && !slices.Contains(reencode.FrameRates(), domain.Rational{Numerator: e.FPS, Denominator: 1}) {
		return errors.New("unsupported preferred frame rate")
	}
	if !slices.Contains([]int{20, 50, 200, 500}, e.SizePresetMB) {
		return errors.New("unsupported size preset")
	}
	if _, err := domain.ParseMegabytes(e.CustomMaxMB); err != nil {
		return err
	}
	custom := reencode.Resolution{Width: int(e.CustomSize[0]), Height: int(e.CustomSize[1])}
	if custom.Source() {
		return errors.New("custom output dimensions are missing")
	}
	if err := custom.Validate(); err != nil {
		return err
	}
	if e.CustomResolution && e.Profile.Resolution != custom {
		return errors.New("custom output dimensions do not match the profile")
	}
	return e.AudioOutput.Validate()
}

func decode(data []byte) (Config, bool, error) {
	var header struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(data, &header); err != nil {
		return Config{}, false, err
	}
	if header.Version > Version {
		return Config{}, false, ErrNewerVersion
	}
	initial := Defaults()
	initial.Version = 0
	value := &initial
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return Config{}, false, err
	}
	if value == nil {
		return Config{}, false, errors.New("preferences must be a JSON object")
	}
	if _, err := decoder.Token(); err != io.EOF {
		return Config{}, false, errors.New("unexpected trailing preferences data")
	}
	if value.Version < 0 {
		return Config{}, false, errors.New("invalid preferences version")
	}
	migrated := value.Version < Version
	if value.Version < 7 {
		legacyPrev := shortcuts.Binding{Primary: shortcuts.Chord{Key: ","}}
		legacyNext := shortcuts.Binding{Primary: shortcuts.Chord{Key: "."}}
		if value.Shortcuts.PreviousFrame == legacyPrev && value.Shortcuts.NextFrame == legacyNext {
			candidate := value.Shortcuts
			candidate.PreviousFrame = shortcuts.Defaults().PreviousFrame
			candidate.NextFrame = shortcuts.Defaults().NextFrame
			if candidate.Validate() == nil {
				value.Shortcuts = candidate
			}
		}
	}
	if value.Version < 8 {
		// Version 8 added these actions with default keys; a key the user already gave to another
		// action keeps its action, and the new one starts unassigned.
		added := [...]shortcuts.Action{shortcuts.PauseHere, shortcuts.PreviousVideo, shortcuts.NextVideo}
		merged := value.Shortcuts
		for _, action := range added {
			*merged.For(action) = shortcuts.Binding{}
		}
		for _, action := range added {
			candidate := merged
			*candidate.For(action) = *value.Shortcuts.For(action)
			if candidate.Validate() == nil {
				merged = candidate
			}
		}
		value.Shortcuts = merged
	}
	value.Version = Version
	if err := value.Validate(); err != nil {
		return Config{}, false, fmt.Errorf("invalid preferences: %w", err)
	}
	return *value, migrated, nil
}
