package ffmpeg

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

const (
	recoveryPrefix  = ".video-editor-work-"
	deleteAccess    = 0x00010000
	dispositionInfo = 4
	fileIDInfo      = 18
)

var (
	setWorkspaceFileInfo = jobKernel.NewProc("SetFileInformationByHandle")
	getWorkspaceFileInfo = jobKernel.NewProc("GetFileInformationByHandleEx")
	errForeignWorkspace  = errors.New("not a regular workspace directory")
)

type workspaceIdentity struct {
	Volume  uint64
	ID      [16]byte
	Created syscall.Filetime
}

type recoveryRecord struct {
	Directory string
	Identity  workspaceIdentity
}

type workspaceScopeKey struct{}

type workspaceScope struct {
	journal, parent string
	once            sync.Once
	err             error
	lease           *os.File
	registry        *os.Root
	entry           string
	record          recoveryRecord
}

// RunWithWorkspaceRecovery records one private workspace on the destination volume.
// The queue holds its store lock until the export and workspace cleanup finish.
func RunWithWorkspaceRecovery(ctx context.Context, journal, parent string, run func(context.Context) (string, error)) (path string, err error) {
	if journal == "" {
		return run(ctx)
	}
	scope := &workspaceScope{journal: journal, parent: parent}
	defer func() { err = errors.Join(err, scope.close()) }()
	return run(context.WithValue(ctx, workspaceScopeKey{}, scope))
}

func workspaceScopeFromContext(ctx context.Context) *workspaceScope {
	scope, _ := ctx.Value(workspaceScopeKey{}).(*workspaceScope)
	return scope
}

func workspaceParent(ctx context.Context, parent string) (string, error) {
	scope := workspaceScopeFromContext(ctx)
	if scope == nil {
		return parent, nil
	}
	scope.once.Do(func() { scope.err = scope.create() })
	return scope.record.Directory, scope.err
}

func (s *workspaceScope) create() error {
	if err := os.Mkdir(s.journal, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return fmt.Errorf("create export workspace journal: %w", err)
	}
	var err error
	s.registry, err = openWorkspaceRoot(s.journal)
	if err != nil {
		return fmt.Errorf("open export workspace journal: %w", err)
	}
	token := rand.Text()
	directory := filepath.Join(s.parent, recoveryPrefix+token)
	if err := os.Mkdir(directory, 0700); err != nil {
		return fmt.Errorf("create queued export workspace: %w", err)
	}
	lease, identity, err := openWorkspaceDirectory(directory, syscall.GENERIC_READ)
	if err != nil {
		return fmt.Errorf("open queued export workspace: %w", err)
	}
	if entries, err := lease.ReadDir(1); len(entries) != 0 || !errors.Is(err, io.EOF) {
		lease.Close()
		return fmt.Errorf("verify new queued export workspace is empty: %w", errors.Join(errForeignWorkspace, err))
	}
	s.lease = lease
	s.record = recoveryRecord{Directory: directory, Identity: identity}
	if err := syscall.SetHandleInformation(syscall.Handle(lease.Fd()), syscall.HANDLE_FLAG_INHERIT, syscall.HANDLE_FLAG_INHERIT); err != nil {
		return fmt.Errorf("protect queued export workspace: %w", err)
	}
	temporary := token + ".tmp"
	file, err := s.registry.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("record queued export workspace: %w", err)
	}
	defer s.registry.Remove(temporary)
	if err := errors.Join(json.NewEncoder(file).Encode(s.record), file.Sync(), file.Close()); err != nil {
		return fmt.Errorf("save queued export workspace: %w", err)
	}
	entry := token + ".json"
	if err := s.registry.Rename(temporary, entry); err != nil {
		return fmt.Errorf("publish queued export workspace record: %w", err)
	}
	s.entry = entry
	return nil
}

func (s *workspaceScope) inherit(command *exec.Cmd) error {
	if s.lease == nil {
		return errors.New("queued FFmpeg workspace was not registered")
	}
	// An inherited directory handle denies deletion until the writer exits,
	// including while Windows is stopping the job after an editor crash.
	command.SysProcAttr.AdditionalInheritedHandles = append(command.SysProcAttr.AdditionalInheritedHandles, syscall.Handle(s.lease.Fd()))
	return nil
}

func (s *workspaceScope) close() error {
	if s.registry != nil {
		defer s.registry.Close()
	}
	if s.lease == nil {
		return nil
	}
	if err := s.lease.Close(); err != nil {
		return fmt.Errorf("%w: close queued export workspace: %w", ErrCleanup, err)
	}
	if err := removeRecordedWorkspace(s.record); err != nil {
		return fmt.Errorf("%w: %w", ErrCleanup, err)
	}
	if s.entry != "" {
		if err := s.registry.Remove(s.entry); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: remove queued export workspace record: %w", ErrCleanup, err)
		}
	}
	return nil
}

// RecoverWorkspaces is called while holding the queue store lock.
func RecoverWorkspaces(journal string) error {
	registry, err := openWorkspaceRoot(journal)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer registry.Close()
	file, err := registry.Open(".")
	if err != nil {
		return err
	}
	entries, err := file.ReadDir(257)
	closeErr := file.Close()
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if len(entries) > 256 {
		return errors.New("export workspace journal exceeds 256 records")
	}
	var recoveryErr error
	for _, entry := range entries {
		extension := filepath.Ext(entry.Name())
		token := strings.TrimSuffix(entry.Name(), extension)
		if !validRecoveryToken(token) || !entry.Type().IsRegular() {
			continue
		}
		if extension == ".tmp" {
			recoveryErr = errors.Join(recoveryErr, registry.Remove(entry.Name()))
			continue
		}
		if extension != ".json" {
			continue
		}
		record, err := readRecoveryRecord(registry, entry.Name(), token)
		if err == nil {
			err = removeRecordedWorkspace(record)
		}
		if err == nil {
			err = registry.Remove(entry.Name())
		}
		if err != nil {
			recoveryErr = errors.Join(recoveryErr, fmt.Errorf("workspace record %s: %w", entry.Name(), err))
		}
	}
	return recoveryErr
}

