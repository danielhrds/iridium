//go:build !windows

package exportfile

import "os"

func publish(candidate, destination string) error {
	return os.Link(candidate, destination)
}
