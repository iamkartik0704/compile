package fs

import (
	"archive/tar" // needed for ExportTar workspace archiving
	"encoding/json"
	"errors"
	"io"
	iofs "io/fs"
	"net/http"
	"os"
	"path/filepath" // [M4 ADDED] OS-aware path cleaning, Abs(), Rel(), and ToSlash() for Windows
	"strings"
	"sync" // [M4 ADDED] provides sync.RWMutex for thread-safe live workspace switching
)

const maxWriteBytes = 10 << 20 // 10 MB as we are using left shift bitwise operator ie. 10*2^20

// sentinel error when workspace exceeds the sandbox archive cap
var ErrArchiveTooLarge = errors.New("workspace exceeds maximum archive size")

// >>> [M4 ADDED] sentinel errors so Wails services and HTTP handlers can check exact failure reasons
var (
	ErrNoWorkspace  = errors.New("no workspace open")
	ErrFileTooLarge = errors.New("file too large")
)
// <<< [END M4 ADDED]

var ignoredDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
	"dist":         true,
	"dist-wails":   true, // [M4 ADDED] skip Wails production frontend bundle during walk & archive
	"build":        true, // [ADDED] skip common build/cache folders during walk & archive
	"target":       true, // [ADDED]
	"__pycache__":  true, // [ADDED]   we havent added heavy compilors as they would beforehand exceed the cap
}
// this refers to the folders which we need to ignore

type Handler struct {
	mu   sync.RWMutex // [M4 ADDED] RLock for concurrent reads/writes inside root; Lock only when swapping/closing root
	dir  string       // [M4 ADDED] stores absolute path of active workspace so we can convert abs paths -> relative
	root *os.Root
}

type TreeEntry struct {
	Path  string `json:"path"`
	IsDir bool   `json:"isDir"`
}
// this is the project tree structure

// this has been used as a struct so the HTTP handlers can share it cleanly without global variable

// [M4 MODIFIED] allows starting with an empty workspaceDir ("") for Wails startup before the user picks a folder
func NewHandler(workspaceDir string) (*Handler, error) {
	// TODO: call os.OpenRoot(workspaceDir) and return &Handler{root: r}, nil
	h := &Handler{}
	if strings.TrimSpace(workspaceDir) != "" {
		if err := h.SetWorkspace(workspaceDir); err != nil {
			return nil, err // returns no handler
		}
	}
	return h, nil
}

// >>> [M4 ADDED] WorkspaceDir returns the active workspace's absolute path safely under a read lock.
func (h *Handler) WorkspaceDir() string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.dir
}

// SetWorkspace atomically swaps the jailed os.Root to a new folder when the user clicks "Open Folder".
func (h *Handler) SetWorkspace(workspaceDir string) error {
	// Convert to a clean absolute path (e.g. C:\dev\proj) before opening os.Root.
	absDir, err := filepath.Abs(strings.TrimSpace(workspaceDir))
	if err != nil {
		return err
	}
	// Open the new root BEFORE locking so slow disk I/O doesn't block existing readers.
	r, err := os.OpenRoot(absDir)
	if err != nil {
		return err
	}

	// Exclusive write lock: waits for active Tree/ReadFile/ExportTar calls to finish, then swaps pointers.
	h.mu.Lock()
	old := h.root
	h.root = r
	h.dir = absDir
	h.mu.Unlock()

	// Close the previous os.Root handle AFTER unlocking so we don't leak OS file descriptors.
	if old != nil {
		_ = old.Close()
	}
	return nil
}
// <<< [END M4 ADDED]

// here close is the method name which takes no args and return an error
// [M4 MODIFIED] acquires write lock and guards against nil root (if app closes before any folder is opened)
func (h *Handler) Close() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.root == nil {
		return nil
	}
	err := h.root.Close()
	h.root = nil
	h.dir = ""
	return err
}

// >>> [M4 ADDED] resolveRel normalizes either a relative path ("src/app.py") or an absolute path
// inside the active workspace ("C:\proj\src\app.py") into a clean relative path for os.Root.
// IMPORTANT: Caller MUST already hold h.mu.RLock() (because this reads h.root and h.dir).
func (h *Handler) resolveRel(raw string) (string, error) {
	if h.root == nil {
		return "", ErrNoWorkspace
	}
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", errors.New("missing path")
	}

	// If React sent an absolute path (like Electron's old IPC did), compute its path relative to h.dir.
	if filepath.IsAbs(p) {
		rel, err := filepath.Rel(h.dir, p)
		// Reject if Rel fails or climbs out with ".." (or resolves to a different Windows drive letter).
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			return "", errors.New("path escapes workspace")
		}
		p = rel
	}

	// filepath.Clean resolves "." and ".." segments using OS separators (\ on Windows, / on Linux).
	cleaned := filepath.Clean(p)
	if cleaned == ".." ||
		strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) ||
		strings.HasPrefix(cleaned, string(filepath.Separator)) ||
		strings.HasPrefix(cleaned, "/") ||
		filepath.IsAbs(cleaned) {
		return "", errors.New("invalid path")
	}
	return cleaned, nil
}
// <<< [END M4 ADDED]

