package tools

import (
	"context"
	"fmt"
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
	mu       sync.Mutex
	server   *http.Server
	listener net.Listener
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

	var ln net.Listener
	port := 3000
	for p := 3000; p < 3100; p++ {
		l, listenErr := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p))
		if listenErr == nil {
			ln = l
			port = p
			break
		}
	}
	if ln == nil {
		return LiveServerResult{Success: false, Error: "No available port found in range 3000-3099"}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		ls.serveFile(absRoot, w, r)
	})

	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	ls.server = srv
	ls.listener = ln

	go func() {
		_ = srv.Serve(ln)
	}()

	cleanOpen := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(openPath)), "/")
	baseURL := fmt.Sprintf("http://localhost:%d", port)
	targetURL := fmt.Sprintf("%s/%s", baseURL, cleanOpen)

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
	ls.server = nil
	ls.listener = nil
	ls.mu.Unlock()

	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}
	return StopResult{Success: true}
}

func (ls *LiveServer) serveFile(absRoot string, w http.ResponseWriter, r *http.Request) {
	reqPath := r.URL.Path
	if unescaped, err := url.PathUnescape(reqPath); err == nil {
		reqPath = unescaped
	}
	if reqPath == "" || strings.HasSuffix(reqPath, "/") {
		reqPath += "index.html"
	}

	cleanedRel := filepath.Clean(strings.TrimPrefix(filepath.FromSlash(reqPath), string(filepath.Separator)))
	targetPath := filepath.Join(absRoot, cleanedRel)

	// Strict directory traversal containment
	rel, err := filepath.Rel(absRoot, targetPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}

	info, err := os.Stat(targetPath)
	if err != nil {
		http.Error(w, "Not Found", http.StatusNotFound)
		return
	}
	if info.IsDir() {
		targetPath = filepath.Join(targetPath, "index.html")
		if _, err := os.Stat(targetPath); err != nil {
			http.Error(w, "Not Found", http.StatusNotFound)
			return
		}
	}

	data, err := os.ReadFile(targetPath)
	if err != nil {
		http.Error(w, "Server Error", http.StatusInternalServerError)
		return
	}

	contentType := detectMimeType(targetPath)
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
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
