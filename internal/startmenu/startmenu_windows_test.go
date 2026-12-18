package startmenu

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStartMenuShortcutLifecycle(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Programs")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if installed, _, err := status(dir, exe); err != nil || installed {
		t.Fatalf("empty folder status = %t, %v", installed, err)
	}
	if err := remove(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("remove missing = %v", err)
	}

	other := filepath.Join(filepath.Dir(exe), "other copy", "iridium.exe")
	if err := add(dir, other); err != nil {
		t.Fatal(err)
	}
	if installed, current, err := status(dir, exe); err != nil || !installed || current {
		t.Fatalf("other copy status = %t, %t, %v", installed, current, err)
	}
	// Adding again repoints the owned shortcut instead of failing on the existing name.
	if err := add(dir, exe); err != nil {
		t.Fatal(err)
	}
	if installed, current, err := status(dir, exe); err != nil || !installed || !current {
		t.Fatalf("status = %t, %t, %v", installed, current, err)
	}
	if target, err := read(filepath.Join(dir, shortcutName)); err != nil || !sameFile(target, exe) {
		t.Fatalf("target = %q, %v", target, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("folder has %d entries (%v), want only the shortcut", len(entries), err)
	}
	if err := remove(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, shortcutName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("shortcut still present: %v", err)
	}
}

func TestStartMenuKeepsForeignShortcut(t *testing.T) {
	dir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, shortcutName)
	data := []byte("not an Iridium shortcut")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if installed, _, err := status(dir, exe); err != nil || installed {
		t.Fatalf("foreign status = %t, %v", installed, err)
	}
	if err := add(dir, exe); !errors.Is(err, ErrForeign) {
		t.Fatalf("add over foreign = %v", err)
	}
	if err := remove(dir); !errors.Is(err, ErrForeign) {
		t.Fatalf("remove foreign = %v", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != string(data) {
		t.Fatalf("foreign file changed: %q, %v", got, err)
	}
	if err := add(dir, "relative.exe"); err == nil {
		t.Fatal("accepted a relative executable path")
	}
}

func sameFile(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}
