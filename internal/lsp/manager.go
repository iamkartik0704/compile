package lsp

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

type StartResult struct {
	Success        bool   `json:"success"`
	AlreadyRunning bool   `json:"alreadyRunning,omitempty"`
	Status         string `json:"status,omitempty"`
	Error          string `json:"error,omitempty"`
}

type ServerMessageEvent struct {
	Language string `json:"language"`
	Message  any    `json:"message"`
}

type DiagnosticsEvent struct {
	URI         string `json:"uri"`
	FilePath    string `json:"filePath"`
	Language    string `json:"language"`
	Diagnostics []any  `json:"diagnostics"`
}

type StatusChangeEvent struct {
	Language string `json:"language"`
	Status   string `json:"status"`
}

type ToastEvent struct {
	Message string `json:"message"`
	Type    string `json:"type"`
}

type Callbacks struct {
	OnServerMessage    func(ServerMessageEvent)
	OnDiagnostics      func(DiagnosticsEvent)
	OnStatusChange     func(StatusChangeEvent)
	OnServerReset      func(language string)
	OnToast            func(ToastEvent)
	OnMissingToolchain func(ToolchainValidation)
}

type serverEntry struct {
	language string
	rootURI  string
	cmd      *exec.Cmd
	stdin    io.WriteCloser

	mu           sync.Mutex
	writeMu      sync.Mutex
	status       string
	initID       int
	requestQueue []any
	openDocs     map[string]int
	done         chan struct{}
}

type Manager struct {
	mu        sync.RWMutex
	servers   map[string]*serverEntry
	diagCache map[string][]any
	callbacks Callbacks
	toolchain *Toolchain
}

func NewManager(cb Callbacks) *Manager {
	return &Manager{
		servers:   make(map[string]*serverEntry),
		diagCache: make(map[string][]any),
		callbacks: cb,
	}
}

func (m *Manager) SetToolchain(tc *Toolchain) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.toolchain = tc
}

func (m *Manager) Start(language, rootURI string) StartResult {
	language = strings.TrimSpace(language)
	if language == "" {
		return StartResult{Success: false, Error: "Language is required"}
	}

	m.mu.Lock()
	if existing, ok := m.servers[language]; ok {
		existing.mu.Lock()
		st := existing.status
		existing.mu.Unlock()
		if st == "starting" || st == "ready" {
			m.mu.Unlock()
			return StartResult{Success: true, AlreadyRunning: true, Status: st}
		}
	}
	m.mu.Unlock()

	// Pre-flight toolchain validation for C/C++
	if (language == "cpp" || language == "c") && m.toolchain != nil {
		validation := m.toolchain.ValidateHostToolchain()
		if !validation.Success {
			if m.callbacks.OnMissingToolchain != nil {
				m.callbacks.OnMissingToolchain(validation)
			}
			return StartResult{Success: false, Error: validation.Error}
		}
	}

	_, rc, ok := m.resolveServer(language)
	if !ok {
		return StartResult{
			Success: false,
			Error:   fmt.Sprintf(`No language server configuration for "%s"`, language),
		}
	}

	bin, args := wrapWindowsBatchIfNeeded(rc.command, rc.args)
	cmd := exec.Command(bin, args...)
	cmd.Env = os.Environ()
	configureCmd(cmd)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return StartResult{Success: false, Error: err.Error()}
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return StartResult{Success: false, Error: err.Error()}
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return StartResult{Success: false, Error: err.Error()}
	}

	if err := cmd.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			m.emitToast(fmt.Sprintf("LSP Dependency Missing: Could not find %s for %s", rc.command, language), "error")
		}
		m.emitStatus(language, "error")
		return StartResult{Success: false, Error: err.Error()}
	}

	entry := &serverEntry{
		language: language,
		rootURI:  rootURI,
		cmd:      cmd,
		stdin:    stdin,
		status:   "starting",
		initID:   1,
		openDocs: make(map[string]int),
		done:     make(chan struct{}),
	}

	m.mu.Lock()
	m.servers[language] = entry
	m.mu.Unlock()

	m.emitStatus(language, "starting")

	// Start background stdout/stderr readers and exit monitor
	go m.readStdoutLoop(entry, stdout)
	go io.Copy(io.Discard, stderr)
	go m.waitLoop(entry)

	// Send LSP initialize handshake immediately
	var rootURIVal any = nil
	if strings.TrimSpace(rootURI) != "" {
		rootURIVal = rootURI
	}

	initReq := map[string]any{
		"jsonrpc": "2.0",
		"id":      entry.initID,
		"method":  "initialize",
		"params": map[string]any{
			"processId": os.Getpid(),
			"rootUri":   rootURIVal,
			"capabilities": map[string]any{
				"textDocument": map[string]any{
					"completion": map[string]any{
						"completionItem": map[string]any{
							"snippetSupport":      false,
							"labelDetailsSupport": true,
						},
						"contextSupport": true,
					},
					"hover": map[string]any{
						"contentFormat": []string{"markdown", "plaintext"},
					},
					"publishDiagnostics": map[string]any{
						"relatedInformation": true,
					},
					"synchronization": map[string]any{
						"didSave":             true,
						"willSave":            false,
						"willSaveWaitUntil":   false,
						"dynamicRegistration": false,
					},
				},
				"workspace": map[string]any{
					"configuration": true,
					"didChangeConfiguration": map[string]any{
						"dynamicRegistration": true,
					},
				},
			},
			"initializationOptions": map[string]any{
				"preferences": map[string]any{
					"includePackageJsonAutoImports":      "auto",
					"includeCompletionsForModuleExports": true,
				},
			},
		},
	}

	_ = entry.writeJSON(initReq)
	return StartResult{Success: true, Status: "starting"}
}

