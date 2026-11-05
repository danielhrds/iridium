package exportfile

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func writeOutputFixture(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
}

func requireOutputContents(t *testing.T, path, contents string) {
	t.Helper()
	if data, err := os.ReadFile(path); err != nil || string(data) != contents {
		t.Fatalf("%q: got %q, %v; want %q", path, data, err, contents)
	}
}

func TestDestinationPoliciesWithLateCollision(t *testing.T) {
	for _, policy := range []CollisionPolicy{Ask, Rename, Overwrite, Skip} {
		t.Run(string(policy), func(t *testing.T) {
			dir := t.TempDir()
			path, candidate := filepath.Join(dir, "corte espaço.mp4"), filepath.Join(dir, "validated.mp4")
			target, err := (Target{Path: path, Policy: policy}).Check(".mp4")
			if err != nil {
				t.Fatal(err)
			}
			writeOutputFixture(t, candidate, "new output")
			writeOutputFixture(t, path, "arrived after check")
			occupied := filepath.Join(dir, "corte espaço (2).mp4")
			writeOutputFixture(t, occupied, "previous export")
			result, err := target.Publish(context.Background(), candidate)
			switch policy {
			case Rename:
				if err != nil || result != filepath.Join(dir, "corte espaço (3).mp4") {
					t.Fatalf("renamed export = %q, %v", result, err)
				}
				requireOutputContents(t, result, "new output")
			case Skip:
				if result != "" || !errors.Is(err, ErrSkipped) {
					t.Fatalf("skip = %q, %v", result, err)
				}
				if _, err := target.Check(".mp4"); !errors.Is(err, ErrSkipped) {
					t.Fatalf("existing file was not skipped before encoding: %v", err)
				}
			default:
				if result != "" || !errors.Is(err, os.ErrExist) {
					t.Fatalf("unapproved late collision = %q, %v", result, err)
				}
			}
			requireOutputContents(t, path, "arrived after check")
			requireOutputContents(t, occupied, "previous export")
		})
	}
}
