package lsp

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
)

const compilerConfigFile = "cpp-compiler-config.json"

var (
	appleClangVerRe = regexp.MustCompile(`(?i)Apple clang version (\d+)`)
	leadingIntRe    = regexp.MustCompile(`^(\d+)`)
)

type CompilerInfo struct {
	Label   string `json:"label"`
	BinDir  string `json:"binDir"`
	IsClang bool   `json:"isClang"`
}

type CompilerConfig struct {
	ManualOverride   string        `json:"manualOverride"`
	SelectedCompiler *CompilerInfo `json:"selectedCompiler"`
}

type CompilersResponse struct {
	Compilers []CompilerInfo `json:"compilers"`
	Config    CompilerConfig `json:"config"`
}

type ToolchainValidation struct {
	Success            bool   `json:"success"`
	Error              string `json:"error,omitempty"`
	RemediationCommand string `json:"remediationCommand,omitempty"`
	Reason             string `json:"reason,omitempty"`
	IsWindows          bool   `json:"isWindows,omitempty"`
	IsLinux            bool   `json:"isLinux,omitempty"`
	IsMacOs            bool   `json:"isMacOs,omitempty"`
}

type compilerVersionInfo struct {
	majorVersion int
	isAppleClang bool
	isClang      bool
	isGcc        bool
	arch         string
}

type Toolchain struct {
	configDir string

	mu           sync.RWMutex
	compDBMu     sync.Mutex
	versionCache map[string]*compilerVersionInfo
	macOSSDKPath string
}

func NewToolchain(configDir string) *Toolchain {
	if configDir == "" {
		if base, err := os.UserConfigDir(); err == nil {
			configDir = filepath.Join(base, "compile-editor")
		}
	}
	if configDir != "" {
		_ = os.MkdirAll(configDir, 0o700)
	}
	return &Toolchain{
		configDir:    configDir,
		versionCache: make(map[string]*compilerVersionInfo),
	}
}

func (t *Toolchain) ClearCache() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.macOSSDKPath = ""
	t.versionCache = make(map[string]*compilerVersionInfo)
}

func (t *Toolchain) GetCompilerConfig() CompilerConfig {
	cfgPath := filepath.Join(t.configDir, compilerConfigFile)
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return CompilerConfig{ManualOverride: "", SelectedCompiler: nil}
	}

	var cfg CompilerConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return CompilerConfig{ManualOverride: "", SelectedCompiler: nil}
	}

	// Safeguard: if the saved compiler folder was deleted, clear it to force a fresh scan
	if cfg.SelectedCompiler != nil && cfg.SelectedCompiler.BinDir != "" {
		if _, err := os.Stat(filepath.FromSlash(cfg.SelectedCompiler.BinDir)); err != nil {
			cfg.SelectedCompiler = nil
		}
	}
	return cfg
}

func (t *Toolchain) SaveCompilerConfig(cfg CompilerConfig) error {
	if t.configDir == "" {
		return fmt.Errorf("config directory unavailable")
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(t.configDir, compilerConfigFile), raw, 0o600)
}

