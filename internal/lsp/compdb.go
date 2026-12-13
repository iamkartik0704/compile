package lsp

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type CompilationDBResult struct {
	Success           bool   `json:"success"`
	Changed           bool   `json:"changed,omitempty"`
	Ignored           bool   `json:"ignored,omitempty"`
	ExternallyManaged bool   `json:"externallyManaged,omitempty"`
	Error             string `json:"error,omitempty"`
}

type compileCommandEntry struct {
	Directory string `json:"directory"`
	Command   string `json:"command"`
	File      string `json:"file"`
}

func (t *Toolchain) EnsureCompilationDB(filePath, workspaceRoot string) CompilationDBResult {
	filePath = strings.TrimSpace(filePath)
	workspaceRoot = strings.TrimSpace(workspaceRoot)
	if filePath == "" || workspaceRoot == "" {
		return CompilationDBResult{Success: false, Error: "Missing arguments"}
	}

	ext := strings.ToLower(filepath.Ext(filePath))
	language := ""
	isHeader := false

	switch ext {
	case ".c":
		language = "c"
	case ".cpp", ".cc", ".cxx", ".c++":
		language = "cpp"
	case ".h", ".hpp", ".hxx", ".hh", ".inl", ".ipp":
		// .h intentionally treated as C++ so mixed C/C++ headers parse cleanly;
		// clangd automatically downgrades to C mode when included from a .c TU.
		language = "cpp"
		isHeader = true
	default:
		return CompilationDBResult{Success: true, Ignored: true}
	}

	t.compDBMu.Lock()
	defer t.compDBMu.Unlock()

	dbPath := filepath.Join(workspaceRoot, "compile_commands.json")
	if !t.isDBOwnedByUs(workspaceRoot, dbPath) {
		return CompilationDBResult{Success: true, ExternallyManaged: true}
	}

	compilerPath := t.GetCompilerPathForLanguage(language)
	if compilerPath == "" {
		return CompilationDBResult{Success: false, Error: "No compiler detected"}
	}

	var db []compileCommandEntry
	if raw, err := os.ReadFile(dbPath); err == nil {
		if json.Unmarshal(raw, &db) != nil {
			db = nil
		}
	}

	formattedFilePath := filepath.ToSlash(filePath)
	formattedWorkspaceRoot := filepath.ToSlash(workspaceRoot)

	var langFlag, stdFlag string
	if language == "cpp" {
		if isHeader {
			langFlag = "-xc++-header"
		} else {
			langFlag = "-xc++"
		}
		stdFlag = "-std=c++17"
	} else {
		if isHeader {
			langFlag = "-xc-header"
		} else {
			langFlag = "-xc"
		}
		stdFlag = "-std=c11"
	}

	flags := langFlag + " " + stdFlag
	cpLower := strings.ToLower(compilerPath)
	looksLikeMinGW := strings.Contains(cpLower, "mingw") ||
		strings.Contains(cpLower, "msys") ||
		strings.Contains(cpLower, "/w64/") ||
		strings.Contains(cpLower, "/x86_64-w64-") ||
		strings.Contains(cpLower, "/i686-w64-")

	if looksLikeMinGW {
		flags += " --target=x86_64-w64-mingw32"
		flags += " -D__MSVCRT__=1 -D__MINGW32__=1 -D__MINGW64__=1"
		flags += " -D_WIN32=1 -D__GNUC__=13"
	} else if runtime.GOOS == "windows" && strings.Contains(cpLower, "clang") {
		flags += " --target=x86_64-pc-windows-msvc"
	} else if runtime.GOOS == "darwin" {
		if sdkPath := t.GetMacOsSdkPath(); sdkPath != "" {
			flags += fmt.Sprintf(` -isysroot "%s"`, sdkPath)
		}
	}

	flags += fmt.Sprintf(` -I"%s"`, formattedWorkspaceRoot)
	fileDir := filepath.ToSlash(filepath.Dir(filePath))
	if fileDir != "" && fileDir != formattedWorkspaceRoot {
		flags += fmt.Sprintf(` -I"%s"`, fileDir)
	}

	command := fmt.Sprintf(`"%s" %s -c "%s"`, compilerPath, flags, formattedFilePath)
	newEntry := compileCommandEntry{
		Directory: formattedWorkspaceRoot,
		Command:   command,
		File:      formattedFilePath,
	}

	changed := false
	foundIdx := -1
	for i := range db {
		if db[i].File == formattedFilePath {
			foundIdx = i
			break
		}
	}

	if foundIdx >= 0 {
		if db[foundIdx].Command != command {
			db[foundIdx] = newEntry
			changed = true
		}
	} else {
		db = append(db, newEntry)
		changed = true
	}

	if changed {
		if err := atomicWriteJSON(dbPath, db); err != nil {
			return CompilationDBResult{Success: false, Error: err.Error()}
		}
		t.markDBAsOwned(workspaceRoot)
	}

	return CompilationDBResult{Success: true, Changed: changed}
}

func (t *Toolchain) ownerFilePath(workspaceRoot string) string {
	sum := md5.Sum([]byte(workspaceRoot))
	hash := hex.EncodeToString(sum[:])
	dir := filepath.Join(t.configDir, "compilation-dbs")
	_ = os.MkdirAll(dir, 0o700)
	return filepath.Join(dir, hash+"-owner.json")
}

func (t *Toolchain) isDBOwnedByUs(workspaceRoot, dbPath string) bool {
	ownerPath := t.ownerFilePath(workspaceRoot)
	if raw, err := os.ReadFile(ownerPath); err == nil {
		var meta struct {
			Owned bool `json:"owned"`
		}
		if json.Unmarshal(raw, &meta) == nil && meta.Owned {
			return true
		}
	}
	_, err := os.Stat(dbPath)
	return os.IsNotExist(err)
}

func (t *Toolchain) markDBAsOwned(workspaceRoot string) {
	ownerPath := t.ownerFilePath(workspaceRoot)
	raw, _ := json.Marshal(struct {
		Owned     bool  `json:"owned"`
		Timestamp int64 `json:"timestamp"`
	}{
		Owned:     true,
		Timestamp: time.Now().UnixMilli(),
	})
	_ = os.WriteFile(ownerPath, raw, 0o600)
}

func atomicWriteJSON(filePath string, data any) error {
	raw, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	tmpPath := fmt.Sprintf("%s.tmp.%d", filePath, time.Now().UnixNano())
	if err := os.WriteFile(tmpPath, raw, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, filePath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}
