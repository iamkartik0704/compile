package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"compile-sidecar/internal/fs"
	"compile-sidecar/internal/sandbox" // [ADDED] Milestone 3 Docker sandbox package
)

func main() {
	// Always log to stderr so stdout stays strictly reserved for the {"port":N} handshake.
	logger := log.New(os.Stderr, "[sidecar] ", log.LstdFlags)

	token := os.Getenv("SIDECAR_TOKEN")
	if token == "" {
		logger.Fatal("SIDECAR_TOKEN environment variable is required")
	}

	workspaceDir := os.Getenv("WORKSPACE_DIR")
	if workspaceDir == "" {
		workspaceDir = "."
	}
	fsHandler, err := fs.NewHandler(workspaceDir)
	if err != nil {
		logger.Fatalf("failed to open workspace %q: %v", workspaceDir, err)
	}
	defer fsHandler.Close()

	// >>> [ADDED] initialize sandbox handler and inject fsHandler as WorkspaceExporter
	sandboxHandler, err := sandbox.NewHandler(fsHandler)
	if err != nil {
		logger.Fatalf("failed to connect to docker: %v", err)
	}
	defer sandboxHandler.Close()
	// <<< [END ADDED]

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		logger.Fatalf("failed to listen: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})

	// Milestone 2: Path-jailed workspace filesystem
	mux.HandleFunc("GET /fs/tree", fsHandler.HandleTree)
	mux.HandleFunc("GET /fs/file", fsHandler.HandleReadFile)
	mux.HandleFunc("PUT /fs/file", fsHandler.HandleWriteFile)

	// >>> [ADDED] Milestone 3: Docker sandbox routes (single-file + multi-file workspace)
	mux.HandleFunc("GET /sandbox/runtimes", sandboxHandler.HandleRuntimes)
	mux.HandleFunc("POST /sandbox/run", sandboxHandler.HandleRun)
	mux.HandleFunc("POST /sandbox/run-workspace", sandboxHandler.HandleRunWorkspace)
	// <<< [END ADDED]

	srv := &http.Server{
		Handler:           authMiddleware(token, mux),
		ReadHeaderTimeout: 5 * time.Second,
	}

	if err := json.NewEncoder(os.Stdout).Encode(map[string]int{"port": port}); err != nil {
		logger.Fatalf("failed to write port handshake: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case <-ctx.Done():
		logger.Println("shutdown signal received, draining connections...")
	case err := <-errCh:
		logger.Fatalf("server error: %v", err)
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Fatalf("graceful shutdown failed: %v", err)
	}
	logger.Println("sidecar stopped cleanly")
}

func authMiddleware(expectedToken string, next http.Handler) http.Handler {
	expected := []byte(expectedToken)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHeader := r.Header.Get("Authorization")
		provided, ok := strings.CutPrefix(authHeader, "Bearer ")
		if !ok || subtle.ConstantTimeCompare([]byte(provided), expected) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}
