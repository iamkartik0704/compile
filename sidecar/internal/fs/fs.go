package fs
import (
	"net/http"
	"os"
	"archive/tar"            // needed for ExportTar workspace archiving
	"errors"
	"io"
	"encoding/json"
	"strings"
	iofs "io/fs"
)
const maxWriteBytes = 10 << 20  // 10 MB as we are using left shift bitwise operator ie. 10*2^20

// sentinel error when workspace exceeds the sandbox archive cap
var ErrArchiveTooLarge = errors.New("workspace exceeds maximum archive size")

var ignoredDirs = map[string]bool{
		".git" :	 true,
		"node_modules" : true,
		"dist" :	 true,
		"build":  	 true, // [ADDED] skip common build/cache folders during walk & archive
		"target":        true, // [ADDED]
		"__pycache__":   true, // [ADDED]   we havent added heavy compilors as they would beforehand exceed the cap
	}
// this refers to the folders which we need to ignore

type Handler struct{
	root *os.Root
}

type TreeEntry struct{
	Path string `json:"path"`
	IsDir bool `json:"isDir"`
}
// this is the project tree structure 


// this has been used as a struct so the HTTP handlers can share it cleanly without global variable

func NewHandler(workspaceDir string)(*Handler ,error){
	// TODO: call os.OpenRoot(workspaceDir) and return &Handler{root: r}, nil
	r, err := os.OpenRoot(workspaceDir)
	if err !=nil{
		return nil,err        // returns no handler
	}
	return &Handler{root:r} ,nil
}

func (h *Handler) Close() error{
	return h.root.Close()
}

// >>> [ADDED] ExportTar streams jailed regular workspace files into a tar archive
// so internal/sandbox can hydrate multi-file projects into Docker without breaking os.Root.
func (h *Handler) ExportTar(w io.Writer, maxBytes int64) error {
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

// here close is the method name which takes no args and return an error


// GET /fs/tree
//iofs is presumably an alias for Go's io/fs package.
//WalkDir() traverses a filesystem tree recursively.
// fs.FS interface representing the filesystem rooted at that directory.
// iofs.SkipDir - Don't enter this directory or traverse any of its children.

// GET /fs/tree
func (h *Handler) HandleTree(w http.ResponseWriter, r *http.Request) {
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
	if err != nil {
		http.Error(w, "failed to list workspace", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(entries)
}


// - HandleTree() tells the frontend which files exist. (file structure)
// - HandleReadFile() gives the frontend the contents of a selected file (file path)



// GET /fs/file?path=relative/path
func (h *Handler) HandleReadFile(w http.ResponseWriter, r *http.Request) {
	relPath := strings.TrimSpace(r.URL.Query().Get("path"))
	if relPath == "" {
		http.Error(w, "missing path query parameter", http.StatusBadRequest)
		return
	}

	data, err := h.root.ReadFile(relPath)
	if err != nil {
		writeFSError(w, err)
		return
	}

	w.Header().Set("Content-Type", "application/octet-stream")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}




// PUT /fs/file?path=relative/path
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

	if err := h.root.WriteFile(relPath, data, 0o644); err != nil {
		writeFSError(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func writeFSError(w http.ResponseWriter, err error) {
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
