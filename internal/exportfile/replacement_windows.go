package exportfile

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

const (
	fileReadAttributes  = 0x0080
	deleteAccess        = 0x00010000
	fileBasicInfo       = 0
	fileRenameInfo      = 3
	fileDispositionInfo = 4
)

var (
	getFileInfo = syscall.NewLazyDLL("kernel32.dll").NewProc("GetFileInformationByHandleEx")
	setFileInfo = syscall.NewLazyDLL("kernel32.dll").NewProc("SetFileInformationByHandle")
)

type fileVersion struct {
	volume, indexHigh, indexLow uint32
	size                        uint64
	created, written, changed   int64
}

// Replacement is a session-local approval tied to one observed file at one path.
type Replacement struct {
	path    string
	version fileVersion
	digest  [sha256.Size]byte
}

func CaptureReplacement(ctx context.Context, path string, sources ...string) (*Replacement, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	file, version, err := openReplacement(path, syscall.GENERIC_READ, syscall.FILE_SHARE_READ)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if err := protectSources(file, path, sources); err != nil {
		return nil, err
	}
	digest, err := replacementDigest(ctx, file, version.size)
	if err != nil {
		return nil, fmt.Errorf("read the destination for overwrite approval: %w", err)
	}
	if err := confirmReplacementVersion(file, path, version); err != nil {
		return nil, err
	}
	return &Replacement{path: path, version: version, digest: digest}, nil
}

func replacementDigest(ctx context.Context, reader io.Reader, remaining uint64) ([sha256.Size]byte, error) {
	const blockSize = 256 << 10
	var digest [sha256.Size]byte
	hash := sha256.New()
	buffer := make([]byte, min(remaining, blockSize))
	for remaining > 0 {
		if err := ctx.Err(); err != nil {
			return digest, err
		}
		block := buffer[:min(remaining, uint64(len(buffer)))]
		if _, err := io.ReadFull(reader, block); err != nil {
			return digest, err
		}
		hash.Write(block)
		remaining -= uint64(len(block))
	}
	if err := ctx.Err(); err != nil {
		return digest, err
	}
	hash.Sum(digest[:0])
	return digest, nil
}

func openReplacement(path string, access, share uint32) (*os.File, fileVersion, error) {
	name, err := extendedPath(path)
	if err != nil {
		return nil, fileVersion{}, err
	}
	handle, err := syscall.CreateFile(name, access, share, nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, fileVersion{}, fmt.Errorf("open existing destination %q: %w", path, err)
	}
	file := os.NewFile(uintptr(handle), path)
	version, err := replacementVersion(handle)
	if err != nil {
		file.Close()
		return nil, fileVersion{}, fmt.Errorf("inspect existing destination %q: %w", path, err)
	}
	return file, version, nil
}

func replacementVersion(handle syscall.Handle) (fileVersion, error) {
	var info syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(handle, &info); err != nil {
		return fileVersion{}, err
	}
	const unsupported = syscall.FILE_ATTRIBUTE_DIRECTORY | syscall.FILE_ATTRIBUTE_REPARSE_POINT | syscall.FILE_ATTRIBUTE_READONLY
	if info.FileAttributes&unsupported != 0 || info.NumberOfLinks != 1 {
		return fileVersion{}, errors.New("overwrite requires a writable regular file with a single link")
	}
	var basic struct {
		Created, Accessed, Written, Changed int64
		Attributes                          uint32
	}
	if ok, _, err := getFileInfo.Call(uintptr(handle), fileBasicInfo, uintptr(unsafe.Pointer(&basic)), unsafe.Sizeof(basic)); ok == 0 {
		return fileVersion{}, err
	}
	return fileVersion{
		volume: info.VolumeSerialNumber, indexHigh: info.FileIndexHigh, indexLow: info.FileIndexLow,
		size:    uint64(info.FileSizeHigh)<<32 | uint64(info.FileSizeLow),
		created: basic.Created, written: basic.Written, changed: basic.Changed,
	}, nil
}

