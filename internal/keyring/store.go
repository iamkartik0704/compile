package keyring

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	oskeyring "github.com/zalando/go-keyring"
)

const (
	keyringServiceName = "compile-editor"
	masterKeyAccount   = "master-key-v1"
	configDirName      = "compile-editor"

	apiKeysFileName      = "api-keys.enc.json"
	authTokensFileName   = "auth-tokens.enc.json"
	customConfigFileName = "custom_config.json"
)

// ValidProviders matches the Electron IPC whitelist so arbitrary strings cannot become storage keys.
var ValidProviders = map[string]struct{}{
	"openai":      {},
	"anthropic":   {},
	"google":      {},
	"deepseek":    {},
	"qwen":        {},
	"meta":        {},
	"oss":         {},
	"groq":        {},
	"custom":      {},
	"mistral":     {},
	"nvidia":      {},
	"huggingface": {},
}

var validKeyRegex = regexp.MustCompile(`^[a-zA-Z0-9_\-.:]+$`)

type SaveKeyResult struct {
	Success  bool   `json:"success"`
	Provider string `json:"provider,omitempty"`
	Hint     string `json:"hint,omitempty"`
	Error    string `json:"error,omitempty"`
}

type KeyStatus struct {
	Exists bool   `json:"exists"`
	Hint   string `json:"hint,omitempty"`
	Error  string `json:"error,omitempty"`
}

type DeleteKeyResult struct {
	Success  bool   `json:"success"`
	Provider string `json:"provider,omitempty"`
	Error    string `json:"error,omitempty"`
}

