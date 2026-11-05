package exportqueue

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const storeVersion = 2
const maxStoreBytes = 8 << 20

type record struct {
	Input  Input
	Status Status
}
type document struct {
	Version int
	NextID  uint64
	Jobs    []record
}
type store struct {
	path     string
	identity os.FileInfo
	lock     *os.File
}

func DefaultStorePath() (string, error) {
	directory, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(directory, "GoVideoEditor", "export-queue.json"), nil
}

func openStore(path string) (*store, document, error) {
	s := &store{path: path}
	if path == "" {
		return s, document{Version: storeVersion, NextID: 1}, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, document{}, err
	}
	lock, err := lockStore(path + ".lock")
	if err != nil {
		return nil, document{}, fmt.Errorf("saved queue is in use or unavailable: %w", err)
	}
	s.lock = lock
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, document{Version: storeVersion, NextID: 1}, nil
	}
	if err != nil {
		lock.Close()
		return nil, document{}, err
	}
	defer file.Close()
	s.identity, err = file.Stat()
	if err != nil || !s.identity.Mode().IsRegular() {
		lock.Close()
		return nil, document{}, errors.New("saved queue must be a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxStoreBytes+1))
	if err != nil || len(data) > maxStoreBytes {
		lock.Close()
		return nil, document{}, errors.New("cannot read saved queue within the 8 MiB limit")
	}
	var saved document
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(&saved); err == nil {
		if _, end := decoder.Token(); end != io.EOF {
			err = errors.New("unexpected trailing queue data")
		}
	}
	if err != nil || saved.Version < 1 || saved.Version > storeVersion || len(saved.Jobs) > MaxJobs || saved.NextID == 0 {
		lock.Close()
		return nil, document{}, errors.New("saved queue is invalid or from an unsupported version")
	}
	return s, saved, nil
}

func (s *store) write(saved document) error {
	if s.path == "" {
		return nil
	}
	data, err := json.Marshal(saved)
	if err != nil {
		return err
	}
	if len(data) > maxStoreBytes {
		return errors.New("saved queue exceeds 8 MiB; remove finished jobs")
	}
	current, err := os.Lstat(s.path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if s.identity == nil && current != nil || s.identity != nil && (current == nil || !os.SameFile(s.identity, current) || s.identity.Size() != current.Size() || s.identity.ModTime() != current.ModTime()) {
		return errors.New("saved queue changed outside this editor; file preserved")
	}
	file, err := os.CreateTemp(filepath.Dir(s.path), ".queue-*")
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
	if err := os.Rename(file.Name(), s.path); err != nil {
		return err
	}
	s.identity, err = os.Stat(s.path)
	return err
}