func (m *Manager) SendRawMessage(language, rawJSON string) bool {
	entry := m.getServer(language)
	if entry == nil {
		return false
	}

	var parsed any
	if err := json.Unmarshal([]byte(rawJSON), &parsed); err != nil {
		return false
	}
	return m.enqueueOrSend(entry, parsed)
}

func (m *Manager) OpenDoc(absPath, text, languageID string) string {
	absPath = strings.TrimSpace(absPath)
	if absPath == "" {
		return ""
	}
	language := strings.TrimSpace(languageID)
	if language == "" {
		language = "plaintext"
	}

	// Pre-flight toolchain validation for C/C++
	if (language == "cpp" || language == "c") && m.toolchain != nil {
		validation := m.toolchain.ValidateHostToolchain()
		if !validation.Success {
			if m.callbacks.OnMissingToolchain != nil {
				m.callbacks.OnMissingToolchain(validation)
			}
			return ""
		}
	}

	// If caller passed empty buffer and file exists on disk, read it (matches lsp-manager.js)
	if strings.TrimSpace(text) == "" {
		if raw, err := os.ReadFile(absPath); err == nil {
			text = string(raw)
		}
	}

	uri := ToLspURI(absPath)
	entry := m.getServer(language)
	if entry == nil {
		parentURI := ToLspURI(filepath.Dir(absPath))
		res := m.Start(language, parentURI)
		if !res.Success {
			return ""
		}
		entry = m.getServer(language)
	}
	if entry == nil {
		return ""
	}

	entry.mu.Lock()
	if _, alreadyOpen := entry.openDocs[uri]; alreadyOpen {
		entry.mu.Unlock()
		return uri
	}
	entry.openDocs[uri] = 1
	entry.mu.Unlock()

	msg := map[string]any{
		"jsonrpc": "2.0",
		"method":  "textDocument/didOpen",
		"params": map[string]any{
			"textDocument": map[string]any{
				"uri":        uri,
				"languageId": language,
				"version":    1,
				"text":       text,
			},
		},
	}
	m.enqueueOrSend(entry, msg)
	return uri
}

func (m *Manager) ChangeDoc(absPath, text, languageID string) {
	absPath = strings.TrimSpace(absPath)
	if absPath == "" {
		return
	}
	language := strings.TrimSpace(languageID)
	if language == "" {
		language = "plaintext"
	}

	uri := ToLspURI(absPath)
	entry := m.getServer(language)
	if entry == nil {
		m.OpenDoc(absPath, text, language)
		return
	}

	entry.mu.Lock()
	prev, isOpen := entry.openDocs[uri]
	if !isOpen {
		entry.mu.Unlock()
		m.OpenDoc(absPath, text, language)
		return
	}
	version := prev + 1
	entry.openDocs[uri] = version
	entry.mu.Unlock()

	msg := map[string]any{
		"jsonrpc": "2.0",
		"method":  "textDocument/didChange",
		"params": map[string]any{
			"textDocument": map[string]any{
				"uri":     uri,
				"version": version,
			},
			"contentChanges": []map[string]any{
				{"text": text},
			},
		},
	}
	m.enqueueOrSend(entry, msg)
}

