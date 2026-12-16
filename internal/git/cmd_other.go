//go:build !windows

package git

import "os/exec"

func configureCmd(_ *exec.Cmd) {}