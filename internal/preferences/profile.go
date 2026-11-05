package preferences

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"video-editor/internal/domain"
	"video-editor/internal/exportfile"
)

const maxProfiles = 32

var ErrProfileNameInUse = errors.New("a profile with this name already exists")

type ExportProfile struct {
	Name      string                     `json:"name"`
	Export    Export                     `json:"export"`
	Collision exportfile.CollisionPolicy `json:"collision"`
}

func (p ExportProfile) validate() error {
	if p.Name == "" || p.Name != strings.TrimSpace(p.Name) || !utf8.ValidString(p.Name) ||
		utf8.RuneCountInString(p.Name) > 64 || strings.ContainsFunc(p.Name, invalidNameRune) {
		return errors.New("enter a single-line profile name of 1 to 64 characters")
	}
	if !p.Collision.Valid() {
		return errors.New("unknown export collision policy")
	}
	e := p.Export
	if len(e.CustomMaxMB) > 32 {
		return errors.New("maximum MB must be at most 32 characters")
	}
	if err := e.validate(); err != nil {
		return err
	}
	settings := domain.ExportSettings{Mode: e.Mode, Container: e.Container, Audio: e.AudioOutput}
	if e.FPS != 0 {
		settings.FrameRate = &domain.Rational{Numerator: e.FPS, Denominator: 1}
	}
	if e.LimitSize {
		megabytes := strconv.Itoa(e.SizePresetMB)
		if e.CustomSizeLimit {
			megabytes = e.CustomMaxMB
		}
		maxBytes, err := domain.ParseMegabytes(megabytes)
		if err != nil {
			return err
		}
		settings.MaxBytes = &maxBytes
	}
	if settings.Mode == domain.StreamCopy {
		if !e.Profile.Resolution.Source() {
			return errors.New("stream-copy profiles require Source resolution")
		}
		return settings.Validate()
	}
	return e.Profile.ValidateExport(settings, true)
}

func invalidNameRune(r rune) bool {
	return unicode.IsControl(r) || r == '\u2028' || r == '\u2029'
}

func validateProfiles(profiles []ExportProfile) error {
	if len(profiles) > maxProfiles {
		return fmt.Errorf("save up to %d export profiles", maxProfiles)
	}
	for i, profile := range profiles {
		if err := profile.validate(); err != nil {
			return err
		}
		for _, previous := range profiles[:i] {
			if strings.EqualFold(previous.Name, profile.Name) {
				return ErrProfileNameInUse
			}
		}
	}
	return nil
}
