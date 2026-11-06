package ffmpeg

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func newRecoveryScope(t *testing.T) *workspaceScope {
	t.Helper()
	scope := &workspaceScope{journal: filepath.Join(t.TempDir(), "queue.workspaces"), parent: t.TempDir()}
	if err := scope.create(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = scope.registry.Close() })
	t.Cleanup(func() { _ = scope.lease.Close() })
	return scope
}

func TestRecoverWorkspacesPreservesReplacement(t *testing.T) {
	scope := newRecoveryScope(t)
	if err := scope.lease.Close(); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(scope.parent, "moved-workspace")
	if err := os.Rename(scope.record.Directory, moved); err != nil {
		t.Fatal(err)
	}
	// The replacement resembles a real workspace but has a different file ID.
	replacement := filepath.Join(scope.record.Directory, "video-editor-123", "keep.mp4")
	if err := os.MkdirAll(filepath.Dir(replacement), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(replacement, []byte("keep this file"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := RecoverWorkspaces(scope.journal); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(replacement); err != nil || string(data) != "keep this file" {
		t.Fatalf("recovery changed the replacement: %q, %v", data, err)
	}
	if _, err := os.Stat(moved); err != nil {
		t.Fatalf("recovery changed the moved workspace: %v", err)
	}
}

func TestRecoverWorkspacesWaitsForWriter(t *testing.T) {
	scope := newRecoveryScope(t)
	workspace, err := NewWorkspace(scope.record.Directory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = workspace.Close() })
	t.Setenv(helperEnvironment, "1")
	ctx, cancel := context.WithTimeout(context.WithValue(context.Background(), workspaceScopeKey{}, scope), 10*time.Second)
	defer cancel()
	request := helperRequest(t, "helper-hang")
	done := make(chan struct{})
	var runErr error
	go func() {
		_, runErr = workspace.Run(ctx, request)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("test writer did not stop")
		}
	})
	for ready := false; !ready; {
		select {
		case update := <-workspace.Updates():
			ready = update.Frame != nil && *update.Frame > 0
		case <-done:
			t.Fatalf("test writer stopped before recording: %v", runErr)
		case <-ctx.Done():
			t.Fatal("test writer did not start")
		}
	}
	if err := scope.lease.Close(); err != nil {
		t.Fatal(err)
	}
	const sharingViolation = syscall.Errno(32)
	if err := RecoverWorkspaces(scope.journal); !errors.Is(err, sharingViolation) {
		t.Fatalf("expected the inherited handle to block recovery: %v", err)
	}
	if _, err := os.Stat(workspace.Directory()); err != nil {
		t.Fatalf("recovery removed an active workspace: %v", err)
	}
	cancel()
	select {
	case <-done:
		if !errors.Is(runErr, context.Canceled) {
			t.Fatal(runErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("test writer survived cancellation")
	}
	if err := RecoverWorkspaces(scope.journal); err != nil {
		t.Fatal(err)
	}
	assertRemoved(t, scope.record.Directory)
	assertRemoved(t, filepath.Join(scope.journal, scope.entry))
}