// >>> [ADDED] ExportTar streams jailed regular workspace files into a tar archive
// so internal/sandbox can hydrate multi-file projects into Docker without breaking os.Root.
// [M4 MODIFIED] added h.mu.RLock() and nil-root check so switching workspaces cannot race an active tar stream
func (h *Handler) ExportTar(w io.Writer, maxBytes int64) error {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.root == nil {
		return ErrNoWorkspace
	}

	tw := tar.NewWriter(w)
	var totalBytes int64

	err := iofs.WalkDir(h.root.FS(), ".", func(path string, d iofs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == "." {
			return nil
		}
		if d.IsDir() {
			if ignoredDirs[d.Name()] {
				return iofs.SkipDir
			}
			return tw.WriteHeader(&tar.Header{
				Name:     path + "/",
				Typeflag: tar.TypeDir,
				Mode:     0o755,
				Uid:      1000,
				Gid:      1000,
			})
		}

		// Skip symlinks, sockets, and special files to prevent symlink escapes.
		if !d.Type().IsRegular() {
			return nil
		}

		info, err := d.Info()
		if err != nil {
			return err
		}
		// we are also preventing a heavy file to enter the RAM
		if maxBytes > 0 && totalBytes+info.Size() > maxBytes {
			return ErrArchiveTooLarge
		}

		data, err := h.root.ReadFile(path)
		if err != nil {
			return err
		}
		totalBytes += int64(len(data))
		if maxBytes > 0 && totalBytes > maxBytes {
			return ErrArchiveTooLarge
		}

		hdr := &tar.Header{
			Name:     path,
			Typeflag: tar.TypeReg,
			Mode:     0o644,
			Size:     int64(len(data)),
			Uid:      1000,
			Gid:      1000,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		_, err = tw.Write(data)
		return err
	})
	if err != nil {
		_ = tw.Close()
		return err
	}
	return tw.Close()
}
// <<< [END ADDED]

// >>> [M4 ADDED] Pure domain methods (used directly by Wails services AND reused by HTTP handlers below)

// iofs is presumably an alias for Go's io/fs package.
// WalkDir() traverses a filesystem tree recursively.
// fs.FS interface representing the filesystem rooted at that directory.
// iofs.SkipDir - Don't enter this directory or traverse any of its children.
func (h *Handler) Tree() ([]TreeEntry, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.root == nil {
		return nil, ErrNoWorkspace
	}

	entries := make([]TreeEntry, 0)
	err := iofs.WalkDir(h.root.FS(), ".", func(path string, d iofs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == "." {
			return nil
		}
		if d.IsDir() && ignoredDirs[d.Name()] {
			return iofs.SkipDir
		}
		entries = append(entries, TreeEntry{
			Path:  path,
			IsDir: d.IsDir(),
		})
		return nil
	})
	return entries, err
}

// ReadDir lists immediate children of a single directory (non-recursive) for lazy-loading folders in the UI.
func (h *Handler) ReadDir(relPath string) ([]TreeEntry, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.root == nil {
		return nil, ErrNoWorkspace
	}

	target := "."
	if strings.TrimSpace(relPath) != "" {
		rel, err := h.resolveRel(relPath)
		if err != nil {
			return nil, err
		}
		// io/fs.FS strictly requires forward slashes "/" even on Windows!
		target = filepath.ToSlash(rel)
	}

	dirEntries, err := iofs.ReadDir(h.root.FS(), target)
	if err != nil {
		return nil, err
	}

	out := make([]TreeEntry, 0, len(dirEntries))
	for _, d := range dirEntries {
		if d.IsDir() && ignoredDirs[d.Name()] {
			continue
		}
		entryPath := d.Name()
		if target != "." {
			entryPath = target + "/" + d.Name()
		}
		out = append(out, TreeEntry{
			Path:  entryPath,
			IsDir: d.IsDir(),
		})
	}
	return out, nil
}

// ReadFile reads a jailed file's raw bytes from os.Root.
func (h *Handler) ReadFile(relPath string) ([]byte, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	rel, err := h.resolveRel(relPath)
	if err != nil {
		return nil, err
	}
	if rel == "." {
		return nil, errors.New("invalid file path")
	}
	return h.root.ReadFile(rel)
}

// WriteFile writes raw bytes to a jailed file, creating parent folders if needed and enforcing maxWriteBytes.
func (h *Handler) WriteFile(relPath string, data []byte) error {
	if int64(len(data)) > maxWriteBytes {
		return ErrFileTooLarge
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	rel, err := h.resolveRel(relPath)
	if err != nil {
		return err
	}
	if rel == "." {
		return errors.New("invalid file path")
	}
	// If saving "src/newfolder/file.go", ensure "src/newfolder" exists inside the jail first.
	if parent := filepath.Dir(rel); parent != "." {
		if err := h.root.MkdirAll(parent, 0o755); err != nil {
			return err
		}
	}
	return h.root.WriteFile(rel, data, 0o644)
}

// CreateDir creates a directory (and any missing parents) strictly inside the workspace jail.
func (h *Handler) CreateDir(relPath string) error {
	h.mu.RLock()
	defer h.mu.RUnlock()
	rel, err := h.resolveRel(relPath)
	if err != nil {
		return err
	}
	if rel == "." {
		return errors.New("invalid folder path")
	}
	return h.root.MkdirAll(rel, 0o755)
}

// Rename moves or renames a file/folder inside the workspace jail (both endpoints are verified by os.Root).
func (h *Handler) Rename(oldPath, newPath string) error {
	h.mu.RLock()
	defer h.mu.RUnlock()
	oldRel, err := h.resolveRel(oldPath)
	if err != nil || oldRel == "." {
		return errors.New("invalid source path")
	}
	newRel, err := h.resolveRel(newPath)
	if err != nil || newRel == "." {
		return errors.New("invalid destination path")
	}
	return h.root.Rename(oldRel, newRel)
}

// Delete removes a file or folder recursively inside the workspace jail (never allows deleting ".").
func (h *Handler) Delete(relPath string) error {
	h.mu.RLock()
	defer h.mu.RUnlock()
	rel, err := h.resolveRel(relPath)
	if err != nil || rel == "." {
		return errors.New("invalid path")
	}
	return h.root.RemoveAll(rel)
}
// <<< [END M4 ADDED]

// --- HTTP Handlers (thin wrappers kept so cmd/sidecar continues working) ---

// - HandleTree() tells the frontend which files exist. (file structure)
// - HandleReadFile() gives the frontend the contents of a selected file (file path)

// GET /fs/tree
// [M4 MODIFIED] now delegates directly to h.Tree() instead of duplicating WalkDir logic
func (h *Handler) HandleTree(w http.ResponseWriter, r *http.Request) {
	entries, err := h.Tree()
	if err != nil {
		http.Error(w, "failed to list workspace", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(entries)
}

// GET /fs/file?path=relative/path
// [M4 MODIFIED] delegates to h.ReadFile()
func (h *Handler) HandleReadFile(w http.ResponseWriter, r *http.Request) {
	relPath := strings.TrimSpace(r.URL.Query().Get("path"))
	if relPath == "" {
		http.Error(w, "missing path query parameter", http.StatusBadRequest)
		return
	}

	data, err := h.ReadFile(relPath)
	if err != nil {
		writeFSError(w, err)
		return
	}

	w.Header().Set("Content-Type", "application/octet-stream")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// PUT /fs/file?path=relative/path
// [M4 MODIFIED] delegates to h.WriteFile()
func (h *Handler) HandleWriteFile(w http.ResponseWriter, r *http.Request) {
	relPath := strings.TrimSpace(r.URL.Query().Get("path"))
	if relPath == "" {
		http.Error(w, "missing path query parameter", http.StatusBadRequest)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxWriteBytes)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, "file too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "failed to read request body", http.StatusBadRequest)
		return
	}

	if err := h.WriteFile(relPath, data); err != nil {
		writeFSError(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func writeFSError(w http.ResponseWriter, err error) {
	// [M4 ADDED] map pure-domain size limit error to 413 Request Entity Too Large
	if errors.Is(err, ErrFileTooLarge) {
		http.Error(w, "file too large", http.StatusRequestEntityTooLarge)
		return
	}
	if errors.Is(err, os.ErrNotExist) {
		http.Error(w, "file not found", http.StatusNotFound)
		return
	}
	if errors.Is(err, os.ErrPermission) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	// os.Root returns an error when a path escapes the root (e.g. "../" or symlink escape).
	http.Error(w, "invalid path", http.StatusBadRequest)
}
