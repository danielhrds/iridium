//go:build !windows

package ffmpeg

import (
	"context"
	"os/exec"
)

func configureCommand(command *exec.Cmd) {}

func startExportCommand(_ context.Context, command *exec.Cmd) error { return command.Start() }
