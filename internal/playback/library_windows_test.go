package playback

import (
	"context"
	"errors"
	"os"
	"syscall"
	"testing"
)

func TestSharedLibraryLifetime(t *testing.T) {
	path := os.Getenv("VIDEO_EDITOR_MPV_DLL")
	if path == "" {
		t.Skip("set VIDEO_EDITOR_MPV_DLL")
	}
	library := NewLibrary(path)
	t.Cleanup(func() {
		if err := library.Close(); err != nil {
			t.Error(err)
		}
		if library.module != 0 || library.users != 0 {
			t.Error("shared module survived its owner and users")
		}
	})
	for range 2 {
		resolved, err := library.acquire(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := library.release(); err != nil {
				t.Error(err)
			}
		})
		if resolved != library.resolvedPath {
			t.Fatal("player did not receive the verified module path")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := library.acquire(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled acquisition: %v", err)
	}
	if err := library.Close(); err != nil {
		t.Fatal(err)
	}
	if library.module == 0 {
		t.Fatal("owner unloaded the module while players still used it")
	}
	if _, err := syscall.GetProcAddress(syscall.Handle(library.module), "mpv_client_api_version"); err != nil {
		t.Fatal(err)
	}
	if _, err := library.acquire(context.Background()); !errors.Is(err, ErrLibraryClosed) {
		t.Fatalf("closed library accepted a player: %v", err)
	}
}
