// Package openwith adds Iridium to the Windows "Open with" list for video files and to
// Settings › Default apps, for the current user only. Windows does not let an app make itself the
// default; the user picks it in Settings or with "Always" in the Open with dialog.
package openwith

import (
	"errors"
	"path/filepath"
	"syscall"
	"unsafe"

	"video-editor/internal/mediafiles"
)

// FlagName is the command-line flag the registered command passes to open viewer mode.
const FlagName = "viewer"

const (
	progID      = "Iridium.Video"
	appName     = "Iridium"
	description = "Video viewer and editor"
	// userSoftware is the per-user root, HKEY_CURRENT_USER\Software. Nothing needs elevation.
	userSoftware = `Software`
)

var (
	advapi32          = syscall.NewLazyDLL("advapi32.dll")
	shell32           = syscall.NewLazyDLL("shell32.dll")
	regCreateKeyEx    = advapi32.NewProc("RegCreateKeyExW")
	regSetValueEx     = advapi32.NewProc("RegSetValueExW")
	regDeleteTree     = advapi32.NewProc("RegDeleteTreeW")
	regDeleteKeyValue = advapi32.NewProc("RegDeleteKeyValueW")
	regGetValue       = advapi32.NewProc("RegGetValueW")
	shChangeNotify    = shell32.NewProc("SHChangeNotify")
	shellExecute      = shell32.NewProc("ShellExecuteW")
)

const (
	hkeyCurrentUser   = 0x80000001
	keyWrite          = 0x20006
	regSZ             = 1
	rrfRTRegSZ        = 0x00000002
	errorFileNotFound = 2
	shcneAssocChanged = 0x08000000
)

// Register adds exe to "Open with" for every supported video extension and lists it in
// Settings › Default apps. It only writes under HKEY_CURRENT_USER.
func Register(exe string) error { return register(userSoftware, exe) }

// Unregister removes everything Register wrote. Other apps' entries are left as they are.
func Unregister(exe string) error { return unregister(userSoftware, exe) }

// Status reports whether Iridium is registered, and whether the registration runs exe.
func Status(exe string) (registered, current bool, err error) { return status(userSoftware, exe) }

// OpenDefaultAppsSettings opens Settings › Default apps on Iridium's page.
func OpenDefaultAppsSettings() error {
	uri, err := syscall.UTF16PtrFromString("ms-settings:defaultapps?registeredAppUser=" + appName)
	if err != nil {
		return err
	}
	verb, _ := syscall.UTF16PtrFromString("open")
	result, _, _ := shellExecute.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(uri)), 0, 0, 1)
	if result <= 32 {
		return errors.New("Windows could not open Default apps settings")
	}
	return nil
}

func command(exe string) string { return `"` + exe + `" -` + FlagName + ` "%1"` }

