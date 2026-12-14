package dist

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

var AppVersion = "2.0.0"

const (
	ToolchainVersion = "1.0.0"
	ReleasesAPI      = "https://api.github.com/repos/iamkartik0704/compile/releases/latest"
)

type ToolchainTarget struct {
	URL        string
	HashURL    string
	FolderName string
}

type ProgressEvent struct {
	Stage      string `json:"stage"`
	Progress   int    `json:"progress"`
	Attempt    int    `json:"attempt,omitempty"`
	Downloaded int64  `json:"downloaded,omitempty"`
	Total      int64  `json:"total,omitempty"`
}

type DownloadResult struct {
	Success bool   `json:"success"`
	Path    string `json:"path,omitempty"`
	Error   string `json:"error,omitempty"`
}
type UpdateInfo struct {
	Version      string `json:"version"`
	ReleaseNotes string `json:"releaseNotes,omitempty"`
}
type UpdateCheckResult struct {
	Status  string `json:"status"`
	Version string `json:"version,omitempty"`
	URL     string `json:"url,omitempty"`
	Message string `json:"message,omitempty"`
}

type releaseAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

type Callbacks struct {
	OnProgress         func(ProgressEvent)
	OnError            func(string)
	OnUpdateAvailable  func(url string)
	OnUpdateDownloaded func(UpdateInfo)
}

type Manager struct {
	configDir string
	cb        Callbacks

	mu     sync.Mutex
	cancel context.CancelFunc
	active bool

	updateMu            sync.Mutex
	updateDownloading   bool
	downloadedInstaller string
	downloadedVersion   string
}

func NewManager(configDir string, cb Callbacks) *Manager {
	return &Manager{configDir: configDir, cb: cb}
}

func (m *Manager) GetAppVersion() string { return AppVersion }

// func (m *Manager) CheckForUpdates(ctx context.Context) UpdateCheckResult {
// 	if os.Getenv("COMPILE_DISABLE_AUTO_UPDATE") == "1" {
// 		return UpdateCheckResult{Status: "up-to-date"}
// 	}
// 	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ReleasesAPI, nil)
// 	if err != nil {
// 		return UpdateCheckResult{Status: "error", Message: err.Error()}
// 	}
// 	req.Header.Set("User-Agent", "compile-editor/"+AppVersion)

// 	client := &http.Client{Timeout: 10 * time.Second}
// 	resp, err := client.Do(req)
// 	if err != nil {
// 		return UpdateCheckResult{Status: "error", Message: err.Error()}
// 	}
// 	defer resp.Body.Close()

