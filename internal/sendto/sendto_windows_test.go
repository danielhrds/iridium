package sendto

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"unsafe"
)

func TestSendToArguments(t *testing.T) {
	path := `D:\Clipes & revisões\vídeo (1) %TEMP%! 東京.mp4`
	for _, want := range []string{"", `Perfil "60 FPS" %TEMP% \ & 東京`} {
		line, err := syscall.UTF16PtrFromString("editor.exe " + arguments(want) + " " + syscall.EscapeArg(path))
		if err != nil {
			t.Fatal(err)
		}
		var count int32
		argv, err := syscall.CommandLineToArgv(line, &count)
		if err != nil {
			t.Fatal(err)
		}
		args := make([]string, count-1)
		for i := range args {
			args[i] = syscall.UTF16ToString(argv[i+1][:])
		}
		syscall.LocalFree(syscall.Handle(uintptr(unsafe.Pointer(argv))))
		flags := flag.NewFlagSet("editor", flag.ContinueOnError)
		token := flags.String(FlagName, "", "")
		if err := flags.Parse(args); err != nil {
			t.Fatal(err)
		}
		media, name, err := ParseLaunch(*token, flags.Args())
		if err != nil || media != path || name != want {
			t.Fatalf("launch = %q, %q, %v", media, name, err)
		}
	}
	for _, paths := range [][]string{nil, {path, path}, {""}} {
		if _, _, err := ParseLaunch(editorToken, paths); err == nil {
			t.Fatalf("accepted unsupported selection %q", paths)
		}
	}
	if _, _, err := ParseLaunch("profile-!!", []string{path}); err == nil {
		t.Fatal("accepted invalid profile token")
	}
	if _, _, err := ParseLaunch(editorToken, []string{`D:\Clips\video C:\Users\Editor\Temp.mp4`}); err == nil {
		t.Fatal("accepted an invalid path supplied after Shell expansion")
	}
}

func TestSendToShortcutLifecycle(t *testing.T) {
	dir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, profile := range []string{"", `Perfil \ / % " & 60 FPS`} {
		if err := create(dir, exe, profile); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, shortcutName(profile))
		data, err := os.ReadFile(path)
		if err != nil || len(data) == 0 {
			t.Fatalf("missing shell link: %v", err)
		}
		if err := create(dir, exe, profile); !errors.Is(err, os.ErrExist) {
			t.Fatalf("duplicate install = %v", err)
		}
		foreign := filepath.Join(dir, shortcutName("other"))
		if err := os.Rename(path, foreign); err != nil {
			t.Fatal(err)
		}
		if err := remove(dir, "other"); err == nil {
			t.Fatal("removed a shortcut with different launch arguments")
		}
		if got, err := os.ReadFile(foreign); err != nil || string(got) != string(data) {
			t.Fatalf("unowned shortcut changed: %v", err)
		}
		if err := os.Rename(foreign, path); err != nil {
			t.Fatal(err)
		}
		if err := remove(dir, profile); err != nil {
			t.Fatal(err)
		}
		if err := remove(dir, profile); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("second remove = %v", err)
		}
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("Send To left files behind: %v, %v", entries, err)
	}
}
