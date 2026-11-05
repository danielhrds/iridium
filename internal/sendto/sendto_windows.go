package sendto

/*
#cgo CXXFLAGS: -std=c++17
#cgo LDFLAGS: -lole32 -lshell32 -lshlwapi -luuid
#include "sendto_windows.h"
*/
import "C"

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf8"
	"unsafe"

	"video-editor/internal/exportfile"
)

const FlagName = "send-to"

const (
	editorToken   = "editor"
	profilePrefix = "profile-"
)

func arguments(profile string) string {
	token := editorToken
	if profile != "" {
		token = profilePrefix + base64.RawURLEncoding.EncodeToString([]byte(profile))
	}
	return "--" + FlagName + "=" + token + " --"
}

func ParseLaunch(token string, paths []string) (media, profile string, err error) {
	if len(paths) != 1 || paths[0] == "" {
		return "", "", errors.New("Select one video in File Explorer and use Send To.")
	}
	path := paths[0]
	if !filepath.IsAbs(path) || strings.ContainsAny(path[len(filepath.VolumeName(path)):], "\x00<>:\"|?*") {
		return "", "", errors.New("Windows supplied an invalid Send To path. Open the video from File > Open Video.")
	}
	if token == editorToken {
		return path, "", nil
	}
	encoded, ok := strings.CutPrefix(token, profilePrefix)
	if ok && encoded != "" && len(encoded) <= base64.RawURLEncoding.EncodedLen(64*utf8.UTFMax) {
		name, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
		if err == nil && utf8.Valid(name) && !strings.ContainsRune(string(name), 0) {
			return path, string(name), nil
		}
	}
	return "", "", errors.New("This Send To shortcut has an invalid profile reference.")
}

func shortcutName(profile string) string {
	if profile == "" {
		return "Video Editor.lnk"
	}
	var label strings.Builder
	label.WriteString("Video Editor - ")
	for _, r := range profile {
		if strings.ContainsRune(`%<>:"/\|?*`, r) {
			fmt.Fprintf(&label, "%%%02X", r)
		} else {
			label.WriteRune(r)
		}
	}
	label.WriteString(".lnk")
	return label.String()
}

func Change(profile string, install bool) error {
	directory, err := folder()
	if err != nil {
		return err
	}
	if !install {
		return remove(directory, profile)
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return create(directory, exe, profile)
}

func folder() (string, error) {
	var path *C.wchar_t
	var length C.size_t
	result := C.sendto_folder(&path, &length)
	defer C.sendto_free(path)
	if err := shellError("find the Send To folder", result); err != nil {
		return "", err
	}
	directory := syscall.UTF16ToString(unsafe.Slice((*uint16)(unsafe.Pointer(path)), int(length)))
	if !filepath.IsAbs(directory) {
		return "", errors.New("Windows returned an invalid Send To folder")
	}
	return directory, nil
}

func create(directory, exe, profile string) error {
	path, err := exportfile.ResolveDestination(filepath.Join(directory, shortcutName(profile)), ".lnk")
	if err != nil {
		return err
	}
	// Build the link in an isolated sibling directory before publishing its final name.
	temporary, err := os.MkdirTemp(directory, ".video-editor-*")
	if err != nil {
		return err
	}
	defer os.Remove(temporary)
	candidate := filepath.Join(temporary, "shortcut.lnk")
	defer os.Remove(candidate)
	target, err := wide(exe)
	if err != nil {
		return err
	}
	file, err := wide(candidate)
	if err != nil {
		return err
	}
	args, err := wide(arguments(profile))
	if err != nil {
		return err
	}
	if err := shellError("create the Send To shortcut", C.sendto_write(file, target, args)); err != nil {
		return err
	}
	return exportfile.Publish(candidate, path)
}

func remove(directory, profile string) error {
	file, err := wide(filepath.Join(directory, shortcutName(profile)))
	if err != nil {
		return err
	}
	args, err := wide(arguments(profile))
	if err != nil {
		return err
	}
	result := C.sendto_remove(file, args)
	if result == 1 {
		return errors.New("the existing file is not a matching Video Editor shortcut")
	}
	return shellError("remove the Send To shortcut", result)
}

func wide(value string) (*C.wchar_t, error) {
	p, err := syscall.UTF16PtrFromString(value)
	return (*C.wchar_t)(unsafe.Pointer(p)), err
}

func shellError(action string, result C.long) error {
	code := uint32(result)
	if code&0x80000000 == 0 {
		return nil
	}
	if code&0xffff0000 == 0x80070000 {
		return fmt.Errorf("%s: %w", action, syscall.Errno(code&0xffff))
	}
	return fmt.Errorf("%s: HRESULT 0x%08x", action, code)
}
