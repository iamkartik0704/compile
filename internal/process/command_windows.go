package process

import (
	"context"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// BackgroundCommand creates a command for capturing output without opening a Windows console.
func BackgroundCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	return cmd
}