func register(base, exe string) error {
	if !filepath.IsAbs(exe) {
		return errors.New("the executable path must be absolute")
	}
	classes := base + `\Classes`
	application := classes + `\Applications\` + filepath.Base(exe)
	icon := `"` + exe + `",0`
	values := []struct{ key, name, data string }{
		{classes + `\` + progID, "", "Video (" + appName + ")"},
		{classes + `\` + progID, "FriendlyTypeName", "Video (" + appName + ")"},
		{classes + `\` + progID + `\DefaultIcon`, "", icon},
		{classes + `\` + progID + `\shell\open\command`, "", command(exe)},
		{application, "FriendlyAppName", appName},
		{application + `\DefaultIcon`, "", icon},
		{application + `\shell\open\command`, "", command(exe)},
		{base + `\` + appName + `\Capabilities`, "ApplicationName", appName},
		{base + `\` + appName + `\Capabilities`, "ApplicationDescription", description},
		{base + `\RegisteredApplications`, appName, base + `\` + appName + `\Capabilities`},
	}
	for _, extension := range mediafiles.VideoExtensions {
		values = append(values,
			struct{ key, name, data string }{application + `\SupportedTypes`, extension, ""},
			struct{ key, name, data string }{classes + `\` + extension + `\OpenWithProgids`, progID, ""},
			struct{ key, name, data string }{base + `\` + appName + `\Capabilities\FileAssociations`, extension, progID},
		)
	}
	for _, value := range values {
		if err := setString(value.key, value.name, value.data); err != nil {
			return err
		}
	}
	notifyAssociations()
	return nil
}

func unregister(base, exe string) error {
	classes := base + `\Classes`
	var errs []error
	for _, tree := range []string{
		classes + `\` + progID,
		classes + `\Applications\` + filepath.Base(exe),
		base + `\` + appName,
	} {
		if err := deleteTree(tree); err != nil {
			errs = append(errs, err)
		}
	}
	for _, extension := range mediafiles.VideoExtensions {
		if err := deleteValue(classes+`\`+extension+`\OpenWithProgids`, progID); err != nil {
			errs = append(errs, err)
		}
	}
	if err := deleteValue(base+`\RegisteredApplications`, appName); err != nil {
		errs = append(errs, err)
	}
	notifyAssociations()
	return errors.Join(errs...)
}

func status(base, exe string) (registered, current bool, err error) {
	value, found, err := getString(base+`\Classes\`+progID+`\shell\open\command`, "")
	if err != nil || !found {
		return false, false, err
	}
	return true, value == command(exe), nil
}

func setString(key, name, data string) error {
	keyPtr, err := syscall.UTF16PtrFromString(key)
	if err != nil {
		return err
	}
	var handle syscall.Handle
	if code, _, _ := regCreateKeyEx.Call(hkeyCurrentUser, uintptr(unsafe.Pointer(keyPtr)), 0, 0, 0, keyWrite, 0, uintptr(unsafe.Pointer(&handle)), 0); code != 0 {
		return &registryError{"create", key, syscall.Errno(code)}
	}
	defer syscall.RegCloseKey(handle)
	namePtr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	text, err := syscall.UTF16FromString(data)
	if err != nil {
		return err
	}
	size := uintptr(len(text) * 2)
	if code, _, _ := regSetValueEx.Call(uintptr(handle), uintptr(unsafe.Pointer(namePtr)), 0, regSZ, uintptr(unsafe.Pointer(&text[0])), size); code != 0 {
		return &registryError{"write", key + `\` + name, syscall.Errno(code)}
	}
	return nil
}

func getString(key, name string) (string, bool, error) {
	keyPtr, err := syscall.UTF16PtrFromString(key)
	if err != nil {
		return "", false, err
	}
	namePtr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return "", false, err
	}
	buffer := make([]uint16, 1024)
	size := uint32(len(buffer) * 2)
	code, _, _ := regGetValue.Call(hkeyCurrentUser, uintptr(unsafe.Pointer(keyPtr)), uintptr(unsafe.Pointer(namePtr)), rrfRTRegSZ, 0, uintptr(unsafe.Pointer(&buffer[0])), uintptr(unsafe.Pointer(&size)))
	switch code {
	case 0:
		return syscall.UTF16ToString(buffer), true, nil
	case errorFileNotFound:
		return "", false, nil
	default:
		return "", false, &registryError{"read", key + `\` + name, syscall.Errno(code)}
	}
}

// deleteTree removes key with its values and subkeys. A missing key is not an error.
func deleteTree(key string) error {
	keyPtr, err := syscall.UTF16PtrFromString(key)
	if err != nil {
		return err
	}
	if code, _, _ := regDeleteTree.Call(hkeyCurrentUser, uintptr(unsafe.Pointer(keyPtr))); code != 0 && code != errorFileNotFound {
		return &registryError{"delete", key, syscall.Errno(code)}
	}
	// RegDeleteTree with a subkey name also removes that key; delete it through its parent in
	// case an older Windows only emptied it.
	parent, child := filepath.Split(key)
	handle, err := openKey(filepath.Clean(parent))
	if errors.Is(err, syscall.ERROR_FILE_NOT_FOUND) {
		return nil
	}
	if err != nil {
		return err
	}
	defer syscall.RegCloseKey(handle)
	childPtr, err := syscall.UTF16PtrFromString(child)
	if err != nil {
		return err
	}
	if code, _, _ := regDeleteKeyEx.Call(uintptr(handle), uintptr(unsafe.Pointer(childPtr)), 0, 0); code != 0 && code != errorFileNotFound {
		return &registryError{"delete", key, syscall.Errno(code)}
	}
	return nil
}

var regDeleteKeyEx = advapi32.NewProc("RegDeleteKeyExW")

func openKey(key string) (syscall.Handle, error) {
	keyPtr, err := syscall.UTF16PtrFromString(key)
	if err != nil {
		return 0, err
	}
	var handle syscall.Handle
	if err := syscall.RegOpenKeyEx(hkeyCurrentUser, keyPtr, 0, keyWrite, &handle); err != nil {
		return 0, err
	}
	return handle, nil
}

func deleteValue(key, name string) error {
	keyPtr, err := syscall.UTF16PtrFromString(key)
	if err != nil {
		return err
	}
	namePtr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	if code, _, _ := regDeleteKeyValue.Call(hkeyCurrentUser, uintptr(unsafe.Pointer(keyPtr)), uintptr(unsafe.Pointer(namePtr))); code != 0 && code != errorFileNotFound {
		return &registryError{"delete", key + `\` + name, syscall.Errno(code)}
	}
	return nil
}

func notifyAssociations() { shChangeNotify.Call(shcneAssocChanged, 0, 0, 0) }

type registryError struct {
	operation, key string
	err            syscall.Errno
}

func (e *registryError) Error() string {
	return "cannot " + e.operation + " HKEY_CURRENT_USER\\" + e.key + ": " + e.err.Error()
}

func (e *registryError) Unwrap() error { return e.err }