func (t *Toolchain) DetectCppCompilers() []CompilerInfo {
	var rawPaths []string

	switch runtime.GOOS {
	case "windows":
		var dirs []string
		if t.configDir != "" {
			// Match any installed version folder under toolchains/*/llvm-win-x64/bin
			if matches, err := filepath.Glob(filepath.Join(t.configDir, "toolchains", "*", "llvm-win-x64", "bin")); err == nil {
				dirs = append(dirs, matches...)
			}
		}
		if wd, err := os.Getwd(); err == nil {
			dirs = append(dirs,
				filepath.Join(wd, "toolchains", "mingw64", "bin"),
				filepath.Join(wd, "toolchains", "llvm-mingw", "bin"),
				filepath.Join(wd, "resources", "llvm-win-x64", "bin"),
			)
		}
		dirs = append(dirs,
			`C:\winlibs64\mingw64\bin`,
			`C:\MinGW\bin`,
			`C:\msys64\mingw64\bin`,
			`C:\msys64\ucrt64\bin`,
			`C:\Program Files\LLVM\bin`,
		)

		for _, dir := range dirs {
			for _, exe := range []string{"g++.exe", "clang++.exe"} {
				candidate := filepath.Join(dir, exe)
				if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
					rawPaths = append(rawPaths, candidate)
				}
			}
		}

		if out, err := runHiddenOutput("where", "g++", "gcc", "clang", "clang++"); err == nil {
			for _, line := range strings.Split(out, "\n") {
				if trimmed := strings.TrimSpace(line); trimmed != "" {
					rawPaths = append(rawPaths, trimmed)
				}
			}
		}

	case "linux":
		for _, p := range []string{"/usr/bin/g++", "/usr/bin/clang++", "/usr/local/bin/g++", "/usr/local/bin/clang++"} {
			if info, err := os.Stat(p); err == nil && !info.IsDir() {
				rawPaths = append(rawPaths, p)
			}
		}
		if out, err := runHiddenOutput("which", "g++", "gcc", "clang", "clang++"); err == nil {
			for _, line := range strings.Split(out, "\n") {
				if trimmed := strings.TrimSpace(line); trimmed != "" {
					rawPaths = append(rawPaths, trimmed)
				}
			}
		}

	case "darwin":
		var dirs []string
		if t.configDir != "" {
			if matches, err := filepath.Glob(filepath.Join(t.configDir, "toolchains", "*", "llvm-mac-arm64", "bin")); err == nil {
				dirs = append(dirs, matches...)
			}
		}
		if wd, err := os.Getwd(); err == nil {
			dirs = append(dirs, filepath.Join(wd, "resources", "llvm-mac-arm64", "bin"))
		}
		for _, dir := range dirs {
			candidate := filepath.Join(dir, "clang++")
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
				rawPaths = append(rawPaths, candidate)
			}
		}
		if out, err := runHiddenOutput("which", "g++", "gcc", "clang", "clang++"); err == nil {
			for _, line := range strings.Split(out, "\n") {
				if trimmed := strings.TrimSpace(line); trimmed != "" {
					rawPaths = append(rawPaths, trimmed)
				}
			}
		}
	}

	seen := make(map[string]struct{})
	result := make([]CompilerInfo, 0)

	for _, p := range rawPaths {
		resolved := p
		if runtime.GOOS == "linux" || runtime.GOOS == "darwin" {
			if real, err := filepath.EvalSymlinks(p); err == nil {
				resolved = real
			}
		}

		name := strings.ToLower(filepath.Base(resolved))
		isClang := strings.Contains(name, "clang")
		dir := filepath.Dir(resolved)
		binDir := filepath.ToSlash(dir)

		label := fmt.Sprintf("gcc/g++ (%s)", dir)
		if isClang {
			label = fmt.Sprintf("clang (%s)", dir)
		}

		dedupKey := fmt.Sprintf("%s|%t", strings.ToLower(binDir), isClang)
		if _, exists := seen[dedupKey]; exists {
			continue
		}
		seen[dedupKey] = struct{}{}

		result = append(result, CompilerInfo{
			Label:   label,
			BinDir:  binDir,
			IsClang: isClang,
		})
	}

	return result
}

func (t *Toolchain) GetCompilerPathForLanguage(language string) string {
	cfg := t.GetCompilerConfig()
	targetDir := ""
	isClang := false

	if strings.TrimSpace(cfg.ManualOverride) != "" {
		targetDir = strings.TrimSpace(cfg.ManualOverride)
		isClang = strings.Contains(strings.ToLower(targetDir), "clang")
	} else if cfg.SelectedCompiler != nil && cfg.SelectedCompiler.BinDir != "" {
		targetDir = cfg.SelectedCompiler.BinDir
		isClang = cfg.SelectedCompiler.IsClang
	} else {
		// Auto-select & persist first detected compiler if none saved yet
		detected := t.DetectCppCompilers()
		if len(detected) > 0 {
			first := detected[0]
			targetDir = first.BinDir
			isClang = first.IsClang
			cfg.SelectedCompiler = &first
			_ = t.SaveCompilerConfig(cfg)
		}
	}

	if targetDir == "" {
		return ""
	}

	exe := "g++"
	if language == "c" {
		if isClang {
			exe = "clang"
		} else {
			exe = "gcc"
		}
	} else if isClang {
		exe = "clang++"
	}
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}

	return filepath.ToSlash(filepath.Join(filepath.FromSlash(targetDir), exe))
}

