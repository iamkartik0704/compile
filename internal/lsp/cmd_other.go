//go:build !windows

package lsp

import "os/exec"

func configureCmd(_ *exec.Cmd) {}
