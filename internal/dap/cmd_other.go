//go:build !windows

package dap

import "os/exec"

func configureCmd(_ *exec.Cmd) {}