func (m *Manager) CloseDoc(absPath, languageID string) {
	absPath = strings.TrimSpace(absPath)
	if absPath == "" {
		return
	}
	language := strings.TrimSpace(languageID)
	if language == "" {
		language = "plaintext"
	}

	m.mu.Lock()
	delete(m.diagCache, NormalizeCanonicalPath(absPath))
	m.mu.Unlock()

	entry := m.getServer(language)
	if entry == nil {
		return
	}

	uri := ToLspURI(absPath)
	entry.mu.Lock()
	delete(entry.openDocs, uri)
	entry.mu.Unlock()

	msg := map[string]any{
		"jsonrpc": "2.0",
		"method":  "textDocument/didClose",
		"params": map[string]any{
			"textDocument": map[string]any{"uri": uri},
		},
	}
	m.enqueueOrSend(entry, msg)
}

func (m *Manager) GetStatus(language string) string {
	entry := m.getServer(language)
	if entry == nil {
		return "idle"
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()
	return entry.status
}

func (m *Manager) GetCachedDiagnostics(filePath string) []any {
	key := NormalizeCanonicalPath(filePath)
	m.mu.RLock()
	diags := m.diagCache[key]
	m.mu.RUnlock()

	if diags == nil {
		return []any{}
	}
	return diags
}

func (m *Manager) Kill(language string) bool {
	m.mu.Lock()
	entry, ok := m.servers[language]
	if ok {
		delete(m.servers, language)
	}
	m.mu.Unlock()

	if !ok {
		return false
	}

	_ = entry.stdin.Close()
	if entry.cmd.Process != nil {
		_ = entry.cmd.Process.Kill()
	}
	<-entry.done
	m.emitStatus(language, "idle")
	return true
}

func (m *Manager) KillAll() error {
	m.mu.Lock()
	all := make([]*serverEntry, 0, len(m.servers))
	for lang, entry := range m.servers {
		all = append(all, entry)
		delete(m.servers, lang)
	}
	m.mu.Unlock()

	for _, entry := range all {
		_ = entry.stdin.Close()
		if entry.cmd.Process != nil {
			_ = entry.cmd.Process.Kill()
		}
		<-entry.done
	}
	return nil
}

func (m *Manager) ResetAndRestart(language string) {
	if m.callbacks.OnServerReset != nil {
		m.callbacks.OnServerReset(language)
	}

	m.mu.RLock()
	existing := m.servers[language]
	m.mu.RUnlock()

	if existing == nil {
		return
	}
	rootURI := existing.rootURI
	m.Kill(language)
	m.Start(language, rootURI)
}

// --- Internal Framing & Protocol Helpers ---

func (m *Manager) getServer(language string) *serverEntry {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.servers[language]
}

func (m *Manager) enqueueOrSend(entry *serverEntry, msg any) bool {
	entry.mu.Lock()
	if entry.status == "starting" {
		entry.requestQueue = append(entry.requestQueue, msg)
		entry.mu.Unlock()
		return true
	}
	entry.mu.Unlock()
	return entry.writeJSON(msg) == nil
}

func (e *serverEntry) writeJSON(msg any) error {
	payload, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	header := fmt.Sprintf("Content-Length: %d\r\n\r\n", len(payload))

	e.writeMu.Lock()
	defer e.writeMu.Unlock()

	if _, err := io.WriteString(e.stdin, header); err != nil {
		return err
	}
	_, err = e.stdin.Write(payload)
	return err
}

func (m *Manager) readStdoutLoop(entry *serverEntry, stdout io.Reader) {
	reader := bufio.NewReaderSize(stdout, 64*1024)

	for {
		contentLength := -1
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			trimmed := strings.TrimSpace(line)
			if trimmed == "" {
				break
			}
			if idx := strings.IndexByte(trimmed, ':'); idx > 0 {
				key := strings.ToLower(strings.TrimSpace(trimmed[:idx]))
				val := strings.TrimSpace(trimmed[idx+1:])
				if key == "content-length" {
					if n, parseErr := strconv.Atoi(val); parseErr == nil {
						contentLength = n
					}
				}
			}
		}

		if contentLength <= 0 {
			continue
		}

		body := make([]byte, contentLength)
		if _, err := io.ReadFull(reader, body); err != nil {
			return
		}

		m.handleServerPayload(entry, body)
	}
}

