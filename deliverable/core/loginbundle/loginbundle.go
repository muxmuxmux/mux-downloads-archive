// Package loginbundle writes and reads the opt-in sign-in file that moves a phone's copyable
// sign-ins to another device (data-exports.md "Sign-ins between devices").
//
// The file is separate from the Mux archive. Its payload is sealed with XChaCha20-Poly1305 under a
// key derived from the user's passphrase by Argon2id. The header is the AEAD's associated data, so
// the export ID, expiry and archive digest it carries cannot be changed without failing to open.
package loginbundle

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/chacha20poly1305"
)

// Magic starts every sign-in file.
const Magic = "MUX-LOGINS/1\n"

// Version is the only payload layout this package writes and reads.
const Version = 1

// DefaultTTL is how long a new sign-in file stays importable.
const DefaultTTL = 24 * time.Hour

// MinPassphrase is the shortest accepted passphrase, in characters.
const MinPassphrase = 12

const (
	argonTime    = 3
	argonMemory  = 64 * 1024 // KiB
	argonThreads = 4
	saltLen      = 16
	maxHeader    = 4 << 10
	maxFile      = 4 << 20
	// Bounds that keep an untrusted header from asking for unbounded work.
	maxArgonTime   = 10
	maxArgonMemory = 256 * 1024
)

var (
	// ErrFormat means the bytes are not a sign-in file this version can read.
	ErrFormat = errors.New("this is not a Mux sign-in file, or it is damaged")
	// ErrPassphrase means the passphrase is wrong or the file was altered.
	ErrPassphrase = errors.New("the passphrase is wrong, or the sign-in file was changed")
	// ErrExpired means the file's import window has passed.
	ErrExpired = errors.New("this sign-in file has expired; export a new one from the phone")
	// ErrWeakPassphrase rejects a passphrase shorter than MinPassphrase.
	ErrWeakPassphrase = fmt.Errorf("use a passphrase of at least %d characters", MinPassphrase)
	// ErrArchive means the file belongs to a different export than the reviewed archive.
	ErrArchive = errors.New("this sign-in file was exported with a different Mux archive")
)

// KDF names the passphrase key derivation and its parameters.
type KDF struct {
	Name      string `json:"name"`
	Time      uint32 `json:"time"`
	MemoryKiB uint32 `json:"memory_kib"`
	Threads   uint8  `json:"threads"`
	Salt      []byte `json:"salt"`
}

// Header is the authenticated, unencrypted part of a sign-in file. It holds no secret.
type Header struct {
	Version       int    `json:"version"`
	ExportID      string `json:"export_id"`
	CreatedMs     int64  `json:"created_ms"`
	ExpiresMs     int64  `json:"expires_ms"`
	ArchiveDigest string `json:"archive_digest"`
	KDF           KDF    `json:"kdf"`
	Nonce         []byte `json:"nonce"`
}

// Secret is a credential value. Printing it with fmt shows a placeholder; only JSON encoding, used
// for the sealed payload, carries the value.
type Secret string

func (Secret) String() string   { return "[redacted]" }
func (Secret) GoString() string { return "[redacted]" }

// Entry is one copied sign-in. Kind selects how the receiving device verifies and restores it.
type Entry struct {
	Kind    Kind              `json:"kind"`
	Network string            `json:"network"`
	Account string            `json:"account,omitempty"`
	Label   string            `json:"label,omitempty"`
	Values  map[string]Secret `json:"values"`
}

func (e Entry) String() string {
	return fmt.Sprintf("loginbundle.Entry{%s %s %s}", e.Kind, e.Network, e.Account)
}
func (e Entry) GoString() string { return e.String() }

// Other is an account the file does not copy, so the receiving device can show what still needs
// to be linked or signed in again. It holds no secret.
type Other struct {
	Network   string    `json:"network"`
	Account   string    `json:"account,omitempty"`
	Label     string    `json:"label,omitempty"`
	Treatment Treatment `json:"treatment"`
}

// Payload is the sealed content.
type Payload struct {
	Entries []Entry `json:"entries"`
	Others  []Other `json:"others"`
}

// Options are the parts of a new file chosen by the caller.
type Options struct {
	Passphrase    string
	ArchiveDigest string
	Now           time.Time
	TTL           time.Duration
	// Fast lowers the KDF cost for tests only.
	Fast bool
}