func (t *Toolchain) GetResolvedQueryDriverArg() string {
	cfg := t.GetCompilerConfig()
	targetDir := ""

	if strings.TrimSpace(cfg.ManualOverride) != "" {
		targetDir = strings.TrimSpace(cfg.ManualOverride)
	} else if cfg.SelectedCompiler != nil && cfg.SelectedCompiler.BinDir != "" {
		targetDir = cfg.SelectedCompiler.BinDir
	} else {
		detected := t.DetectCppCompilers()
		if len(detected) > 0 {
			first := detected[0]
			targetDir = first.BinDir
			cfg.SelectedCompiler = &first
			_ = t.SaveCompilerConfig(cfg)
		}
	}

	if targetDir == "" {
		return "--query-driver=**"
	}

	if runtime.GOOS == "windows" && strings.Contains(targetDir, " ") {
		winPath := filepath.FromSlash(targetDir)
		if shortOut, err := runHiddenOutput("cmd.exe", "/c", fmt.Sprintf(`for %%I in ("%s") do @echo %%~sI`, winPath)); err == nil {
			if short := strings.TrimSpace(shortOut); short != "" {
				targetDir = short
			}
		}
	}

	formatted := strings.TrimRight(filepath.ToSlash(targetDir), "/")
	return fmt.Sprintf("--query-driver=%s/*", formatted)
}

// ResolveClangdBinary finds clangd in the selected compiler dir, bundled dirs, or PATH.
func (t *Toolchain) ResolveClangdBinary() string {
	exeName := "clangd"
	if runtime.GOOS == "windows" {
		exeName = "clangd.exe"
	}

	cfg := t.GetCompilerConfig()
	var candidates []string
	if strings.TrimSpace(cfg.ManualOverride) != "" {
		candidates = append(candidates, filepath.Join(filepath.FromSlash(cfg.ManualOverride), exeName))
	}
	if cfg.SelectedCompiler != nil && cfg.SelectedCompiler.BinDir != "" {
		candidates = append(candidates, filepath.Join(filepath.FromSlash(cfg.SelectedCompiler.BinDir), exeName))
	}
	if runtime.GOOS == "windows" {
		if t.configDir != "" {
			if matches, err := filepath.Glob(filepath.Join(t.configDir, "toolchains", "*", "llvm-win-x64", "bin", exeName)); err == nil {
				candidates = append(candidates, matches...)
			}
		}
		if wd, err := os.Getwd(); err == nil {
			candidates = append(candidates,
				filepath.Join(wd, "toolchains", "llvm-mingw", "bin", exeName),
				filepath.Join(wd, "resources", "llvm-win-x64", "bin", exeName),
			)
		}
		candidates = append(candidates, `C:\Program Files\LLVM\bin\clangd.exe`)
	}

	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c
		}
	}
	return "clangd"
}

func (t *Toolchain) GetMacOsSdkPath() string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	t.mu.RLock()
	if t.macOSSDKPath != "" {
		p := t.macOSSDKPath
		t.mu.RUnlock()
		return p
	}
	t.mu.RUnlock()

	out, err := runHiddenOutput("xcrun", "--show-sdk-path")
	if err != nil {
		return ""
	}
	sdk := strings.TrimSpace(out)
	t.mu.Lock()
	t.macOSSDKPath = sdk
	t.mu.Unlock()
	return sdk
}

