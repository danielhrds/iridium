package releasekey

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

// dpapiEntropy keeps the release key's DPAPI blob apart from any other DPAPI data.
const dpapiEntropy = "iridium release key v1"

var (
	crypt32            = syscall.NewLazyDLL("crypt32.dll")
	kernel32           = syscall.NewLazyDLL("kernel32.dll")
	cryptProtectData   = crypt32.NewProc("CryptProtectData")
	cryptUnprotectData = crypt32.NewProc("CryptUnprotectData")
	localFree          = kernel32.NewProc("LocalFree")
)

type dataBlob struct {
	size uint32
	data *byte
}

func blobOf(b []byte) *dataBlob {
	if len(b) == 0 {
		return &dataBlob{}
	}
	return &dataBlob{size: uint32(len(b)), data: &b[0]}
}

// cryptprotectUIForbidden makes DPAPI fail instead of showing a prompt.
const cryptprotectUIForbidden = 0x1

func protect(secret []byte) ([]byte, error) {
	return dpapi(cryptProtectData, secret)
}

func unprotect(blob []byte) ([]byte, error) {
	return dpapi(cryptUnprotectData, blob)
}

func dpapi(proc *syscall.LazyProc, input []byte) ([]byte, error) {
	entropy := []byte(dpapiEntropy)
	var out dataBlob
	ok, _, err := proc.Call(uintptr(unsafe.Pointer(blobOf(input))), 0, uintptr(unsafe.Pointer(blobOf(entropy))), 0, 0,
		cryptprotectUIForbidden, uintptr(unsafe.Pointer(&out)))
	if ok == 0 {
		return nil, err
	}
	defer localFree.Call(uintptr(unsafe.Pointer(out.data)))
	return append([]byte(nil), unsafe.Slice(out.data, out.size)...), nil
}

// Store writes the DPAPI-protected working copy to path. It refuses to replace an existing file.
func (k *Key) Store(path string) error {
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("%s already exists", path)
	}
	seed := k.private.Seed()
	blob, err := protect(seed)
	clear(seed)
	if err != nil {
		return err
	}
	temporary := path + ".tmp"
	if err := os.WriteFile(temporary, blob, 0o600); err != nil {
		return err
	}
	return os.Rename(temporary, path)
}

// Load reads the working copy written by Store.
func Load(path string) (*Key, error) {
	blob, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	seed, err := unprotect(blob)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("cannot read the release key %s; restore it from the backup", path), err)
	}
	defer clear(seed)
	return fromSeed(seed)
}
