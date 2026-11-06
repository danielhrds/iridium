package preferences

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"video-editor/internal/exportfile"
)

const maxBytes = 64 << 10

type store struct {
	path     string
	lock     *os.File
	identity os.FileInfo
	blocked  error
	newer    bool
}

func DefaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "GoVideoEditor", "settings.json"), nil
}

func openStore(path string) (*store, Config, string, bool) {
	s := &store{}
	defaults := Defaults()
	absolute, err := filepath.Abs(path)
	if err != nil || path == "" {
		s.blocked = errors.New("preferences path is unavailable")
		return s, defaults, "", false
	}
	s.path = absolute
	if err = os.MkdirAll(filepath.Dir(absolute), 0700); err != nil {
		s.blocked = err
		return s, defaults, "", false
	}
	s.lock, err = lockStore(absolute + ".lock")
	if err != nil {
		s.blocked = fmt.Errorf("preferences are in use or unavailable: %w", err)
	}
	info, err := os.Lstat(absolute)
	if errors.Is(err, os.ErrNotExist) {
		return s, defaults, "", false
	}
	if err != nil {
		s.blocked = err
		return s, defaults, "", false
	}
	if !info.Mode().IsRegular() {
		s.blocked = errors.New("preferences must be a regular file")
		return s, defaults, "", false
	}
	file, err := openSettings(absolute)
	if err != nil {
		s.blocked = err
		return s, defaults, "", false
	}
	s.identity, err = file.Stat()
	var data []byte
	if err == nil {
		data, err = io.ReadAll(io.LimitReader(file, maxBytes+1))
	}
	err = errors.Join(err, file.Close())
	if err != nil {
		s.blocked = err
		return s, defaults, "", false
	}
	var config Config
	var migrated bool
	if len(data) > maxBytes {
		err = errors.New("preferences exceed 64 KiB")
	} else {
		config, migrated, err = decode(data)
	}
	if errors.Is(err, ErrNewerVersion) {
		s.newer = true
		return s, defaults, ErrNewerVersion.Error(), false
	}
	if err != nil {
		if s.lock == nil {
			return s, defaults, err.Error(), false
		}
		backup, backupErr := s.backup()
		if backupErr != nil {
			s.blocked = errors.Join(err, backupErr)
			return s, defaults, "", false
		}
		return s, defaults, "Invalid preferences were preserved at " + backup + ". Defaults restored.", true
	}
	return s, config, "", migrated && s.lock != nil
}

func (s *store) unchanged() error {
	info, err := os.Lstat(s.path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if s.identity == nil && info != nil || s.identity != nil && (info == nil || !info.Mode().IsRegular() || !os.SameFile(info, s.identity) || info.Size() != s.identity.Size() || !info.ModTime().Equal(s.identity.ModTime())) {
		return errors.New("preferences changed outside this editor; the file was preserved")
	}
	return nil
}

func (s *store) backup() (string, error) {
	if err := s.unchanged(); err != nil {
		return "", err
	}
	path := fmt.Sprintf("%s.backup-%d", s.path, time.Now().UnixNano())
	if err := exportfile.Publish(s.path, path); err != nil {
		return "", err
	}
	// Windows publication moves the source. On Unix, the backup is a hard link and the
	// original remains in place until write atomically replaces it.
	if runtime.GOOS == "windows" {
		s.identity = nil
	}
	s.newer = false
	return path, nil
}

func (s *store) write(config Config, reset bool) error {
	if s.blocked != nil {
		return s.blocked
	}
	if err := config.Validate(); err != nil {
		return err
	}
	if s.newer {
		if !reset {
			return ErrNewerVersion
		}
		if _, err := s.backup(); err != nil {
			return err
		}
	}
	if err := s.unchanged(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return err
	}
	if len(data) > maxBytes {
		return errors.New("preferences exceed 64 KiB")
	}
	file, err := os.CreateTemp(filepath.Dir(s.path), ".settings-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(data)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	if err := s.unchanged(); err != nil {
		return err
	}
	if s.identity == nil {
		err = exportfile.Publish(file.Name(), s.path)
	} else {
		err = os.Rename(file.Name(), s.path)
	}
	if err != nil {
		return err
	}
	committed, err := os.Open(s.path)
	if err != nil {
		return err
	}
	s.identity, err = committed.Stat()
	return errors.Join(err, committed.Close())
}
