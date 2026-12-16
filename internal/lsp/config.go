package lsp

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

type ServerInfo struct {
	ExtensionID string   `json:"extensionId"`
	Command     string   `json:"command"`
	Args        []string `json:"args"`
	Transport   string   `json:"transport"`
}

type resolvedCommand struct {
	command string
	args    []string
}

func resolveNodeLSP(pkgName, scriptRelPath, fallbackBin string, extraArgs ...string) resolvedCommand {
	// Look beside the installed editor. The working directory can be a project.
	if exe, err := os.Executable(); err == nil {
		script := filepath.Join(filepath.Dir(exe), "node_modules", pkgName, filepath.FromSlash(scriptRelPath))
		if info, err := os.Stat(script); err == nil && !info.IsDir() {
			args := append([]string{script}, extraArgs...)
			return resolvedCommand{command: "node", args: args}
		}
	}

	// Fallback to global binary on PATH
	cmd := fallbackBin
	if runtime.GOOS == "windows" {
		if path, err := exec.LookPath(fallbackBin + ".cmd"); err == nil {
			return resolvedCommand{
				command: "cmd.exe",
				args:    append([]string{"/c", path}, extraArgs...),
			}
		}
	}
	return resolvedCommand{command: cmd, args: extraArgs}
}

func wrapWindowsBatchIfNeeded(command string, args []string) (string, []string) {
	if runtime.GOOS != "windows" {
		return command, args
	}
	resolved, err := exec.LookPath(command)
	if err != nil {
		return command, args
	}
	lower := strings.ToLower(resolved)
	if strings.HasSuffix(lower, ".cmd") || strings.HasSuffix(lower, ".bat") {
		return "cmd.exe", append([]string{"/c", resolved}, args...)
	}
	return resolved, args
}

func (m *Manager) resolveServer(language string) (ServerInfo, resolvedCommand, bool) {
	switch language {
	case "javascript", "typescript":
		rc := resolveNodeLSP("typescript-language-server", "lib/cli.mjs", "typescript-language-server", "--stdio")
		return ServerInfo{
			ExtensionID: "ext-lsp-typescript",
			Command:     rc.command,
			Args:        rc.args,
			Transport:   "stdio",
		}, rc, true

	case "python":
		rc := resolveNodeLSP("pyright", "dist/pyright-langserver.js", "pyright-langserver", "--stdio")
		return ServerInfo{
			ExtensionID: "ext-lsp-python",
			Command:     rc.command,
			Args:        rc.args,
			Transport:   "stdio",
		}, rc, true

	case "cpp", "c":
		var queryDriver string
		clangdBin := "clangd"
		if m.toolchain != nil {
			if qd := strings.TrimSpace(m.toolchain.GetResolvedQueryDriverArg()); qd != "" {
				queryDriver = qd
			}
			clangdBin = m.toolchain.ResolveClangdBinary()
		}
		args := []string{
			"--background-index",
			"--clang-tidy",
			"--suggest-missing-includes",
			"--completion-style=detailed",
			"--header-insertion=iwyu",
			"--fallback-style=llvm",
		}
		if queryDriver != "" {
			args = append(args, queryDriver)
		}
		rc := resolvedCommand{command: clangdBin, args: args}
		return ServerInfo{
			ExtensionID: "ext-lsp-cpp",
			Command:     rc.command,
			Args:        rc.args,
			Transport:   "stdio",
		}, rc, true

	case "go":
		rc := resolvedCommand{command: "gopls", args: []string{}}
		return ServerInfo{
			ExtensionID: "ext-lsp-go",
			Command:     rc.command,
			Args:        rc.args,
			Transport:   "stdio",
		}, rc, true

	case "rust":
		rc := resolvedCommand{command: "rust-analyzer", args: []string{}}
		return ServerInfo{
			ExtensionID: "ext-lsp-rust",
			Command:     rc.command,
			Args:        rc.args,
			Transport:   "stdio",
		}, rc, true

	case "java":
		rc := resolvedCommand{command: "jdtls", args: []string{}}
		return ServerInfo{
			ExtensionID: "ext-lsp-java",
			Command:     rc.command,
			Args:        rc.args,
			Transport:   "stdio",
		}, rc, true

	default:
		return ServerInfo{}, resolvedCommand{}, false
	}
}

func (m *Manager) ListAvailable() map[string]ServerInfo {
	langs := []string{"javascript", "typescript", "python", "cpp", "c", "go", "rust", "java"}
	out := make(map[string]ServerInfo, len(langs))
	for _, lang := range langs {
		if info, _, ok := m.resolveServer(lang); ok {
			out[lang] = info
		}
	}
	return out
}