func validRecoveryToken(token string) bool {
	return len(token) == 26 && strings.IndexFunc(token, func(c rune) bool {
		return (c < 'A' || c > 'Z') && (c < '2' || c > '7')
	}) == -1
}

func readRecoveryRecord(registry *os.Root, entry, token string) (recoveryRecord, error) {
	var record recoveryRecord
	file, err := registry.Open(entry)
	if err != nil {
		return record, err
	}
	data, err := io.ReadAll(io.LimitReader(file, 4097))
	if err := errors.Join(err, file.Close()); err != nil {
		return record, err
	}
	if len(data) > 4096 || json.Unmarshal(data, &record) != nil || !filepath.IsAbs(record.Directory) ||
		filepath.Clean(record.Directory) != record.Directory || filepath.Base(record.Directory) != recoveryPrefix+token ||
		record.Identity.Created == (syscall.Filetime{}) || record.Identity.ID == ([16]byte{}) {
		return recoveryRecord{}, errors.New("invalid queued export workspace record")
	}
	return record, nil
}

func removeRecordedWorkspace(record recoveryRecord) error {
	parent, err := os.OpenRoot(filepath.Dir(record.Directory))
	if err != nil {
		return err
	}
	defer parent.Close()
	guard, identity, err := openWorkspaceDirectory(record.Directory, syscall.GENERIC_READ|deleteAccess)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, errForeignWorkspace) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open interrupted workspace %q: %w", record.Directory, err)
	}
	defer guard.Close()
	if identity != record.Identity {
		return nil
	}
	root, err := parent.OpenRoot(filepath.Base(record.Directory))
	if err != nil {
		return err
	}
	defer root.Close()
	if err := checkWorkspaceRoot(root, identity); err != nil {
		return err
	}
	entries, err := guard.ReadDir(17)
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if len(entries) > 16 {
		return errors.New("too many files in queued export workspace")
	}
	for _, entry := range entries {
		if suffix, ok := strings.CutPrefix(entry.Name(), "video-editor-"); !ok || suffix == "" ||
			strings.IndexFunc(suffix, func(c rune) bool { return c < '0' || c > '9' }) != -1 || !entry.IsDir() {
			return fmt.Errorf("unexpected file %q in queued export workspace", entry.Name())
		}
	}
	for _, entry := range entries {
		if err := root.RemoveAll(entry.Name()); err != nil {
			return err
		}
	}
	remove := byte(1)
	if ok, _, err := setWorkspaceFileInfo.Call(guard.Fd(), dispositionInfo, uintptr(unsafe.Pointer(&remove)), unsafe.Sizeof(remove)); ok == 0 {
		return fmt.Errorf("remove queued export workspace %q: %w", record.Directory, err)
	}
	return nil
}

func openWorkspaceRoot(path string) (*os.Root, error) {
	guard, identity, err := openWorkspaceDirectory(path, syscall.GENERIC_READ)
	if err != nil {
		return nil, err
	}
	defer guard.Close()
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	if err := checkWorkspaceRoot(root, identity); err != nil {
		root.Close()
		return nil, err
	}
	return root, nil
}

func checkWorkspaceRoot(root *os.Root, expected workspaceIdentity) error {
	file, err := root.Open(".")
	if err != nil {
		return err
	}
	defer file.Close()
	actual, err := directoryIdentity(syscall.Handle(file.Fd()))
	if err != nil {
		return err
	}
	if actual != expected {
		return errForeignWorkspace
	}
	return nil
}

func openWorkspaceDirectory(path string, access uint32) (*os.File, workspaceIdentity, error) {
	var identity workspaceIdentity
	name, err := filepath.Abs(path)
	if err != nil {
		return nil, identity, err
	}
	if strings.HasPrefix(name, `\\.\`) {
		return nil, identity, errForeignWorkspace
	}
	if !strings.HasPrefix(name, `\\?\`) {
		if strings.HasPrefix(name, `\\`) {
			name = `\\?\UNC\` + name[2:]
		} else {
			name = `\\?\` + name
		}
	}
	native, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return nil, identity, err
	}
	handle, err := syscall.CreateFile(native, access, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil, syscall.OPEN_EXISTING,
		syscall.FILE_FLAG_BACKUP_SEMANTICS|syscall.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, identity, err
	}
	identity, err = directoryIdentity(handle)
	if err != nil {
		syscall.CloseHandle(handle)
		return nil, identity, err
	}
	return os.NewFile(uintptr(handle), path), identity, nil
}

func directoryIdentity(handle syscall.Handle) (workspaceIdentity, error) {
	var info syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(handle, &info); err != nil {
		return workspaceIdentity{}, err
	}
	if info.FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY == 0 ||
		info.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return workspaceIdentity{}, errForeignWorkspace
	}
	var fileID struct {
		volume uint64
		id     [16]byte
	}
	if ok, _, err := getWorkspaceFileInfo.Call(uintptr(handle), fileIDInfo, uintptr(unsafe.Pointer(&fileID)), unsafe.Sizeof(fileID)); ok == 0 {
		return workspaceIdentity{}, err
	}
	if fileID.id == ([16]byte{}) || info.CreationTime == (syscall.Filetime{}) {
		return workspaceIdentity{}, errors.New("workspace directory has no stable identity")
	}
	return workspaceIdentity{Volume: fileID.volume, ID: fileID.id, Created: info.CreationTime}, nil
}