func protectSources(destination *os.File, path string, sources []string) error {
	target, err := destination.Stat()
	if err != nil {
		return err
	}
	if !target.Mode().IsRegular() {
		return errors.New("overwrite requires a regular file")
	}
	for _, source := range sources {
		if source == "" {
			continue
		}
		if absolute, err := filepath.Abs(source); err == nil && strings.EqualFold(absolute, path) {
			return fmt.Errorf("cannot overwrite a source file: %q", source)
		}
		info, err := os.Stat(source)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("verify source protection for %q: %w", source, err)
		}
		if os.SameFile(target, info) {
			return fmt.Errorf("destination refers to a source file: %q", source)
		}
	}
	return nil
}

func changedDestination(path string) error {
	return fmt.Errorf("destination %q changed after selection; choose the export destination again", path)
}

func confirmReplacementVersion(file *os.File, path string, expected fileVersion) error {
	current, err := replacementVersion(syscall.Handle(file.Fd()))
	if err != nil {
		return fmt.Errorf("cannot verify the approved destination: %w", err)
	}
	if current != expected {
		return changedDestination(path)
	}
	return nil
}

func (r *Replacement) open(path string, access, share uint32, sources []string) (*os.File, error) {
	if path != r.path {
		return nil, errors.New("overwrite approval belongs to a different destination")
	}
	file, current, err := openReplacement(path, access, share)
	if err != nil {
		return nil, fmt.Errorf("cannot verify the approved destination: %w", err)
	}
	if current != r.version {
		file.Close()
		return nil, changedDestination(path)
	}
	if err := protectSources(file, path, sources); err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

func (r *Replacement) check(path string, sources []string) error {
	file, err := r.open(path, fileReadAttributes, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE, sources)
	if err != nil {
		return err
	}
	return file.Close()
}

func (r *Replacement) publish(ctx context.Context, candidate, path string, sources []string) (published string, err error) {
	original, err := r.open(path, syscall.GENERIC_READ|deleteAccess, syscall.FILE_SHARE_READ, sources)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, original.Close()) }()
	digest, err := replacementDigest(ctx, original, r.version.size)
	if err != nil {
		return "", fmt.Errorf("verify the approved destination contents: %w", err)
	}
	if digest != r.digest {
		return "", changedDestination(path)
	}
	if err := confirmReplacementVersion(original, path, r.version); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	handle := original.Fd()
	backup := filepath.Join(filepath.Dir(path), ".video-editor-recovery-"+rand.Text()+filepath.Ext(path))
	// Move only the approved handle. Neither publication nor rollback may replace a path claimed by another process.
	if err := renameHandle(handle, backup); err != nil {
		return "", fmt.Errorf("cannot move the approved destination aside: %w", err)
	}
	if err := Publish(candidate, path); err != nil {
		if restoreErr := renameHandle(handle, path); restoreErr != nil {
			return "", &RecoveryError{Path: backup, Err: errors.Join(err, restoreErr)}
		}
		return "", err
	}
	remove := byte(1)
	if ok, _, err := setFileInfo.Call(handle, fileDispositionInfo, uintptr(unsafe.Pointer(&remove)), unsafe.Sizeof(remove)); ok == 0 {
		return path, fmt.Errorf("output saved, but the previous file remains at %q: %w", backup, err)
	}
	return path, nil
}

func renameHandle(handle uintptr, path string) error {
	name, err := extendedName(path)
	if err != nil {
		return err
	}
	wide, err := syscall.UTF16FromString(name)
	if err != nil {
		return err
	}
	type renameInfo struct {
		ReplaceIfExists uint32
		RootDirectory   syscall.Handle
		FileNameLength  uint32
		FileName        [1]uint16
	}
	offset := int(unsafe.Offsetof(renameInfo{}.FileName))
	buffer := make([]byte, max(int(unsafe.Sizeof(renameInfo{})), offset+2*len(wide)))
	info := (*renameInfo)(unsafe.Pointer(&buffer[0]))
	info.FileNameLength = uint32(2 * (len(wide) - 1))
	copy(unsafe.Slice((*uint16)(unsafe.Pointer(&buffer[offset])), len(wide)), wide)
	if ok, _, err := setFileInfo.Call(handle, fileRenameInfo, uintptr(unsafe.Pointer(info)), uintptr(len(buffer))); ok == 0 {
		return err
	}
	return nil
}
