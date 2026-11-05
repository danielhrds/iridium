//go:build !windows

package exportfile

import (
	"context"
	"errors"
)

type Replacement struct{}

var errUnsupportedReplacement = errors.New("safe overwrite is available on Windows")

func CaptureReplacement(context.Context, string, ...string) (*Replacement, error) {
	return nil, errUnsupportedReplacement
}

func (*Replacement) check(string, []string) error { return errUnsupportedReplacement }

func (*Replacement) publish(context.Context, string, string, []string) (string, error) {
	return "", errUnsupportedReplacement
}
