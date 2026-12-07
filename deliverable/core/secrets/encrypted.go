package secrets

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// encryptedMagic starts every encrypted store file, so a format change can be told apart later.
const encryptedMagic = "most-secrets-v1\n"

// EncryptedFileStore keeps secrets in one file encrypted with AES-256-GCM. Its 32-byte key comes
// from the platform and is handed over in memory: on Android a random data key wrapped by a Keystore
// key, on the Mac a random data key held in the login Keychain (data-model.md, "Secrets").
type EncryptedFileStore struct {
	path string
	aead cipher.AEAD
	mu   sync.Mutex
}

// NewEncryptedFileStore uses path with key, which must be 32 bytes.
func NewEncryptedFileStore(path string, key []byte) (*EncryptedFileStore, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("secret store key must be 32 bytes, got %d", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	return &EncryptedFileStore{path: path, aead: aead}, nil
}

// ErrUnreadable means the file exists but cannot be decrypted with this key.
var ErrUnreadable = errors.New("secret store cannot be decrypted with this key")

func (f *EncryptedFileStore) load() (map[string]string, error) {
	data, err := os.ReadFile(f.path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}, nil
	} else if err != nil {
		return nil, err
	}
	ns := f.aead.NonceSize()
	if len(data) < len(encryptedMagic)+ns || string(data[:len(encryptedMagic)]) != encryptedMagic {
		return nil, ErrUnreadable
	}
	data = data[len(encryptedMagic):]
	plain, err := f.aead.Open(nil, data[:ns], data[ns:], []byte(encryptedMagic))
	if err != nil {
		return nil, ErrUnreadable
	}
	m := map[string]string{}
	if err = json.Unmarshal(plain, &m); err != nil {
		return nil, err
	}
	return m, nil
}

func (f *EncryptedFileStore) save(m map[string]string) error {
	plain, err := json.Marshal(m)
	if err != nil {
		return err
	}
	nonce := make([]byte, f.aead.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return err
	}
	out := append([]byte(encryptedMagic), nonce...)
	out = f.aead.Seal(out, nonce, plain, []byte(encryptedMagic))
	tmp := f.path + ".tmp"
	if err = writeSynced(tmp, out); err != nil {
		return err
	}
	return os.Rename(tmp, f.path)
}

