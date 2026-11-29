package proxy

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const expiry = 14 * 24 * time.Hour

type Lease struct {
	file    *os.File
	Path    string
	Encoder string
}

func (l *Lease) Close() {
	if l == nil || l.file == nil {
		return
	}
	now := syscall.NsecToFiletime(time.Now().UnixNano())
	_ = syscall.SetFileTime(syscall.Handle(l.file.Fd()), nil, nil, &now)
	_ = l.file.Close()
	l.file = nil
}

func DefaultDirectory() (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "GoVideoEditor", "ProxyCache"), nil
}

func openHandle(path string, access, share, mode uint32) (*os.File, error) {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	handle, err := syscall.CreateFile(name, access, share, nil, mode, syscall.FILE_FLAG_OPEN_REPARSE_POINT|syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(handle), path), nil
}

func takeLease(path, encoder string) (*Lease, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return nil, errors.New("invalid proxy cache entry")
	}
	const writeAttributes = 0x100
	file, err := openHandle(path, syscall.GENERIC_READ|writeAttributes, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, syscall.OPEN_EXISTING)
	if err != nil {
		return nil, err
	}
	held, err := file.Stat()
	if err != nil || !os.SameFile(info, held) {
		file.Close()
		return nil, errors.New("proxy changed while opening it")
	}
	now := syscall.NsecToFiletime(time.Now().UnixNano())
	if err := syscall.SetFileTime(syscall.Handle(file.Fd()), nil, nil, &now); err != nil {
		file.Close()
		return nil, err
	}
	return &Lease{file: file, Path: path, Encoder: encoder}, nil
}

func lockCache(root string) (*os.File, error) {
	if !filepath.IsAbs(root) {
		return nil, errors.New("proxy cache path must be absolute")
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(root)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("proxy cache must be a directory")
	}
	lock, err := openHandle(filepath.Join(root, "cache.lock"), syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, syscall.OPEN_ALWAYS)
	if err != nil {
		return nil, fmt.Errorf("proxy cache is busy or unavailable: %w", err)
	}
	return lock, nil
}

var getDiskFreeSpaceEx = syscall.NewLazyDLL("kernel32.dll").NewProc("GetDiskFreeSpaceExW")

func freeBytes(root string) (int64, error) {
	name, err := syscall.UTF16PtrFromString(root)
	if err != nil {
		return 0, err
	}
	var free uint64
	ok, _, callErr := getDiskFreeSpaceEx.Call(uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&free)), 0, 0)
	if ok == 0 {
		return 0, callErr
	}
	return int64(min(free, uint64(1<<63-1))), nil
}

type CacheStats struct{ Used, Removed, InUse int64 }

type cacheEntry struct {
	name string
	size int64
	used time.Time
}

func sweep(ctx context.Context, root string, target int64, clear bool) (CacheStats, error) {
	var result CacheStats
	items, err := os.ReadDir(root)
	if err != nil {
		return result, err
	}
	var entries []cacheEntry
	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if item.IsDir() && strings.HasPrefix(item.Name(), "video-editor-") {
			// All proxy working directories are created under this exclusive cache lock.
			if err := clearInterruptedWorkspace(root, item); err != nil {
				return result, err
			}
			continue
		}
		key, ok := strings.CutSuffix(item.Name(), ".mp4")
		if !ok || len(key) != 64 || strings.Trim(key, "0123456789abcdef") != "" {
			continue
		}
		info, err := item.Info()
		if err != nil {
			return result, err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		entries = append(entries, cacheEntry{item.Name(), info.Size(), info.ModTime()})
		result.Used += info.Size()
	}
	slices.SortFunc(entries, func(a, b cacheEntry) int { return a.used.Compare(b.used) })
	cutoff := time.Now().Add(-expiry)
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if !clear && !entry.used.Before(cutoff) && result.Used <= target {
			break
		}
		err := os.Remove(filepath.Join(root, entry.name))
		if errors.Is(err, syscall.Errno(32)) {
			result.InUse += entry.size
			continue
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return result, err
		}
		result.Removed += entry.size
		result.Used -= entry.size
	}
	return result, nil
}

func clearInterruptedWorkspace(root string, item os.DirEntry) error {
	suffix := strings.TrimPrefix(item.Name(), "video-editor-")
	if suffix == "" || strings.Trim(suffix, "0123456789") != "" {
		return nil
	}
	path := filepath.Join(root, item.Name())
	entries, err := os.ReadDir(path)
	if err != nil {
		return err
	}
	for _, file := range entries {
		if file.Name() != "proxy.mp4" || !file.Type().IsRegular() {
			return nil
		}
	}
	if len(entries) == 1 {
		if err := os.Remove(filepath.Join(path, "proxy.mp4")); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return os.Remove(path)
}

func Trim(ctx context.Context, root string, limit int64) (CacheStats, error) {
	lock, err := lockCache(root)
	if err != nil {
		return CacheStats{}, err
	}
	defer lock.Close()
	return sweep(ctx, root, limit, false)
}

func Clear(ctx context.Context, root string) (CacheStats, error) {
	lock, err := lockCache(root)
	if err != nil {
		return CacheStats{}, err
	}
	defer lock.Close()
	return sweep(ctx, root, 0, true)
}
