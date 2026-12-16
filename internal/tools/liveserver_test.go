package tools

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestLiveServerServesWorkspacePreview(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<h1>Preview</h1>"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, ".private"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".private", "example.txt"), []byte("private"), 0o600); err != nil {
		t.Fatal(err)
	}

	server := NewLiveServer()
	result := server.Start(dir, "", nil)
	if !result.Success {
		t.Fatal(result.Error)
	}
	t.Cleanup(func() { server.Stop() })

	resp, err := http.Get(result.URL)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK || string(body) != "<h1>Preview</h1>" {
		t.Fatalf("preview returned status %d, body %q, error %v", resp.StatusCode, body, err)
	}
	if got := resp.Header.Get("Cross-Origin-Resource-Policy"); got != "same-origin" {
		t.Fatalf("preview policy = %q, want same-origin", got)
	}

	resp, err = http.Get(result.BaseURL + "/.private/example.txt")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("private path status = %d, want 404", resp.StatusCode)
	}
}
