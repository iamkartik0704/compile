package tools

import (
	"context"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type LiveServerResult struct {
	Success bool   `json:"success"`
	URL     string `json:"url,omitempty"`
	BaseURL string `json:"baseUrl,omitempty"`
	Error   string `json:"error,omitempty"`
}

type StopResult struct {
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`
}

type LiveServer struct {
	mu     sync.Mutex
	server *http.Server
	root   *os.Root
}

func NewLiveServer() *LiveServer {
	return &LiveServer{}
}

func (ls *LiveServer) Start(rootPath, openPath string, openExternal func(string)) LiveServerResult {
	rootPath = strings.TrimSpace(rootPath)
	if rootPath == "" {
		return LiveServerResult{Success: false, Error: "Root path is required"}
	}
	absRoot, err := filepath.Abs(rootPath)
	if err != nil {
		return LiveServerResult{Success: false, Error: err.Error()}
	}

	ls.mu.Lock()
	defer ls.mu.Unlock()

	if ls.server != nil {
		return LiveServerResult{Success: false, Error: "Server already running for this window"}
	}

	root, err := os.OpenRoot(absRoot)
	if err != nil {
		return LiveServerResult{Success: false, Error: err.Error()}
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		_ = root.Close()
		return LiveServerResult{Success: false, Error: err.Error()}
	}

	host := ln.Addr().String()
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Host != host {
				http.Error(w, "Invalid preview host", http.StatusForbidden)
				return
			}
			if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "none" && site != "same-origin" {
				http.Error(w, "Cross-origin preview request", http.StatusForbidden)
				return
			}
			servePreviewFile(root, w, r)
		}),
		ReadHeaderTimeout: 10 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       30 * time.Second,
	}

	ls.server = srv
	ls.root = root

	go func() {
		_ = srv.Serve(ln)
	}()

	cleanOpen := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(openPath)), "/")
	baseURL := "http://" + host
	targetURL := (&url.URL{Scheme: "http", Host: host, Path: "/" + cleanOpen}).String()

	if openExternal != nil {
		openExternal(targetURL)
	}

	return LiveServerResult{
		Success: true,
		URL:     targetURL,
		BaseURL: baseURL,
	}
}

func (ls *LiveServer) Stop() StopResult {
	ls.mu.Lock()
	srv := ls.server
	root := ls.root
	ls.server = nil
	ls.root = nil
	ls.mu.Unlock()

	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil {
			_ = srv.Close()
		}
		_ = root.Close()
	}
	return StopResult{Success: true}
}

func servePreviewFile(root *os.Root, w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	rel := strings.TrimPrefix(r.URL.Path, "/")
	if rel == "" || strings.HasSuffix(rel, "/") {
		rel += "index.html"
	}
	for _, segment := range strings.Split(rel, "/") {
		if strings.HasPrefix(segment, ".") || strings.ContainsAny(segment, `\:`) {
			http.NotFound(w, r)
			return
		}
	}

	// Reject links at every component, including links to hidden files inside the root.
	parts := strings.Split(rel, "/")
	for i := range parts {
		info, err := root.Lstat(filepath.FromSlash(strings.Join(parts[:i+1], "/")))
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			http.NotFound(w, r)
			return
		}
		if i == len(parts)-1 && info.IsDir() {
			http.Redirect(w, r, r.URL.EscapedPath()+"/", http.StatusTemporaryRedirect)
			return
		}
	}
	name := filepath.FromSlash(rel)
	info, err := root.Stat(name)
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	f, err := root.Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}

	w.Header().Set("Content-Type", detectMimeType(rel))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	http.ServeContent(w, r, rel, info.ModTime(), f)
}

func detectMimeType(filePath string) string {
	switch strings.ToLower(filepath.Ext(filePath)) {
	case ".html", ".htm":
		return "text/html; charset=utf-8"
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".json":
		return "application/json; charset=utf-8"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".svg":
		return "image/svg+xml"
	case ".ico":
		return "image/x-icon"
	case ".wasm":
		return "application/wasm"
	default:
		if mt := mime.TypeByExtension(filepath.Ext(filePath)); mt != "" {
			return mt
		}
		return "application/octet-stream"
	}
}
