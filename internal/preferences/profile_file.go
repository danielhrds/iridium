package preferences

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"video-editor/internal/exportfile"
)

const (
	ProfileExtension = ".veprofile"
	profileVersion   = 1
	maxProfileBytes  = 16 << 10
)

type profileFile struct {
	Version int           `json:"version"`
	Profile ExportProfile `json:"profile"`
}

func ReadProfile(ctx context.Context, path string) (ExportProfile, error) {
	if err := ctx.Err(); err != nil {
		return ExportProfile{}, err
	}
	if !strings.EqualFold(filepath.Ext(path), ProfileExtension) {
		return ExportProfile{}, fmt.Errorf("profile extension must be %s", ProfileExtension)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return ExportProfile{}, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxProfileBytes {
		return ExportProfile{}, errors.New("profile must be a regular file of at most 16 KiB")
	}
	file, err := os.Open(path)
	if err != nil {
		return ExportProfile{}, err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil {
		return ExportProfile{}, err
	}
	if !os.SameFile(info, opened) {
		return ExportProfile{}, errors.New("profile changed while opening")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxProfileBytes+1))
	if err != nil {
		return ExportProfile{}, err
	}
	if err := ctx.Err(); err != nil {
		return ExportProfile{}, err
	}
	if len(data) > maxProfileBytes || !utf8.Valid(data) {
		return ExportProfile{}, errors.New("profile must be UTF-8 and at most 16 KiB")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var document profileFile
	if err := decoder.Decode(&document); err != nil {
		return ExportProfile{}, err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return ExportProfile{}, errors.New("unexpected trailing profile data")
	}
	if document.Version != profileVersion {
		return ExportProfile{}, fmt.Errorf("unsupported profile version %d", document.Version)
	}
	if err := document.Profile.validate(); err != nil {
		return ExportProfile{}, err
	}
	return document.Profile, nil
}

func WriteProfile(ctx context.Context, path string, profile ExportProfile) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := profile.validate(); err != nil {
		return err
	}
	path, err := exportfile.ResolveDestination(path, ProfileExtension)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(profileFile{Version: profileVersion, Profile: profile}, "", "  ")
	if err != nil {
		return err
	}
	if len(data)+1 > maxProfileBytes {
		return errors.New("profile exceeds 16 KiB")
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".veprofile-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(append(data, '\n'))
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if err := errors.Join(writeErr, file.Close(), ctx.Err()); err != nil {
		return err
	}
	return exportfile.Publish(file.Name(), path)
}
