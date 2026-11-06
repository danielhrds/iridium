//go:build !windows

package ffmpeg

import "context"

func RecoverWorkspaces(string) error { return nil }

func RunWithWorkspaceRecovery(ctx context.Context, _, _ string, run func(context.Context) (string, error)) (string, error) {
	return run(ctx)
}

func workspaceParent(_ context.Context, parent string) (string, error) { return parent, nil }