// Seal writes a new sign-in file for p.
func Seal(p Payload, o Options) ([]byte, Header, error) {
	if utf8.RuneCountInString(o.Passphrase) < MinPassphrase {
		return nil, Header{}, ErrWeakPassphrase
	}
	if !validDigest(o.ArchiveDigest) {
		return nil, Header{}, errors.New("the archive digest is missing")
	}
	if o.TTL <= 0 {
		o.TTL = DefaultTTL
	}
	id := make([]byte, 16)
	salt := make([]byte, saltLen)
	nonce := make([]byte, chacha20poly1305.NonceSizeX)
	for _, b := range [][]byte{id, salt, nonce} {
		if _, err := io.ReadFull(rand.Reader, b); err != nil {
			return nil, Header{}, err
		}
	}
	kdf := KDF{Name: "argon2id", Time: argonTime, MemoryKiB: argonMemory, Threads: argonThreads, Salt: salt}
	if o.Fast {
		kdf.Time, kdf.MemoryKiB, kdf.Threads = 1, 64, 1
	}
	h := Header{
		Version: Version, ExportID: hex.EncodeToString(id),
		CreatedMs: o.Now.UnixMilli(), ExpiresMs: o.Now.Add(o.TTL).UnixMilli(),
		ArchiveDigest: o.ArchiveDigest, KDF: kdf, Nonce: nonce,
	}
	hb, err := json.Marshal(h)
	if err != nil {
		return nil, Header{}, err
	}
	plain, err := json.Marshal(p)
	if err != nil {
		return nil, Header{}, err
	}
	defer wipe(plain)
	aead, err := newAEAD(o.Passphrase, kdf)
	if err != nil {
		return nil, Header{}, err
	}
	prefix := framePrefix(hb)
	out := aead.Seal(prefix, nonce, plain, prefix)
	return out, h, nil
}

// ReadHeader parses a file's header without the passphrase. Its values are not authenticated
// until Open succeeds.
func ReadHeader(data []byte) (Header, []byte, []byte, error) {
	if len(data) > maxFile || !bytes.HasPrefix(data, []byte(Magic)) {
		return Header{}, nil, nil, ErrFormat
	}
	rest := data[len(Magic):]
	if len(rest) < 4 {
		return Header{}, nil, nil, ErrFormat
	}
	n := binary.BigEndian.Uint32(rest)
	if n == 0 || n > maxHeader || int(n) > len(rest)-4 {
		return Header{}, nil, nil, ErrFormat
	}
	hb := rest[4 : 4+n]
	var h Header
	dec := json.NewDecoder(bytes.NewReader(hb))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&h); err != nil {
		return Header{}, nil, nil, ErrFormat
	}
	k := h.KDF
	if h.Version != Version || k.Name != "argon2id" || len(k.Salt) != saltLen ||
		k.Time == 0 || k.Time > maxArgonTime || k.MemoryKiB == 0 || k.MemoryKiB > maxArgonMemory ||
		k.Threads == 0 || len(h.Nonce) != chacha20poly1305.NonceSizeX ||
		len(h.ExportID) != 32 || !validDigest(h.ArchiveDigest) {
		return Header{}, nil, nil, ErrFormat
	}
	prefix := data[:len(Magic)+4+int(n)]
	return h, prefix, rest[4+n:], nil
}

// Open checks the passphrase, the archive the file belongs to and its expiry, and returns the
// payload. archiveDigest is the digest of the archive the user reviewed.
func Open(data []byte, passphrase, archiveDigest string, now time.Time) (Header, Payload, error) {
	h, prefix, sealed, err := ReadHeader(data)
	if err != nil {
		return Header{}, Payload{}, err
	}
	aead, err := newAEAD(passphrase, h.KDF)
	if err != nil {
		return Header{}, Payload{}, err
	}
	plain, err := aead.Open(nil, h.Nonce, sealed, prefix)
	if err != nil {
		return Header{}, Payload{}, ErrPassphrase
	}
	defer wipe(plain)
	// Checked only once authenticated, so an altered header cannot pass as a different error.
	if h.ArchiveDigest != archiveDigest {
		return h, Payload{}, ErrArchive
	}
	if now.UnixMilli() >= h.ExpiresMs || now.UnixMilli() < h.CreatedMs-int64(10*time.Minute/time.Millisecond) {
		return h, Payload{}, ErrExpired
	}
	var p Payload
	if err = json.Unmarshal(plain, &p); err != nil {
		return h, Payload{}, ErrFormat
	}
	return h, p, nil
}

func framePrefix(hb []byte) []byte {
	prefix := make([]byte, 0, len(Magic)+4+len(hb))
	prefix = append(prefix, Magic...)
	prefix = binary.BigEndian.AppendUint32(prefix, uint32(len(hb)))
	return append(prefix, hb...)
}

func newAEAD(passphrase string, k KDF) (interface {
	Seal(dst, nonce, plaintext, additionalData []byte) []byte
	Open(dst, nonce, ciphertext, additionalData []byte) ([]byte, error)
}, error) {
	key := argon2.IDKey([]byte(passphrase), k.Salt, k.Time, k.MemoryKiB, k.Threads, chacha20poly1305.KeySize)
	defer wipe(key)
	return chacha20poly1305.NewX(key)
}

func validDigest(d string) bool {
	if len(d) != 64 {
		return false
	}
	_, err := hex.DecodeString(d)
	return err == nil
}

func wipe(b []byte) {
	for i := range b {
		b[i] = 0
	}
}