// 	var rel struct {
// 		TagName string `json:"tag_name"`
// 		HTMLURL string `json:"html_url"`
// 	}
// 	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
// 		return UpdateCheckResult{Status: "error", Message: err.Error()}
// 	}
// 	latest := strings.TrimPrefix(strings.TrimSpace(rel.TagName), "v")
// 	if latest != "" && latest != AppVersion {
// 		if m.cb.OnUpdateAvailable != nil && rel.HTMLURL != "" {
// 			m.cb.OnUpdateAvailable(rel.HTMLURL)
// 		}
// 		return UpdateCheckResult{Status: "available", Version: latest, URL: rel.HTMLURL}
// 	}
// 	return UpdateCheckResult{Status: "up-to-date", Version: AppVersion}
// }
func (m *Manager) CheckForUpdates(ctx context.Context) UpdateCheckResult {
	if os.Getenv("COMPILE_DISABLE_AUTO_UPDATE") == "1" {
		return UpdateCheckResult{Status: "up-to-date"}
	}

	m.updateMu.Lock()
	if m.downloadedInstaller != "" {
		if _, err := os.Stat(m.downloadedInstaller); err == nil {
			ver := m.downloadedVersion
			m.updateMu.Unlock()
			return UpdateCheckResult{Status: "downloaded", Version: ver}
		}
		m.downloadedInstaller = ""
	}
	if m.updateDownloading {
		m.updateMu.Unlock()
		return UpdateCheckResult{Status: "downloading"}
	}
	m.updateMu.Unlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ReleasesAPI, nil)
	if err != nil {
		return UpdateCheckResult{Status: "error", Message: err.Error()}
	}
	req.Header.Set("User-Agent", "compile-editor/"+AppVersion)

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return UpdateCheckResult{Status: "error", Message: err.Error()}
	}
	defer resp.Body.Close()

	var rel struct {
		TagName string         `json:"tag_name"`
		HTMLURL string         `json:"html_url"`
		Body    string         `json:"body"`
		Assets  []releaseAsset `json:"assets"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return UpdateCheckResult{Status: "error", Message: err.Error()}
	}

	// latest := strings.TrimPrefix(strings.TrimSpace(rel.TagName), "v")
	// if latest == "" || latest == AppVersion {
	// 	return UpdateCheckResult{Status: "up-to-date", Version: AppVersion}
	// }
	latest := strings.TrimPrefix(strings.TrimSpace(rel.TagName), "v")
	if latest == "" || !isNewerVersion(latest, AppVersion) {
		_ = os.RemoveAll(filepath.Join(m.configDir, "updates"))
		return UpdateCheckResult{Status: "up-to-date", Version: AppVersion}
	}

	// On Windows, download the NSIS setup .exe in the background for 1-click "Restart & Update"
	if runtime.GOOS == "windows" {
		var assetName, assetURL string
		for _, a := range rel.Assets {
			lower := strings.ToLower(a.Name)
			if strings.HasSuffix(lower, ".exe") {
				if assetURL == "" || strings.Contains(lower, "setup") {
					assetName = a.Name
					assetURL = a.BrowserDownloadURL
				}
			}
		}
		if assetURL != "" {
			m.updateMu.Lock()
			m.updateDownloading = true
			m.updateMu.Unlock()
			go m.downloadWindowsUpdate(latest, rel.Body, assetName, assetURL)
			return UpdateCheckResult{Status: "downloading", Version: latest}
		}
	}

	updateURL := rel.HTMLURL
	if runtime.GOOS == "linux" {
		if assetURL := selectLinuxReleaseAsset(rel.Assets); assetURL != "" {
			updateURL = assetURL
		}
	}

	if m.cb.OnUpdateAvailable != nil && updateURL != "" {
		m.cb.OnUpdateAvailable(updateURL)
	}
	return UpdateCheckResult{Status: "available", Version: latest, URL: updateURL}
}

func selectLinuxReleaseAsset(assets []releaseAsset) string {
	for _, extension := range []string{".deb", ".tar.gz"} {
		for _, asset := range assets {
			name := strings.ToLower(asset.Name)
			if strings.Contains(name, "linux") && strings.HasSuffix(name, extension) {
				return asset.BrowserDownloadURL
			}
		}
	}
	return ""
}


func (m *Manager) downloadWindowsUpdate(version, notes, assetName, downloadURL string) {
	defer func() {
		m.updateMu.Lock()
		m.updateDownloading = false
		m.updateMu.Unlock()
	}()

	updatesDir := filepath.Join(m.configDir, "updates")
	if err := os.MkdirAll(updatesDir, 0o755); err != nil {
		return
	}
	destPath := filepath.Join(updatesDir, filepath.Base(assetName))
	partPath := destPath + ".part"

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, downloadURL, nil)
	if err != nil {
		return
	}
	req.Header.Set("User-Agent", "compile-editor/"+AppVersion)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return
	}

	out, err := os.Create(partPath)
	if err != nil {
		return
	}
	if _, err := io.Copy(out, resp.Body); err != nil {
		out.Close()
		_ = os.Remove(partPath)
		return
	}
	out.Close()

	_ = os.Remove(destPath)
	if err := os.Rename(partPath, destPath); err != nil {
		_ = os.Remove(partPath)
		return
	}

	m.updateMu.Lock()
	m.downloadedInstaller = destPath
	m.downloadedVersion = version
	m.updateMu.Unlock()

	if m.cb.OnUpdateDownloaded != nil {
		m.cb.OnUpdateDownloaded(UpdateInfo{Version: version, ReleaseNotes: notes})
	}
}

func (m *Manager) InstallUpdate(quit func()) bool {
	m.updateMu.Lock()
	installer := m.downloadedInstaller
	m.updateMu.Unlock()

	if installer == "" {
		return false
	}
	if _, err := os.Stat(installer); err != nil {
		return false
	}
	if err := exec.Command(installer).Start(); err != nil {
		return false
	}
	if quit != nil {
		quit()
	}
	return true
}

// ResolveWorkspaceArg inspects CLI args (e.g. os.Args[1:]) and returns the
// target directory (or parent directory of a clicked file) for Explorer context menu launches.
func ResolveWorkspaceArg(args []string) string {
	for _, arg := range args {
		arg = strings.TrimSpace(arg)
		if arg == "" || arg == "." || strings.HasPrefix(arg, "-") || strings.HasPrefix(strings.ToLower(arg), "comiple://") {
			continue
		}
		abs, err := filepath.Abs(arg)
		if err != nil {
			continue
		}
		info, err := os.Stat(abs)
		if err != nil {
			continue
		}
		if info.IsDir() {
			return abs
		}
		return filepath.Dir(abs)
	}
	return ""
}


func (m *Manager) CancelToolchainDownload() DownloadResult {
	m.mu.Lock()
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
	m.mu.Unlock()
	return DownloadResult{Success: true}
}

func (m *Manager) StartToolchainDownload() DownloadResult {
	var target ToolchainTarget
	switch runtime.GOOS {
	case "windows":
		target = ToolchainTarget{
			URL:        "https://github.com/iamkartik0704/compile/releases/download/v1.1.17/llvm-win-x64-pruned.zip",
			HashURL:    "https://github.com/iamkartik0704/compile/releases/download/v1.1.17/llvm-win-x64-pruned.sha256",
			FolderName: "llvm-win-x64",
		}
	case "darwin":
		target = ToolchainTarget{
			URL:        "https://github.com/iamkartik0704/compile/releases/download/v1.1.17/llvm-mac-arm64-pruned.tar.xz",
			HashURL:    "https://github.com/iamkartik0704/compile/releases/download/v1.1.17/llvm-mac-arm64-pruned.sha256",
			FolderName: "llvm-mac-arm64",
		}
	default:
		msg := fmt.Sprintf("Platform %s is not supported for runtime toolchain download.", runtime.GOOS)
		m.emitError(msg)
		return DownloadResult{Success: false, Error: msg}
	}

	m.mu.Lock()
	if m.active {
		m.mu.Unlock()
		return DownloadResult{Success: false, Error: "Download already in progress"}
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.active = true
	m.cancel = cancel
	m.mu.Unlock()

	defer func() {
		cancel()
		m.mu.Lock()
		m.active = false
		m.cancel = nil
		m.mu.Unlock()
	}()

	root := filepath.Join(m.configDir, "toolchains", ToolchainVersion)
	finalDir := filepath.Join(root, target.FolderName)
	if _, err := os.Stat(finalDir); err == nil {
		m.emitProgress(ProgressEvent{Stage: "complete", Progress: 100})
		return DownloadResult{Success: true, Path: finalDir}
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		m.emitError(err.Error())
		return DownloadResult{Success: false, Error: err.Error()}
	}

	archivePath := filepath.Join(root, filepath.Base(target.URL))
	defer os.Remove(archivePath)

	// 1. Fetch expected SHA-256 (best-effort)
	expectedHash := ""
	m.emitProgress(ProgressEvent{Stage: "fetching-hash", Progress: 0})
	if hashStr, err := fetchText(ctx, target.HashURL); err == nil {
		fields := strings.Fields(hashStr)
		if len(fields) > 0 {
			expectedHash = strings.ToLower(fields[0])
		}
	}

	// 2. Download with up to 2 attempts
	var dlErr error
	for attempt := 1; attempt <= 2; attempt++ {
		m.emitProgress(ProgressEvent{Stage: "downloading", Progress: 0, Attempt: attempt})
		dlErr = m.downloadFile(ctx, target.URL, archivePath)
		if dlErr == nil && expectedHash != "" {
			m.emitProgress(ProgressEvent{Stage: "verifying", Progress: 100})
			dlErr = verifySHA256(archivePath, expectedHash)
		}
		if dlErr == nil || errors.Is(dlErr, context.Canceled) {
			break
		}
		_ = os.Remove(archivePath)
		time.Sleep(2 * time.Second)
	}
	if dlErr != nil {
		msg := dlErr.Error()
		if errors.Is(dlErr, context.Canceled) {
			msg = "Download canceled"
		}
		m.emitError(msg)
		return DownloadResult{Success: false, Error: msg}
	}

	// 3. Extract
	m.emitProgress(ProgressEvent{Stage: "extracting", Progress: 0})
	tmpDir := finalDir + "_temp"
	_ = os.RemoveAll(tmpDir)
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		m.emitError(err.Error())
		return DownloadResult{Success: false, Error: err.Error()}
	}

	var extErr error
	if strings.HasSuffix(archivePath, ".zip") {
		extErr = extractZip(archivePath, tmpDir)
	} else {
		extErr = exec.CommandContext(ctx, "tar", "-xf", archivePath, "-C", tmpDir).Run()
	}
	if extErr != nil {
		_ = os.RemoveAll(tmpDir)
		m.emitError(extErr.Error())
		return DownloadResult{Success: false, Error: extErr.Error()}
	}

	entries, _ := os.ReadDir(tmpDir)
	if len(entries) == 1 && entries[0].IsDir() {
		_ = os.Rename(filepath.Join(tmpDir, entries[0].Name()), finalDir)
		_ = os.RemoveAll(tmpDir)
	} else {
		_ = os.Rename(tmpDir, finalDir)
	}

	m.emitProgress(ProgressEvent{Stage: "complete", Progress: 100})
	return DownloadResult{Success: true, Path: finalDir}
}

func (m *Manager) downloadFile(ctx context.Context, url, dest string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d downloading toolchain", resp.StatusCode)
	}

	out, err := os.Create(dest)
	if err != nil {
		return err
	}
	defer out.Close()

	total := resp.ContentLength
	var downloaded int64
	buf := make([]byte, 32*1024)
	lastPct := -1
	for {
		n, rErr := resp.Body.Read(buf)
		if n > 0 {
			if _, wErr := out.Write(buf[:n]); wErr != nil {
				return wErr
			}
			downloaded += int64(n)
			pct := 0
			if total > 0 {
				pct = int((downloaded * 100) / total)
			}
			if pct != lastPct {
				lastPct = pct
				m.emitProgress(ProgressEvent{Stage: "downloading", Progress: pct, Downloaded: downloaded, Total: total})
			}
		}
		if rErr == io.EOF {
			return nil
		}
		if rErr != nil {
			return rErr
		}
	}
}

func fetchText(ctx context.Context, url string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return string(b), err
}

func verifySHA256(path, expected string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	actual := hex.EncodeToString(h.Sum(nil))
	if actual != expected {
		return fmt.Errorf("hash mismatch: expected %s, got %s", expected, actual)
	}
	return nil
}

func extractZip(src, dest string) error {
	r, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer r.Close()
	for _, f := range r.File {
		target := filepath.Join(dest, f.Name)
		if !strings.HasPrefix(filepath.Clean(target), filepath.Clean(dest)+string(os.PathSeparator)) {
			continue
		}
		if f.FileInfo().IsDir() {
			_ = os.MkdirAll(target, 0o755)
			continue
		}
		_ = os.MkdirAll(filepath.Dir(target), 0o755)
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.Create(target)
		if err != nil {
			rc.Close()
			return err
		}
		_, err = io.Copy(out, rc)
		out.Close()
		rc.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) emitProgress(ev ProgressEvent) {
	if m.cb.OnProgress != nil {
		m.cb.OnProgress(ev)
	}
}

func (m *Manager) emitError(msg string) {
	if m.cb.OnError != nil {
		m.cb.OnError(msg)
	}
}


// isNewerVersion returns true only when latest > current (e.g. "2.0.1" > "2.0.0").
func isNewerVersion(latest, current string) bool {
	parse := func(v string) [3]int {
		v = strings.TrimPrefix(strings.TrimSpace(v), "v")
		if idx := strings.IndexAny(v, "-+"); idx != -1 {
			v = v[:idx]
		}
		parts := strings.Split(v, ".")
		var out [3]int
		for i := 0; i < 3 && i < len(parts); i++ {
			n, _ := strconv.Atoi(parts[i])
			out[i] = n
		}
		return out
	}
	l, c := parse(latest), parse(current)
	for i := 0; i < 3; i++ {
		if l[i] != c[i] {
			return l[i] > c[i]
		}
	}
	return false
}
