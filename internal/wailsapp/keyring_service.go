package wailsapp

import "compile-sidecar/internal/keyring"

type KeyringService struct {
	store *keyring.Store
}

func NewKeyringService(store *keyring.Store) *KeyringService {
	return &KeyringService{store: store}
}

func (s *KeyringService) ServiceShutdown() error {
	s.store.ClearMemory()
	return nil
}

func (s *KeyringService) SaveAPIKey(provider, key string) keyring.SaveKeyResult {
	return s.store.SaveAPIKey(provider, key)
}

func (s *KeyringService) GetAllKeys() map[string]keyring.KeyStatus {
	return s.store.GetAllKeys()
}

func (s *KeyringService) DeleteAPIKey(provider string) keyring.DeleteKeyResult {
	return s.store.DeleteAPIKey(provider)
}

func (s *KeyringService) SaveAuthToken(key, value string) keyring.AuthResult {
	return s.store.SaveAuthToken(key, value)
}

func (s *KeyringService) GetAuthToken(key string) keyring.AuthTokenResult {
	return s.store.GetAuthToken(key)
}

func (s *KeyringService) DeleteAuthToken(key string) keyring.AuthResult {
	return s.store.DeleteAuthToken(key)
}

func (s *KeyringService) GetCustomConfig() map[string]any {
	return s.store.GetCustomConfig()
}

func (s *KeyringService) SaveCustomConfig(config map[string]any) bool {
	return s.store.SaveCustomConfig(config)
}
