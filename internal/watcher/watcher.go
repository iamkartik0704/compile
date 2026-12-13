package watcher

import (
	iofs "io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/fsnotify/fsnotify"
)

const defaultMaxDepth = 10

var ignoredDirs = map[string]struct{}{
	"node_modules": {},
	".git":         {},
	"dist-wails":   {},
	"dist":         {},
	"out":          {},
	"build":        {},
	"target":       {},
	"__pycache__":  {},
	".venv":        {},
	"venv":         {},
}

// Event matches the exact { event, path } payload React expects on the 'fs-changed' channel.
type Event struct {
	Event string `json:"event"`
	Path  string `json:"path"`
}

type Watcher struct {
	mu      sync.Mutex
	fsw     *fsnotify.Watcher
	wg      sync.WaitGroup
	onEvent func(Event)
}

func New(onEvent func(Event)) *Watcher {
	return &Watcher{onEvent: onEvent}
}

// Watch replaces any active watcher and recursively watches rootPath up to depth 10.
// Passing an empty rootPath stops watching.
func (w *Watcher) Watch(rootPath string) error {
	if err := w.Stop(); err != nil {
		return err
	}
	rootPath = strings.TrimSpace(rootPath)
	if rootPath == "" {
		return nil
	}

	absRoot, err := filepath.Abs(rootPath)
	if err != nil {
		return err
	}

	fsw, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}

	knownDirs := make(map[string]struct{})
	if err := addTree(fsw, absRoot, absRoot, knownDirs); err != nil {
		_ = fsw.Close()
		return err
	}

	w.mu.Lock()
	w.fsw = fsw
	w.wg.Add(1)
	w.mu.Unlock()

	go w.loop(fsw, absRoot, knownDirs)
	return nil
}

// Stop closes the active watcher and waits cleanly for the background goroutine to exit.
func (w *Watcher) Stop() error {
	w.mu.Lock()
	fsw := w.fsw
	w.fsw = nil
	w.mu.Unlock()

	if fsw == nil {
		return nil
	}
	err := fsw.Close()
	w.wg.Wait()
	return err
}

func (w *Watcher) loop(fsw *fsnotify.Watcher, root string, knownDirs map[string]struct{}) {
	defer w.wg.Done()

	for {
		select {
		case ev, ok := <-fsw.Events:
			if !ok {
				return
			}
			w.handleEvent(fsw, root, knownDirs, ev)
		case _, ok := <-fsw.Errors:
			if !ok {
				return
			}
		}
	}
}

func (w *Watcher) handleEvent(fsw *fsnotify.Watcher, root string, knownDirs map[string]struct{}, ev fsnotify.Event) {
	p := filepath.Clean(ev.Name)
	if isIgnoredPath(root, p) {
		return
	}

	if ev.Has(fsnotify.Create) {
		info, err := os.Stat(p)
		if err != nil {
			return
		}
		if info.IsDir() {
			_ = addTree(fsw, root, p, knownDirs)
			w.emit(Event{Event: "addDir", Path: p})
		} else {
			w.emit(Event{Event: "add", Path: p})
		}
		return
	}

	if ev.Has(fsnotify.Remove) || ev.Has(fsnotify.Rename) {
		if _, wasDir := knownDirs[p]; wasDir {
			delete(knownDirs, p)
			_ = fsw.Remove(p)
			w.emit(Event{Event: "unlinkDir", Path: p})
		} else {
			w.emit(Event{Event: "unlink", Path: p})
		}
	}
}

func (w *Watcher) emit(ev Event) {
	if w.onEvent != nil {
		w.onEvent(ev)
	}
}

func addTree(fsw *fsnotify.Watcher, root, startDir string, knownDirs map[string]struct{}) error {
	return filepath.WalkDir(startDir, func(path string, d iofs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		if path != root {
			if isIgnoredName(d.Name()) || relDepth(root, path) > defaultMaxDepth {
				return filepath.SkipDir
			}
		}
		if _, exists := knownDirs[path]; !exists {
			if err := fsw.Add(path); err == nil {
				knownDirs[path] = struct{}{}
			}
		}
		return nil
	})
}

func isIgnoredName(name string) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	_, skip := ignoredDirs[name]
	return skip
}

func isIgnoredPath(root, fullPath string) bool {
	rel, err := filepath.Rel(root, fullPath)
	if err != nil || rel == "." {
		return false
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) > defaultMaxDepth {
		return true
	}
	for _, part := range parts {
		if isIgnoredName(part) {
			return true
		}
	}
	return false
}

func relDepth(root, fullPath string) int {
	rel, err := filepath.Rel(root, fullPath)
	if err != nil || rel == "." {
		return 0
	}
	return len(strings.Split(filepath.ToSlash(rel), "/"))
}
