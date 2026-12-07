package api

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	"most/core/secrets"
)

const (
	archiveExportKey = "mux.archive.export.v1"
	archiveImportKey = "mux.archive.import.v1"
	archiveOriginKey = "mux.archive.origin.v1"
)

var errArchiveSecureStore = errors.New("Protected archive key storage is unavailable")
var errArchiveInvalidKey = errors.New("Invalid archive encryption key")

type archiveKeyStatus struct {
	Configured bool   `json:"configured"`
	KeyID      string `json:"key_id,omitempty"`
}

func archiveKeyInfo(key string) archiveKeyStatus {
	if key == "" {
		return archiveKeyStatus{}
	}
	sum := sha256.Sum256([]byte(key))
	return archiveKeyStatus{Configured: true, KeyID: hex.EncodeToString(sum[:16])}
}

func normalizeArchiveKey(key string) (string, error) {
	key = strings.TrimSpace(key)
	bytes, err := base64.RawURLEncoding.Strict().DecodeString(key)
	defer clear(bytes)
	if err != nil || len(bytes) != 32 || base64.RawURLEncoding.EncodeToString(bytes) != key {
		return "", errArchiveInvalidKey
	}
	return key, nil
}

func (c *Core) protectedArchiveStore() (secrets.Store, error) {
	switch c.secrets.(type) {
	case *secrets.EncryptedFileStore, *secrets.Memory:
		return c.secrets, nil
	default:
		return nil, errArchiveSecureStore
	}
}

// The caller holds archiveMu across a read/generate/store sequence.
func readArchiveKey(st secrets.Store, name string, generate bool) (string, error) {
	key, err := st.Get(name)
	if !errors.Is(err, secrets.ErrNotFound) {
		return key, err
	}
	if !generate {
		return "", nil
	}
	return replaceArchiveKey(st, name)
}

func replaceArchiveKey(st secrets.Store, name string) (string, error) {
	var entropy [32]byte
	defer clear(entropy[:])
	if _, err := rand.Read(entropy[:]); err != nil {
		return "", err
	}
	key := base64.RawURLEncoding.EncodeToString(entropy[:])
	if err := st.Put(name, key); err != nil {
		return "", err
	}
	return key, nil
}

func (c *Core) handleArchiveKey(method string, raw json.RawMessage) (any, error) {
	c.archiveMu.Lock()
	defer c.archiveMu.Unlock()
	st, err := c.protectedArchiveStore()
	if err != nil {
		return nil, err
	}
	switch method {
	case "archive.key.status", "archive.import_key.status":
		name := archiveExportKey
		if method == "archive.import_key.status" {
			name = archiveImportKey
		}
		key, err := readArchiveKey(st, name, false)
		return archiveKeyInfo(key), err
	case "archive.key.reveal":
		key, err := readArchiveKey(st, archiveExportKey, true)
		if err != nil {
			return nil, err
		}
		return map[string]string{"encryption_key": key, "key_id": archiveKeyInfo(key).KeyID}, nil
	case "archive.key.rotate":
		key, err := replaceArchiveKey(st, archiveExportKey)
		if err != nil {
			return nil, err
		}
		return map[string]string{"key_id": archiveKeyInfo(key).KeyID}, nil
	case "archive.import_key.set":
		var params struct {
			Key json.RawMessage `json:"encryption_key"`
		}
		if err := json.Unmarshal(raw, &params); err != nil || len(params.Key) == 0 {
			return nil, errArchiveInvalidKey
		}
		if string(params.Key) == "null" {
			return archiveKeyStatus{}, st.Delete(archiveImportKey)
		}
		var value string
		if err := json.Unmarshal(params.Key, &value); err != nil {
			return nil, errArchiveInvalidKey
		}
		key, err := normalizeArchiveKey(value)
		if err != nil {
			return nil, err
		}
		if err = st.Put(archiveImportKey, key); err != nil {
			return nil, err
		}
		return archiveKeyInfo(key), nil
	}
	return nil, errArchiveInvalidKey
}
