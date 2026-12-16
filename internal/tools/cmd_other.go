//go:build !windows

package tools

import "os/exec"

func configureCmd(_ *exec.Cmd) {}
