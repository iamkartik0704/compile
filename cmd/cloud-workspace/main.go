package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"compile-sidecar/internal/ai"
	"compile-sidecar/internal/cloudworkspace"
)

func main() {
	if err := run(); err != nil {
		slog.Error("cloud workspace worker stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	if os.Getenv("COMPILE_CLOUD_EGRESS_VERIFIED") != "true" {
		return errors.New("verify the Nirvana sandbox deny-all egress policy before enabling the worker")
	}
	dir := os.Getenv("COMPILE_CLOUD_DATA_DIR")
	if dir == "" {
		return errors.New("set the cloud workspace worker data directory")
	}
	nirvana, err := cloudworkspace.NewNirvana(os.Getenv("NIRVANA_API_KEY"), os.Getenv("NIRVANA_SANDBOX_VM_ID"))
	if err != nil {
		return err
	}
	address := os.Getenv("COMPILE_CLOUD_LISTEN")
	if address == "" {
		address = "127.0.0.1:8090"
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil || (host != "127.0.0.1" && host != "::1") {
		return errors.New("bind the cloud workspace worker to loopback behind HTTPS")
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	defer listener.Close()
	config := ai.HostedConfig{
		ProjectURL:     os.Getenv("COMPILE_SUPABASE_URL"),
		PublishableKey: os.Getenv("COMPILE_SUPABASE_PUBLISHABLE_KEY"),
	}
	service, err := cloudworkspace.NewService(dir, config, os.Getenv("COMPILE_BACKGROUND_TASK_KEY"),
		strings.Split(os.Getenv("COMPILE_CLOUD_ALLOWED_USERS"), ","), nirvana.Test)
	if err != nil {
		return err
	}
	if os.Getenv("COMPILE_CLOUD_BYOK_ENABLED") == "true" {
		service.EnableBYOK(os.Getenv("COMPILE_CLOUD_BYOK_DIRECT_ENABLED") == "true")
		credentialsDir := os.Getenv("CREDENTIALS_DIRECTORY")
		if credentialsDir != "" {
			keys := make(map[string]string)
			for _, provider := range []string{"gemini", "deepseek", "openai"} {
				data, err := os.ReadFile(filepath.Join(credentialsDir, provider+"-api-key"))
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				if err != nil || len(data) > 1024 {
					return errors.New("could not read the private provider credential for " + provider)
				}
				keys[provider] = strings.TrimSpace(string(data))
			}
			if err := service.EnablePrivateBYOK(keys); err != nil {
				return err
			}
		}
		for _, id := range []string{"custom", "oss"} {
			prefix := "COMPILE_CLOUD_" + strings.ToUpper(id)
			baseURL := strings.TrimSpace(os.Getenv(prefix + "_BASE_URL"))
			model := strings.TrimSpace(os.Getenv(prefix + "_MODEL"))
			if baseURL == "" && model == "" {
				continue
			}
			if credentialsDir == "" {
				return errors.New("configure a systemd inference credential for " + id)
			}
			data, err := os.ReadFile(filepath.Join(credentialsDir, id+"-api-key"))
			if err != nil || len(data) > 1024 {
				return errors.New("could not read the private endpoint credential for " + id)
			}
			if err := service.EnablePrivateEndpoint(id, baseURL, model, strings.TrimSpace(string(data))); err != nil {
				return err
			}
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		service.Run(ctx)
	}()
	server := &http.Server{
		Handler: service.Handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second,
		WriteTimeout: 40 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10,
	}
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	slog.Info("cloud workspace worker listening", "address", address)
	select {
	case <-ctx.Done():
	case err = <-served:
		stop()
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	_ = server.Shutdown(shutdown)
	select {
	case <-finished:
	case <-shutdown.Done():
		return shutdown.Err()
	}
	return err
}