func writeSynced(path string, data []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err = file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err = file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

func (f *EncryptedFileStore) Get(key string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m, err := f.load()
	if err != nil {
		return "", err
	}
	v, ok := m[key]
	if !ok {
		return "", ErrNotFound
	}
	return v, nil
}

func (f *EncryptedFileStore) Put(key, value string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	m, err := f.load()
	if err != nil {
		return err
	}
	m[key] = value
	return f.save(m)
}

func (f *EncryptedFileStore) Delete(key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	m, err := f.load()
	if err != nil {
		return err
	}
	if _, ok := m[key]; !ok {
		return nil
	}
	delete(m, key)
	return f.save(m)
}

// Open returns the secret store in dataDir. With a key it is the encrypted store (secrets.enc),
// into which a plaintext secrets.json is migrated first; without one it is the plaintext file
// store. notes receives what the migration did, for the log; it never carries secret values.
func Open(dataDir string, key []byte, notes func(msg string)) (Store, error) {
	if notes == nil {
		notes = func(string) {}
	}
	plainPath := filepath.Join(dataDir, "secrets.json")
	if len(key) == 0 {
		return NewFileStore(plainPath)
	}
	enc, err := NewEncryptedFileStore(filepath.Join(dataDir, "secrets.enc"), key)
	if err != nil {
		return nil, err
	}
	enc.mu.Lock()
	_, err = enc.load()
	enc.mu.Unlock()
	if errors.Is(err, ErrUnreadable) {
		// The key changed (for example the Keystore key is gone). Keep the old file aside rather
		// than overwriting it, and start empty.
		aside := enc.path + ".unreadable-" + time.Now().UTC().Format("20060102T150405")
		if rerr := os.Rename(enc.path, aside); rerr != nil {
			return nil, fmt.Errorf("secret store is unreadable and could not be moved aside: %w", rerr)
		}
		notes("The encrypted secret store could not be decrypted with this key; kept it as " + filepath.Base(aside) + " and started an empty one")
	} else if err != nil {
		return nil, err
	}
	if err = migratePlain(plainPath, enc); err != nil {
		// The plaintext file stays, so nothing is lost; the next start tries again.
		notes("Moving secrets.json into the encrypted store failed: " + err.Error())
		return nil, err
	}
	return enc, nil
}

// migratePlain merges every secret from the plaintext file, and any entry found only in a leftover
// secrets.json.tmp from an unfinished write, into the encrypted store in one atomic write. A fresh
// store decrypts the result from disk and must hold every value unchanged; only then are the
// plaintext files overwritten and deleted. On any failure the plaintext files stay for the next
// start.
func migratePlain(plainPath string, enc *EncryptedFileStore) error {
	tmpPath := plainPath + ".tmp"
	plain, plainFound, err := readPlain(plainPath)
	if err != nil {
		return err
	}
	leftover, tmpFound, err := readPlain(tmpPath)
	if err != nil {
		return fmt.Errorf("leftover %s: %w", filepath.Base(tmpPath), err)
	}
	if !plainFound && !tmpFound {
		return nil
	}
	values := make(map[string]string, len(plain)+len(leftover))
	for k, v := range leftover {
		values[k] = v
	}
	// The committed plaintext file wins over an unfinished write.
	for k, v := range plain {
		values[k] = v
	}
	enc.mu.Lock()
	merged, err := enc.load()
	if err == nil {
		for k, v := range values {
			merged[k] = v
		}
		err = enc.save(merged)
	}
	enc.mu.Unlock()
	if err != nil {
		return err
	}
	if err = verifyOnDisk(enc, values); err != nil {
		return err
	}
	// The leftover goes first: if deleting it fails, the committed file still decides the next
	// attempt.
	for _, path := range []string{tmpPath, plainPath} {
		if err = wipe(path); err != nil {
			return err
		}
	}
	return nil
}

// readPlain reads a plaintext store file; a missing file reads as empty and not found.
func readPlain(path string) (map[string]string, bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	} else if err != nil {
		return nil, false, err
	}
	if !info.Mode().IsRegular() {
		return nil, true, fmt.Errorf("%s is not a regular file", filepath.Base(path))
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, true, err
	}
	if !bytes.ContainsFunc(data, func(r rune) bool { return r != 0 }) {
		// Empty, or already overwritten by an interrupted wipe: nothing left to move.
		return map[string]string{}, true, nil
	}
	m := map[string]string{}
	if err = json.Unmarshal(data, &m); err != nil {
		return nil, true, fmt.Errorf("%s is not a valid secret file", filepath.Base(path))
	}
	return m, true, nil
}

// verifyOnDisk decrypts the store file again with a fresh store and checks every value.
func verifyOnDisk(enc *EncryptedFileStore, values map[string]string) error {
	fresh := &EncryptedFileStore{path: enc.path, aead: enc.aead}
	got, err := fresh.load()
	if err != nil {
		return fmt.Errorf("read back: %w", err)
	}
	for k, v := range values {
		if have, ok := got[k]; !ok {
			return fmt.Errorf("read back %s: missing", k)
		} else if have != v {
			return fmt.Errorf("read back %s: value differs", k)
		}
	}
	return nil
}

// wipe overwrites a plaintext file with zeros, syncs it and deletes it. A copy-on-write file
// system may keep the old blocks, which the disk's own encryption then protects.
func wipe(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if info.Mode().IsRegular() {
		file, err := os.OpenFile(path, os.O_WRONLY, 0)
		if err != nil {
			return err
		}
		_, werr := file.Write(make([]byte, info.Size()))
		if werr == nil {
			werr = file.Sync()
		}
		if cerr := file.Close(); werr == nil {
			werr = cerr
		}
		if werr != nil {
			return werr
		}
	}
	return os.Remove(path)
}

// Move writes every value into dst and verifies each one reads back unchanged.
func Move(dst Store, values map[string]string) error {
	for k, v := range values {
		if err := dst.Put(k, v); err != nil {
			return fmt.Errorf("write %s: %w", k, err)
		}
	}
	for k, v := range values {
		got, err := dst.Get(k)
		if err != nil {
			return fmt.Errorf("read back %s: %w", k, err)
		} else if got != v {
			return fmt.Errorf("read back %s: value differs", k)
		}
	}
	return nil
}