func (t *Toolchain) ValidateHostToolchain() ToolchainValidation {
	exePath := t.GetCompilerPathForLanguage("cpp")

	switch runtime.GOOS {
	case "darwin":
		if _, err := runHiddenOutput("xcode-select", "-p"); err != nil {
			return ToolchainValidation{
				Success:            false,
				Error:              "Missing Xcode Tools.",
				RemediationCommand: "xcode-select --install",
				IsMacOs:            true,
			}
		}
	case "linux":
		if _, err := runHiddenOutput("which", "g++", "clang++", "gcc", "clang"); err != nil {
			return ToolchainValidation{
				Success:            false,
				Error:              "Missing Toolchain",
				RemediationCommand: "sudo apt install build-essential",
				IsLinux:            true,
			}
		}
	case "windows":
		if exePath == "" {
			return ToolchainValidation{
				Success:            false,
				Error:              "Missing Toolchain.",
				RemediationCommand: "Install MinGW-w64.",
				IsWindows:          true,
			}
		}
	}

	if exePath != "" {
		if info := t.getCompilerVersionAndArch(exePath); info != nil {
			failedGuard := false
			if info.isAppleClang && info.majorVersion > 0 && info.majorVersion < 12 {
				failedGuard = true
			}
			if info.isClang && info.majorVersion > 0 && info.majorVersion < 10 {
				failedGuard = true
			}
			if info.isGcc && info.majorVersion > 0 && info.majorVersion < 8 {
				failedGuard = true
			}
			if runtime.GOOS == "windows" {
				lowerArch := strings.ToLower(info.arch)
				if strings.HasPrefix(lowerArch, "i686") || strings.HasPrefix(lowerArch, "i386") || lowerArch == "mingw32" {
					failedGuard = true
				}
			}

			if failedGuard {
				errMsg := "Outdated compiler."
				remediation := "Upgrade compiler."
				if runtime.GOOS == "windows" {
					errMsg = "Outdated 32-bit compiler."
					remediation = "Please install a 64-bit MinGW-w64 UCRT toolchain."
				}
				return ToolchainValidation{
					Success:            false,
					Error:              errMsg,
					RemediationCommand: remediation,
					Reason:             "outdated_compiler",
					IsWindows:          runtime.GOOS == "windows",
					IsLinux:            runtime.GOOS == "linux",
					IsMacOs:            runtime.GOOS == "darwin",
				}
			}
		}
	}

	return ToolchainValidation{Success: true}
}

func (t *Toolchain) getCompilerVersionAndArch(exePath string) *compilerVersionInfo {
	t.mu.RLock()
	if cached, ok := t.versionCache[exePath]; ok {
		t.mu.RUnlock()
		return cached
	}
	t.mu.RUnlock()

	nativeExe := filepath.FromSlash(exePath)
	versionFull, _ := runHiddenOutput(nativeExe, "--version")

	info := &compilerVersionInfo{}
	if strings.Contains(versionFull, "Apple clang") {
		info.isAppleClang = true
		if m := appleClangVerRe.FindStringSubmatch(versionFull); len(m) == 2 {
			info.majorVersion, _ = strconv.Atoi(m[1])
		}
	} else {
		dumpVer, _ := runHiddenOutput(nativeExe, "-dumpversion")
		if m := leadingIntRe.FindStringSubmatch(strings.TrimSpace(dumpVer)); len(m) == 2 {
			info.majorVersion, _ = strconv.Atoi(m[1])
		}
		if strings.Contains(strings.ToLower(versionFull), "clang") {
			info.isClang = true
		} else {
			info.isGcc = true
		}
	}

	if machineOut, err := runHiddenOutput(nativeExe, "-dumpmachine"); err == nil {
		info.arch = strings.TrimSpace(machineOut)
	}

	t.mu.Lock()
	t.versionCache[exePath] = info
	t.mu.Unlock()
	return info
}

func runHiddenOutput(name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	configureCmd(cmd)
	out, err := cmd.Output()
	return string(out), err
}
