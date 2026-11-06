package ffmpeg

import (
	"context"
	"os/exec"
	"syscall"
)

func configureCommand(command *exec.Cmd) {
	const createNoWindow = 0x08000000
	command.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}

func startExportCommand(ctx context.Context, command *exec.Cmd) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := ensureExportJob(); err != nil {
		return err
	}
	if scope := workspaceScopeFromContext(ctx); scope != nil {
		if err := scope.inherit(command); err != nil {
			return err
		}
	}
	return command.Start()
}