func (m *Manager) handleServerPayload(entry *serverEntry, body []byte) {
	var msg map[string]any
	if err := json.Unmarshal(body, &msg); err != nil {
		return
	}

	// 1. Complete initialize handshake when response to initID arrives
	entry.mu.Lock()
	isInitReply := entry.status == "starting" && matchesInitID(msg["id"], entry.initID)
	if isInitReply {
		entry.status = "ready"
	}
	queued := []any(nil)
	if isInitReply && len(entry.requestQueue) > 0 {
		queued = entry.requestQueue
		entry.requestQueue = nil
	}
	entry.mu.Unlock()

	if isInitReply {
		_ = entry.writeJSON(map[string]any{
			"jsonrpc": "2.0",
			"method":  "initialized",
			"params":  map[string]any{},
		})

		if entry.language == "javascript" || entry.language == "typescript" {
			_ = entry.writeJSON(map[string]any{
				"jsonrpc": "2.0",
				"method":  "workspace/didChangeConfiguration",
				"params": map[string]any{
					"settings": map[string]any{
						"javascript": map[string]any{
							"validate":              map[string]any{"enable": true},
							"implicitProjectConfig": map[string]any{"checkJs": true},
						},
						"typescript": map[string]any{
							"validate": map[string]any{"enable": true},
						},
					},
				},
			})
		}

		m.emitStatus(entry.language, "ready")
		for _, req := range queued {
			_ = entry.writeJSON(req)
		}
		return
	}

	// 2. Auto-respond to server workspace/configuration requests
	method, _ := msg["method"].(string)
	if method == "workspace/configuration" && msg["id"] != nil {
		result := []any{}
		if params, ok := msg["params"].(map[string]any); ok {
			if items, ok := params["items"].([]any); ok {
				for _, rawItem := range items {
					itemMap, _ := rawItem.(map[string]any)
					section, _ := itemMap["section"].(string)
					if section == "javascript" || section == "typescript" {
						result = append(result, map[string]any{
							"implicitProjectConfig": map[string]any{"checkJs": true},
						})
					} else {
						result = append(result, map[string]any{})
					}
				}
			}
		}
		_ = entry.writeJSON(map[string]any{
			"jsonrpc": "2.0",
			"id":      msg["id"],
			"result":  result,
		})
	}

	// 3. Intercept publishDiagnostics for backend cache + zero-debounce diagnostics event
	if method == "textDocument/publishDiagnostics" {
		if params, ok := msg["params"].(map[string]any); ok {
			if canonicalURI, ok := params["uri"].(string); ok && canonicalURI != "" {
				filePath := URIToPath(canonicalURI)
				canonicalKey := NormalizeCanonicalPath(filePath)

				diags := []any{}
				if rawDiags, ok := params["diagnostics"].([]any); ok {
					diags = rawDiags
				}

				m.mu.Lock()
				m.diagCache[canonicalKey] = diags
				m.mu.Unlock()

				if m.callbacks.OnDiagnostics != nil {
					m.callbacks.OnDiagnostics(DiagnosticsEvent{
						URI:         canonicalURI,
						FilePath:    filePath,
						Language:    entry.language,
						Diagnostics: diags,
					})
				}
			}
		}
	}

	// 4. Forward raw JSON-RPC message to renderer's shared LSP dispatcher
	if m.callbacks.OnServerMessage != nil {
		m.callbacks.OnServerMessage(ServerMessageEvent{
			Language: entry.language,
			Message:  msg,
		})
	}
}

func (m *Manager) waitLoop(entry *serverEntry) {
	defer close(entry.done)
	_ = entry.cmd.Wait()

	m.mu.Lock()
	if current, ok := m.servers[entry.language]; ok && current == entry {
		delete(m.servers, entry.language)
		m.mu.Unlock()
		m.emitStatus(entry.language, "idle")
		return
	}
	m.mu.Unlock()
}

func (m *Manager) emitStatus(language, status string) {
	if m.callbacks.OnStatusChange != nil {
		m.callbacks.OnStatusChange(StatusChangeEvent{
			Language: language,
			Status:   status,
		})
	}
}

func (m *Manager) emitToast(message, toastType string) {
	if m.callbacks.OnToast != nil {
		m.callbacks.OnToast(ToastEvent{
			Message: message,
			Type:    toastType,
		})
	}
}

func matchesInitID(idVal any, expected int) bool {
	switch v := idVal.(type) {
	case float64:
		return int(v) == expected
	case int:
		return v == expected
	default:
		return false
	}
}