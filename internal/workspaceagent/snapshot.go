package workspaceagent

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"compile-sidecar/internal/process"
)

const (
	maxPaths       = 16000
	maxPathList    = 4 << 20
	maxSourceBytes = 128 << 20
	maxSourceFile  = 16 << 20
	maxTextFile    = 256 << 10
)

var errNonRegular = errors.New("symbolic links and special files are outside the task snapshot")

type sourceFile struct {
	content []byte
	mode    fs.FileMode
}

type snapshot struct {
	files map[string]sourceFile
	paths []string
}

func capture(ctx context.Context, dir string) (snapshot, error) {
	return captureFiles(ctx, dir, maxSourceBytes)
}

func captureFiles(ctx context.Context, dir string, sizeLimit int64) (snapshot, error) {
	// Only the explicitly open checkout is in scope, including in linked worktrees.
	prefix, err := process.BackgroundCommand(ctx, "git", "-C", dir, "rev-parse", "--show-prefix").Output()
	if err != nil || len(bytes.TrimSpace(prefix)) != 0 {
		return snapshot{}, errors.New("open the root of a Git worktree to run a workspace task")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return snapshot{}, err
	}
	defer root.Close()

	cmd := process.BackgroundCommand(ctx, "git", "-C", dir, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return snapshot{}, err
	}
	if err := cmd.Start(); err != nil {
		return snapshot{}, err
	}
	raw, readErr := io.ReadAll(io.LimitReader(pipe, maxPathList+1))
	if readErr != nil || len(raw) > maxPathList {
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	if len(raw) > maxPathList {
		return snapshot{}, errors.New("the Git file list exceeds 4 MiB")
	}
	if readErr != nil || waitErr != nil {
		return snapshot{}, errors.New("could not list worktree files")
	}

	s := snapshot{files: make(map[string]sourceFile)}
	remaining := sizeLimit
	listed := 0
	for entry := range bytes.SplitSeq(raw, []byte{0}) {
		if err := ctx.Err(); err != nil {
			return snapshot{}, err
		}
		name := string(entry)
		if name == "" {
			continue
		}
		listed++
		if listed > maxPaths {
			return snapshot{}, errors.New("the worktree has more than 16,000 Git-visible paths")
		}
		if _, exists := s.files[name]; exists || !permittedPath(name) {
			continue
		}
		file, err := readRegular(root, name, min(remaining, maxSourceFile))
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errNonRegular) {
			continue
		}
		if err != nil {
			return snapshot{}, fmt.Errorf("capture %q: %w", name, err)
		}
		s.files[name] = file
		s.paths = append(s.paths, name)
		remaining -= int64(len(file.content))
	}
	slices.Sort(s.paths)
	return s, nil
}

func permittedPath(name string) bool {
	if name == "." || len(name) > 512 || !fs.ValidPath(name) ||
		strings.ContainsAny(name, "\\:<>|*?\"") || strings.ContainsFunc(name, unicode.IsControl) {
		return false
	}
	if _, err := filepath.Localize(name); err != nil {
		return false
	}
	for part := range strings.SplitSeq(strings.ToLower(name), "/") {
		if strings.TrimRight(part, ". ") != part {
			return false
		}
		switch part {
		case ".git", "node_modules", ".venv", "__pycache__", ".ssh", ".aws", ".gnupg",
			".npmrc", ".pypirc", ".netrc", ".env", ".envrc", "credentials.json", "secrets.json",
			"id_rsa", "id_ed25519", "id_ecdsa":
			return false
		}
		if strings.HasPrefix(part, ".env.") {
			return false
		}
		switch path.Ext(part) {
		case ".pem", ".key", ".p12", ".pfx", ".jks", ".kdbx":
			return false
		}
	}
	return true
}

// inspectPath rejects links at every level. Root still jails the operation if
// a path changes after inspection.
func inspectPath(root *os.Root, name string) (fs.FileInfo, error) {
	parts := strings.Split(name, "/")
	for i := range parts[:len(parts)-1] {
		info, err := root.Lstat(strings.Join(parts[:i+1], "/"))
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, errNonRegular
		}
	}
	return root.Lstat(name)
}

func readRegular(root *os.Root, name string, limit int64) (sourceFile, error) {
	info, err := inspectPath(root, name)
	if err != nil {
		return sourceFile{}, err
	}
	if !info.Mode().IsRegular() {
		return sourceFile{}, errNonRegular
	}
	if info.Size() > limit {
		return sourceFile{}, errors.New("file exceeds the remaining snapshot size limit")
	}
	file, err := root.Open(name)
	if err != nil {
		return sourceFile{}, err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil {
		return sourceFile{}, err
	}
	if !os.SameFile(info, opened) {
		return sourceFile{}, errors.New("file changed while opening")
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return sourceFile{}, err
	}
	if int64(len(data)) > limit {
		return sourceFile{}, errors.New("file exceeds the remaining snapshot size limit")
	}
	return sourceFile{content: data, mode: info.Mode().Perm()}, nil
}

func textFile(data []byte) bool {
	return len(data) <= maxTextFile && utf8.Valid(data) && !bytes.ContainsRune(data, 0)
}

func (s snapshot) archive(ctx context.Context, out io.Writer, edits map[string]Edit) error {
	tw := tar.NewWriter(out)
	dirs := make(map[string]bool)
	write := func(name string, data []byte, mode int64) error {
		var parents []string
		for parent := path.Dir(name); parent != "." && !dirs[parent]; parent = path.Dir(parent) {
			parents = append(parents, parent)
		}
		for i := len(parents) - 1; i >= 0; i-- {
			parent := parents[i]
			if err := tw.WriteHeader(&tar.Header{Name: parent + "/", Typeflag: tar.TypeDir, Mode: 0o755}); err != nil {
				return err
			}
			dirs[parent] = true
		}
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: int64(len(data))}); err != nil {
			return err
		}
		_, err := tw.Write(data)
		return err
	}
	for _, name := range s.paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		file := s.files[name]
		if edit, ok := edits[name]; ok {
			file.content = []byte(edit.After)
		}
		if err := write(name, file.content, 0o644|int64(file.mode&0o111)); err != nil {
			return err
		}
	}
	for _, edit := range sortedEdits(edits) {
		if edit.New {
			if err := write(edit.Path, []byte(edit.After), 0o644); err != nil {
				return err
			}
		}
	}
	return tw.Close()
}
