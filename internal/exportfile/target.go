package exportfile

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type CollisionPolicy string

const (
	Ask       CollisionPolicy = "ask"
	Rename    CollisionPolicy = "rename"
	Overwrite CollisionPolicy = "overwrite"
	Skip      CollisionPolicy = "skip"
)

func (p CollisionPolicy) Valid() bool {
	return p == Ask || p == Rename || p == Overwrite || p == Skip
}

var ErrSkipped = errors.New("export skipped because the destination already exists")

type RecoveryError struct {
	Path string
	Err  error
}

func (e *RecoveryError) Error() string {
	return fmt.Sprintf("Could not restore the original destination. The original is preserved at %q: %v", e.Path, e.Err)
}

func (e *RecoveryError) Unwrap() error { return e.Err }

// A zero policy preserves the original new-file-only behavior for existing callers and saved jobs.
type Target struct {
	Path        string
	Policy      CollisionPolicy
	Replacement *Replacement
}

func (t Target) Check(extension string, sources ...string) (Target, error) {
	if t.Policy != "" && !t.Policy.Valid() {
		return t, errors.New("unknown export collision policy")
	}
	path, err := resolvePath(t.Path, extension)
	if err != nil {
		return t, err
	}
	t.Path = path
	if t.Policy == Rename {
		return t, nil
	}
	if t.Policy == Overwrite && t.Replacement != nil {
		return t, t.Replacement.check(path, sources)
	}
	if _, err := os.Lstat(path); err == nil {
		if t.Policy == Skip {
			return t, ErrSkipped
		}
		return t, destinationExists(path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return t, fmt.Errorf("inspect export destination: %w", err)
	}
	return t, nil
}

// Publish commits an already validated candidate on the destination volume and returns its actual path.
// A nonempty path with an error means publication succeeded and cleanup needs attention.
func (t Target) Publish(ctx context.Context, candidate string, sources ...string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if t.Policy == Overwrite && t.Replacement != nil {
		return t.Replacement.publish(ctx, candidate, t.Path, sources)
	}
	const maxNames = 1000
	path := t.Path
	extension := filepath.Ext(path)
	stem := strings.TrimSuffix(path, extension)
	for number := 1; number <= maxNames; number++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		err := Publish(candidate, path)
		if err == nil {
			return path, nil
		}
		if t.Policy != Rename && t.Policy != Skip {
			return "", err
		}
		// Windows may report an occupied directory as access denied rather than already exists.
		if !errors.Is(err, os.ErrExist) {
			if _, inspectErr := os.Lstat(path); inspectErr != nil {
				return "", err
			}
		}
		if t.Policy == Skip {
			return "", ErrSkipped
		}
		path = fmt.Sprintf("%s (%d)%s", stem, number+1, extension)
	}
	return "", fmt.Errorf("could not find a free name for %q within %d attempts", t.Path, maxNames)
}
