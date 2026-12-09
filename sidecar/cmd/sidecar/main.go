package main
import(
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
)

func main(){
	// Always log to stderr so stdout stays strictly reserved for the {"port":N} handshake.
	logger := log.New(os.Stderr, "[sidecar] ", log.LstdFlags)

	token:= os.Getenv("SIDECAR_TOKEN")
	if token == "" {
		logger.Fatal("SIDECAR_TOKEN environment variable is required")
	}
	// binding workspace
	workspaceDir := os.Getenv("WORKSPACE_DIR")
	if workspaceDir == "" {
		workspaceDir = "."
	}
	fsHandler, err := fs.NewHandler(workspaceDir)
	if err != nil {
		logger.Fatalf("failed to open workspace %q: %v", workspaceDir, err)
	}
	defer fsHandler.Close()   // defer executes in LIFO order

	// 1. Bind to 127.0.0.1:0 so the OS picks a free local port.
	ln,err := net.Listen("tcp" , "127.0.0.1:0")
	if err != nil {
		logger.Fatalf("failed to listen : %v" , err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	// 2. Define routes and wrap them with bearer auth middleware.
	
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter , r *http.Request){
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_,_ = w.Write([]byte(`{"status":"ok"}`))
	})
	
	//Wire the file endpoints (automatically protected by authMiddleware below)
	mux.HandleFunc("GET /fs/tree", fsHandler.HandleTree)
	mux.HandleFunc("GET /fs/file", fsHandler.HandleReadFile)
	mux.HandleFunc("PUT /fs/file", fsHandler.HandleWriteFile)


	srv := &http.Server{
		Handler:	authMiddleware(token , mux),
		ReadHeaderTimeout:5*time.Second,
	}
         
	// 3. Print the assigned port to stdout for Electron to read.
	if err := json.NewEncoder(os.Stdout).Encode(map[string]int{"port":port}); err!=nil{
		logger.Fatalf("failed to write port handshake: %v",err)
	}

	// 4. Listen for SIGINT (Ctrl+C) and SIGTERM (Electron will-quit).
	ctx,stop := signal.NotifyContext(context.Background(), os.Interrupt , syscall.SIGTERM)
	defer stop()
	
	// Buffered channel (size 1) prevents a goroutine leak if main exits first.

	errCh := make(chan error, 1)
	go func(){
		if err := srv.Serve(ln); err !=nil && !errors.Is(err, http.ErrServerClosed){
			errCh<-err
		}
	}()
	// Block until either a shutdown signal arrives or the server crashes.
	select{
	case <- ctx.Done():
			logger.Println("shutdown signal received, draining connections ... ")
		case err := <-errCh:
			logger.Fatalf("server error: %v",err)
		}

		// 5. Give active requests up to 5 seconds to finish cleanly.
		shutdownCtx, cancel := context.WithTimeout(context.Background(),5*time.Second)
		defer cancel()

		if err := srv.Shutdown(shutdownCtx); err!=nil{
			logger.Fatalf("graceful shutdown failed : %v",err)
		}
		logger.Println("sidecar stopped cleanly")
	}

	func authMiddleware(expectedToken string, next http.Handler) http.Handler{
		expected:=[]byte(expectedToken)

		return http.HandlerFunc(func(w http.ResponseWriter , r *http.Request){
			authHeader:=r.Header.Get("Authorization")
			provided,ok:=strings.CutPrefix(authHeader, "Bearer ")
			if !ok || subtle.ConstantTimeCompare([]byte(provided), expected)!=1{
				http.Error(w,"unauthorized",http.StatusUnauthorized)
				return
			}

			next.ServeHTTP(w,r)
		})


	}
