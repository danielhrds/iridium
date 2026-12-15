// Package mediafiles finds the video files the viewer can step through.
package mediafiles

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// VideoExtensions lists the file types the editor opens as video, lower case with the dot.
var VideoExtensions = []string{".mp4", ".mkv", ".mov", ".m4v", ".webm", ".avi", ".wmv", ".flv", ".ts", ".mts", ".m2ts", ".3gp"}

// IsVideo reports whether path has a video extension.
func IsVideo(path string) bool {
	return slices.Contains(VideoExtensions, strings.ToLower(filepath.Ext(path)))
}

// Siblings returns the video files in path's folder ordered by modification time, oldest first,
// with ties broken by name, and the index of path in that list (-1 when it is not there).
func Siblings(path string) ([]string, int, error) {
	dir := filepath.Dir(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, -1, err
	}
	type file struct {
		path     string
		modified time.Time
	}
	files := make([]file, 0, len(entries))
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !IsVideo(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		files = append(files, file{filepath.Join(dir, entry.Name()), info.ModTime()})
	}
	slices.SortFunc(files, func(a, b file) int {
		if c := a.modified.Compare(b.modified); c != 0 {
			return c
		}
		return strings.Compare(strings.ToLower(a.path), strings.ToLower(b.path))
	})
	paths := make([]string, len(files))
	index := -1
	for i, f := range files {
		paths[i] = f.path
		if index < 0 && samePath(f.path, path) {
			index = i
		}
	}
	return paths, index, nil
}

func samePath(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}
