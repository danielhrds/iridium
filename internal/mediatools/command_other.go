//go:build !windows

package mediatools

import "os/exec"

func configureCommand(command *exec.Cmd) {}
