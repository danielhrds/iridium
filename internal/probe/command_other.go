//go:build !windows

package probe

import "os/exec"

func configureCommand(command *exec.Cmd) {}
