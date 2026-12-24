//go:build !windows

package process

import (
	"context"
	"os/exec"
)

// BackgroundCommand creates a command for capturing output in the background.
func BackgroundCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, name, args...)
}