type AuthResult struct {
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`
}

type AuthTokenResult struct {
	Success bool    `json:"success"`
	Value   *string `json:"value"`
	Error   string  `json:"error,omitempty"`
}

type Store struct {
	mu          sync.RWMutex
	dir         string
	masterKey   []byte
	apiKeyCache map[string]string
	keysLoaded  bool
}

func NewStore() (*Store, error) {
	baseDir, err := os.UserConfigDir()
	if err != nil {
		return nil, fmt.Errorf("resolve user config dir: %w", err)
	}
	dir := filepath.Join(baseDir, configDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create config dir: %w", err)
	}
	return &Store{
		dir:         dir,
		apiKeyCache: make(map[string]string),
	}, nil
}

// ConfigDir returns the app's persistent config folder (reused by AIService for models.json & free-usage.json).
func (s *Store) ConfigDir() string {
	return s.dir
}

// ClearMemory scrubs cached keys and the in-memory master key on app shutdown.
func (s *Store) ClearMemory() {
	s.mu.Lock()
	defer s.mu.Unlock()

	for k := range s.apiKeyCache {
		s.apiKeyCache[k] = ""
		delete(s.apiKeyCache, k)
	}
	clear(s.masterKey)
	s.masterKey = nil
	s.keysLoaded = false
}

// SaveAPIKey validates, encrypts, and persists a provider API key, returning only a masked hint.
func (s *Store) SaveAPIKey(provider, key string) SaveKeyResult {
	if provider == "" {
		return SaveKeyResult{Success: false, Error: "Provider is required."}
	}
	if _, ok := ValidProviders[provider]; !ok {
		return SaveKeyResult{Success: false, Error: fmt.Sprintf(`Unknown provider "%s".`, provider)}
	}
	if errMsg := validateAPIKey(key); errMsg != "" {
		return SaveKeyResult{Success: false, Error: errMsg}
	}

	trimmed := strings.TrimSpace(key)

	s.mu.Lock()
	defer s.mu.Unlock()

	enc, err := s.encryptLocked(trimmed)
	if err != nil {
		return SaveKeyResult{Success: false, Error: err.Error()}
	}

	keyMap := s.readEncryptedMapLocked(apiKeysFileName)
	keyMap[provider] = enc
	if err := s.writeEncryptedMapLocked(apiKeysFileName, keyMap); err != nil {
		return SaveKeyResult{Success: false, Error: err.Error()}
	}

	s.apiKeyCache[provider] = trimmed
	return SaveKeyResult{
		Success:  true,
		Provider: provider,
		Hint:     maskKey(trimmed),
	}
}

// GetAllKeys decrypts stored API keys into Go memory and returns only { exists, hint } to JS.
func (s *Store) GetAllKeys() map[string]KeyStatus {
	s.mu.Lock()
	defer s.mu.Unlock()

	keyMap := s.readEncryptedMapLocked(apiKeysFileName)
	result := make(map[string]KeyStatus, len(keyMap))

	for provider, encValue := range keyMap {
		if _, ok := ValidProviders[provider]; !ok {
			continue
		}
		plain, err := s.decryptLocked(encValue)
		if err != nil {
			result[provider] = KeyStatus{Exists: false, Error: "Decryption failed"}
			continue
		}
		s.apiKeyCache[provider] = plain
		result[provider] = KeyStatus{
			Exists: true,
			Hint:   maskKey(plain),
		}
	}
	s.keysLoaded = true
	return result
}

// DeleteAPIKey removes a provider's key from encrypted disk storage and in-memory cache.
func (s *Store) DeleteAPIKey(provider string) DeleteKeyResult {
	if provider == "" {
		return DeleteKeyResult{Success: false, Error: "Provider is required."}
	}
	if _, ok := ValidProviders[provider]; !ok {
		return DeleteKeyResult{Success: false, Error: fmt.Sprintf(`Unknown provider "%s".`, provider)}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	keyMap := s.readEncryptedMapLocked(apiKeysFileName)
	if _, exists := keyMap[provider]; !exists {
		return DeleteKeyResult{Success: false, Error: fmt.Sprintf(`No key found for provider "%s".`, provider)}
	}

	delete(keyMap, provider)
	if err := s.writeEncryptedMapLocked(apiKeysFileName, keyMap); err != nil {
		return DeleteKeyResult{Success: false, Error: err.Error()}
	}

	s.apiKeyCache[provider] = ""
	delete(s.apiKeyCache, provider)

	return DeleteKeyResult{Success: true, Provider: provider}
}

// GetRawAPIKey is strictly for internal Go services (e.g. AIService). Never expose over IPC.
func (s *Store) GetRawAPIKey(provider string) string {
	s.mu.RLock()
	if s.keysLoaded {
		val := s.apiKeyCache[provider]
		s.mu.RUnlock()
		return val
	}
	s.mu.RUnlock()

	s.GetAllKeys()

	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.apiKeyCache[provider]
}

// ConfiguredProviders returns a snapshot of providers that currently have a saved API key (Go-only).
func (s *Store) ConfiguredProviders() map[string]bool {
	s.mu.RLock()
	loaded := s.keysLoaded
	s.mu.RUnlock()

	if !loaded {
		s.GetAllKeys()
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make(map[string]bool, len(s.apiKeyCache))
	for provider, key := range s.apiKeyCache {
		if key != "" {
			out[provider] = true
		}
	}
	return out
}

// SaveAuthToken encrypts and stores a Supabase/OAuth token by key inside auth-tokens.enc.json.
func (s *Store) SaveAuthToken(key, value string) AuthResult {
	key = strings.TrimSpace(key)
	if key == "" {
		return AuthResult{Success: false, Error: "Token key is required."}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	enc, err := s.encryptLocked(value)
	if err != nil {
		return AuthResult{Success: false, Error: err.Error()}
	}

	tokens := s.readEncryptedMapLocked(authTokensFileName)
	tokens[key] = enc
	if err := s.writeEncryptedMapLocked(authTokensFileName, tokens); err != nil {
		return AuthResult{Success: false, Error: err.Error()}
	}
	return AuthResult{Success: true}
}

// GetAuthToken decrypts and returns a stored auth token, or { success: true, value: null } if absent.
func (s *Store) GetAuthToken(key string) AuthTokenResult {
	key = strings.TrimSpace(key)
	if key == "" {
		return AuthTokenResult{Success: true, Value: nil}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	tokens := s.readEncryptedMapLocked(authTokensFileName)
	enc, exists := tokens[key]
	if !exists {
		return AuthTokenResult{Success: true, Value: nil}
	}

	plain, err := s.decryptLocked(enc)
	if err != nil {
		return AuthTokenResult{Success: false, Error: err.Error()}
	}
	return AuthTokenResult{Success: true, Value: &plain}
}

// DeleteAuthToken removes a stored auth token by key.
func (s *Store) DeleteAuthToken(key string) AuthResult {
	key = strings.TrimSpace(key)
	if key == "" {
		return AuthResult{Success: true}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	tokens := s.readEncryptedMapLocked(authTokensFileName)
	if _, exists := tokens[key]; !exists {
		return AuthResult{Success: true}
	}

	delete(tokens, key)
	if err := s.writeEncryptedMapLocked(authTokensFileName, tokens); err != nil {
		return AuthResult{Success: false, Error: err.Error()}
	}
	return AuthResult{Success: true}
}

// GetCustomConfig reads custom_config.json, returning nil (JSON null) if absent.
func (s *Store) GetCustomConfig() map[string]any {
	s.mu.RLock()
	defer s.mu.RUnlock()

	data, err := os.ReadFile(filepath.Join(s.dir, customConfigFileName))
	if err != nil {
		return nil
	}
	var cfg map[string]any
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil
	}
	return cfg
}

// SaveCustomConfig writes custom_config.json and returns true/false matching Electron's contract.
func (s *Store) SaveCustomConfig(config map[string]any) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	raw, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return false
	}
	return os.WriteFile(filepath.Join(s.dir, customConfigFileName), raw, 0o600) == nil
}

// --- Envelope Encryption Helpers (caller holds s.mu.Lock) ---

func (s *Store) getMasterKeyLocked() ([]byte, error) {
	if len(s.masterKey) == 32 {
		return s.masterKey, nil
	}

	hexKey, err := oskeyring.Get(keyringServiceName, masterKeyAccount)
	if err == nil {
		decoded, decErr := hex.DecodeString(strings.TrimSpace(hexKey))
		if decErr == nil && len(decoded) == 32 {
			s.masterKey = decoded
			return s.masterKey, nil
		}
	} else if !errors.Is(err, oskeyring.ErrNotFound) {
		return nil, fmt.Errorf("OS credential manager unavailable: %w", err)
	}

	// First run: generate a fresh 256-bit master key and store it in the OS credential manager.
	newKey := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, newKey); err != nil {
		return nil, fmt.Errorf("generate master key: %w", err)
	}
	if err := oskeyring.Set(keyringServiceName, masterKeyAccount, hex.EncodeToString(newKey)); err != nil {
		return nil, fmt.Errorf("save master key to OS credential manager: %w", err)
	}
	s.masterKey = newKey
	return s.masterKey, nil
}

func (s *Store) encryptLocked(plaintext string) (string, error) {
	key, err := s.getMasterKeyLocked()
	if err != nil {
		return "", err
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}

	ciphertext := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return base64.StdEncoding.EncodeToString(ciphertext), nil
}

func (s *Store) decryptLocked(encoded string) (string, error) {
	key, err := s.getMasterKeyLocked()
	if err != nil {
		return "", err
	}

	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", err
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(raw) < gcm.NonceSize() {
		return "", errors.New("corrupted ciphertext")
	}

	nonce, ciphertext := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

func (s *Store) readEncryptedMapLocked(filename string) map[string]string {
	data, err := os.ReadFile(filepath.Join(s.dir, filename))
	if err != nil {
		return make(map[string]string)
	}
	var m map[string]string
	if err := json.Unmarshal(data, &m); err != nil || m == nil {
		return make(map[string]string)
	}
	return m
}

func (s *Store) writeEncryptedMapLocked(filename string, m map[string]string) error {
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(s.dir, filename), raw, 0o600)
}

func validateAPIKey(key string) string {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return "API key must be a non-empty string"
	}
	if len(trimmed) < 10 {
		return "API key is too short (minimum 10 characters)"
	}
	if len(trimmed) > 512 {
		return "API key is too long (maximum 512 characters)"
	}
	if !validKeyRegex.MatchString(trimmed) {
		return "API key contains invalid characters"
	}
	return ""
}

func maskKey(key string) string {
	if len(key) > 4 {
		return "••••" + key[len(key)-4:]
	}
	return "••••"
}
