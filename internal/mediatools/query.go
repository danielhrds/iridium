package mediatools

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

const (
	queryTimeout     = 5 * time.Second
	queryOutputLimit = 1 << 20
	queryWaitDelay   = time.Second
	errorOutputLimit = 4096
)

func query(parent context.Context, path string, arguments ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(parent, queryTimeout)
	defer cancel()

	output := limitedOutput{cancel: cancel}
	command := exec.CommandContext(ctx, path, arguments...)
	command.WaitDelay = queryWaitDelay
	// os/exec serializes writes when stdout and stderr share the same comparable writer.
	command.Stdout, command.Stderr = &output, &output
	configureCommand(command)
	err := command.Run()
	operation := fmt.Sprintf("%q %s", path, strings.Join(arguments, " "))
	if output.exceeded {
		return nil, fmt.Errorf("%s exceeded the %d-byte query output limit", operation, queryOutputLimit)
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("%s did not complete: %w", operation, ctx.Err())
		}
		diagnostic := output.buffer.String()
		if len(diagnostic) > errorOutputLimit {
			diagnostic = diagnostic[:errorOutputLimit] + " (truncated)"
		}
		return nil, fmt.Errorf("%s failed; check the executable and its required libraries: %w; %s", operation, err, strings.TrimSpace(diagnostic))
	}
	return output.buffer.Bytes(), nil
}

type limitedOutput struct {
	buffer   bytes.Buffer
	cancel   context.CancelFunc
	exceeded bool
}

func (output *limitedOutput) Write(data []byte) (int, error) {
	if output.exceeded {
		return len(data), nil
	}
	remaining := queryOutputLimit - output.buffer.Len()
	if len(data) > remaining {
		output.buffer.Write(data[:remaining])
		output.exceeded = true
		output.cancel()
	} else {
		output.buffer.Write(data)
	}
	return len(data), nil
}
