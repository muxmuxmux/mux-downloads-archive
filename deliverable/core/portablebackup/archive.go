// Package portablebackup handles private staging and the portable snapshot
// document formats. Live-store replacement belongs to the host.
package portablebackup

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"filippo.io/age"
)

const (
	formatVersion    = 1
	manifestName     = "manifest.json"
	photoScope       = "google-photos-and-preferences"
	maxManifestBytes = 32 << 20
	maxEntries       = 200_000
	workFactor       = 15 // The code has 256 bits of randomness. Bound phone memory and untrusted input.
)

var errInvalid = errors.New("invalid portable backup")
var errCode = errors.New("invalid backup recovery code")
var errSpace = errors.New("insufficient space for a portable backup")

var ErrArchiveIntegrity = fmt.Errorf("archive content failed integrity verification: %w", errInvalid)
var ErrUnifiedTooLarge = errors.New("archive exceeds the supported size")

type entry struct {
	Name   string `json:"name"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

type manifest struct {
	Version int              `json:"version"`
	Schema  int              `json:"schema"`
	Scope   string           `json:"scope"`
	Bytes   int64            `json:"bytes"`
	Files   []entry          `json:"files"`
	Unified *UnifiedManifest `json:"unified,omitempty"`
}

func recoveryCode() (string, error) {
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(secret[:]), nil
}

func canonicalCode(code string) (string, error) {
	code = strings.TrimSpace(code)
	key, err := base64.RawURLEncoding.Strict().DecodeString(code)
	if err != nil || len(key) != 32 || base64.RawURLEncoding.EncodeToString(key) != code {
		return "", errCode
	}
	return code, nil
}

func allowed(scope, name string) bool {
	switch name {
	case unifiedDB:
		return scope == unifiedScope
	case "settings.json":
		return scope == photoScope || scope == unifiedScope
	case "most.db":
		return scope == photoScope
	case historyIndexName:
		return scope == historyScope
	}
	bucket, digest, ok := strings.Cut(strings.TrimPrefix(name, "blobs/"), "/")
	return strings.HasPrefix(name, "blobs/") && ok && isDigest(digest) && bucket == digest[:2]
}

func isDigest(text string) bool {
	raw, err := hex.DecodeString(text)
	return err == nil && len(raw) == sha256.Size && hex.EncodeToString(raw) == text
}

func validateManifest(m manifest, space int64) error {
	if m.Version != formatVersion || (m.Scope != photoScope && m.Scope != historyScope && m.Scope != unifiedScope) || m.Schema < 1 || len(m.Files) == 0 || len(m.Files) > maxEntries || m.Bytes < 0 {
		return errInvalid
	}
	if m.Scope == unifiedScope {
		if m.Unified == nil || !m.Unified.valid() || m.Schema != m.Unified.Version || !validOrigin(m) {
			return errInvalid
		}
		if m.Bytes > maxUnifiedBytes {
			return ErrUnifiedTooLarge
		}
	} else if m.Unified != nil {
		return errInvalid
	}
	if m.Bytes > space || (m.Scope == historyScope && m.Bytes > maxHistoryBytes) {
		return errSpace
	}
	var sum int64
	var index bool
	previous := ""
	for _, file := range m.Files {
		if m.Scope == unifiedScope && file.Bytes > MaxPortableEntryBytes {
			return ErrUnifiedTooLarge
		}
		if !allowed(m.Scope, file.Name) || file.Name <= previous || !isDigest(file.SHA256) ||
			file.Bytes < 0 || file.Bytes > m.Bytes-sum || (file.Name == historyIndexName && file.Bytes > maxHistoryIndex) {
			return errInvalid
		}
		if strings.HasPrefix(file.Name, "blobs/") &&
			(path.Base(file.Name) != file.SHA256 || (m.Scope == historyScope && file.Bytes == 0)) {
			return errInvalid
		}
		previous = file.Name
		sum += file.Bytes
		index = index || (m.Scope == unifiedScope && file.Name == unifiedDB) || (m.Scope == photoScope && file.Name == "most.db") || (m.Scope == historyScope && file.Name == historyIndexName)
	}
	if sum != m.Bytes || !index {
		return errInvalid
	}
	return nil
}

type cancelReader struct {
	ctx context.Context
	src io.Reader
}

func (r cancelReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.src.Read(p)
}

// writeArchive takes only a private, already prepared snapshot. The caller
// publishes success after closing and verifying its destination document.
func writeArchive(ctx context.Context, dst io.Writer, root *os.Root, m manifest, code string) error {
	if err := validateManifest(m, m.Bytes); err != nil {
		return err
	}
	metadata, err := json.Marshal(m)
	if err != nil || len(metadata) > maxManifestBytes {
		return errInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if output, ok := dst.(*os.File); ok && m.Scope == unifiedScope {
		plainBytes := int64(tarBlockSize+len(metadata)) + unifiedTarRemainder(int64(len(metadata)), m.Files)
		if err := requireArchiveSpace(filepath.Dir(output.Name()), plainBytes); err != nil {
			return err
		}
	}
	var closeEnvelope func() error
	if m.Unified != nil && !m.Unified.Encrypted {
		if code != "" {
			return errCode
		}
		if _, err = io.WriteString(dst, unifiedPlainMagic); err != nil {
			return err
		}
		closeEnvelope = func() error { return nil }
	} else {
		code, err = canonicalCode(code)
		if err != nil {
			return err
		}
		recipient, err := age.NewScryptRecipient(code)
		if err != nil {
			return errCode
		}
		recipient.SetWorkFactor(workFactor)
		encrypted, err := age.Encrypt(dst, recipient)
		if err != nil {
			return err
		}
		dst, closeEnvelope = encrypted, encrypted.Close
	}
	tw := tar.NewWriter(dst)
	header := func(name string, size int64) error {
		return tw.WriteHeader(&tar.Header{Name: name, Size: size, Mode: 0o600, Format: tar.FormatUSTAR, Typeflag: tar.TypeReg})
	}
	if err = header(manifestName, int64(len(metadata))); err != nil {
		return err
	}
	if _, err = tw.Write(metadata); err != nil {
		return err
	}
	for _, file := range m.Files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err = header(file.Name, file.Bytes); err != nil {
			return err
		}
		if err = writeEntry(ctx, tw, root, file); err != nil {
			return err
		}
	}
	if err = tw.Close(); err != nil {
		return err
	}
	return closeEnvelope()
}

func writeEntry(ctx context.Context, dst io.Writer, root *os.Root, entry entry) error {
	info, err := root.Lstat(entry.Name)
	if err != nil || !info.Mode().IsRegular() || info.Size() != entry.Bytes {
		return errInvalid
	}
	file, err := root.Open(entry.Name)
	if err != nil {
		return errInvalid
	}
	defer file.Close()
	return copyEntry(ctx, dst, file, entry, true)
}

func copyEntry(ctx context.Context, dst io.Writer, src io.Reader, entry entry, requireEOF bool) error {
	digest := sha256.New()
	input := cancelReader{ctx, src}
	if _, err := io.CopyN(io.MultiWriter(dst, digest), input, entry.Bytes); err != nil {
		return err
	}
	if requireEOF {
		if err := endOfStream(input); err != nil {
			return err
		}
	}
	if hex.EncodeToString(digest.Sum(nil)) != entry.SHA256 {
		return ErrArchiveIntegrity
	}
	return nil
}

func endOfStream(r io.Reader) error {
	var extra [1]byte
	n, err := io.ReadFull(r, extra[:])
	if n == 0 && errors.Is(err, io.EOF) {
		return nil
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return errInvalid
}

// stageArchive extracts into a newly created private sibling of the live store.
// The returned name is usable for further validation only, never for live swap
// until the portable database policy and lifecycle checks have also passed.
func stageArchive(ctx context.Context, src io.Reader, parent, code string, space int64, scope string) (stage string, m manifest, err error) {
	return stageArchiveWithManifest(ctx, src, parent, code, space, scope, nil)
}

func stageArchiveWithManifest(ctx context.Context, src io.Reader, parent, code string, space int64, scope string, report func(manifest) error) (stage string, m manifest, err error) {
	var plain io.Reader
	var encodedLimit *io.LimitedReader
	encrypted := true
	if scope == unifiedScope {
		encodedLimit = &io.LimitedReader{R: cancelReader{ctx, src}, N: maxUnifiedStream + 1}
		input := bufio.NewReader(encodedLimit)
		const ageMagic = "age-encryption.org/v1\n"
		prefix, readErr := input.Peek(max(len(unifiedPlainMagic), len(ageMagic)) + 1)
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return "", m, readErr
		}
		switch {
		case len(prefix) == 0:
			return "", m, ErrUnifiedEmpty
		case bytes.HasPrefix(prefix, []byte(unifiedPlainMagic)) && len(prefix) > len(unifiedPlainMagic):
			if code != "" {
				return "", m, errCode
			}
			_, _ = input.Discard(len(unifiedPlainMagic))
			plain, encrypted = input, false
		case bytes.HasPrefix(prefix, []byte(ageMagic)) && len(prefix) > len(ageMagic):
			if code == "" {
				return "", m, ErrUnifiedCodeRequired
			}
		case bytes.HasPrefix([]byte(unifiedPlainMagic), prefix) || bytes.HasPrefix([]byte(ageMagic), prefix):
			return "", m, ErrUnifiedIncomplete
		default:
			return "", m, ErrUnifiedUnsupported
		}
		src = input
	}
	if encrypted {
		code, err = canonicalCode(code)
		if err != nil {
			return "", m, err
		}
		identity, err := age.NewScryptIdentity(code)
		if err != nil {
			return "", m, errCode
		}
		identity.SetMaxWorkFactor(workFactor)
		plain, err = age.Decrypt(cancelReader{ctx, src}, identity)
		if err != nil {
			if ctx.Err() != nil {
				return "", m, ctx.Err()
			}
			var noIdentity *age.NoIdentityMatchError
			if scope == unifiedScope && errors.As(err, &noIdentity) {
				return "", m, ErrUnifiedWrongKey
			}
			return "", m, errInvalid
		}
	}
	var framing *io.LimitedReader
	if scope == unifiedScope {
		framing = &io.LimitedReader{R: plain, N: maxManifestBytes + tarBlockSize}
	}
	var tarInput io.Reader = plain
	if framing != nil {
		tarInput = framing
	}
	reader := tar.NewReader(tarInput)
	m, err = readManifest(reader, space, scope)
	if err != nil {
		return "", m, err
	}
	if m.Unified != nil && m.Unified.Encrypted != encrypted {
		return "", m, errInvalid
	}
	if framing != nil {
		manifestBytes := maxManifestBytes - framing.N
		framing.N = unifiedTarRemainder(manifestBytes, m.Files)
		if err = requireArchiveSpace(parent, m.Bytes); err != nil {
			return "", m, err
		}
	}

	if report != nil {
		if err = report(m); err != nil {
			return "", m, err
		}
	}
	dir, err := os.MkdirTemp(parent, ".most-restore-")
	if err != nil {
		return "", m, err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(dir)
		}
	}()
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", m, err
	}
	defer root.Close()
	for _, file := range m.Files {
		if err := ctx.Err(); err != nil {
			return "", m, err
		}
		h, err := reader.Next()
		if err != nil || !regularHeader(h, file.Name) || h.Size != file.Bytes {
			return "", m, errInvalid
		}
		if err = stageEntry(ctx, root, reader, file); err != nil {
			return "", m, err
		}
	}
	if _, err = reader.Next(); !errors.Is(err, io.EOF) {
		return "", m, errInvalid
	}
	if framing != nil && framing.N != 0 {
		return "", m, errInvalid
	}
	// Reading to the encrypted stream's EOF authenticates its final chunk,
	// even if the tar reader reached its own end marker earlier.
	if err = endOfStream(cancelReader{ctx, plain}); err != nil {
		return "", m, err
	}
	if encodedLimit != nil && encodedLimit.N == 0 {
		return "", m, ErrUnifiedTooLarge
	}
	return dir, m, nil
}

func regularHeader(h *tar.Header, name string) bool {
	return h != nil && h.Format == tar.FormatUSTAR && h.Typeflag == tar.TypeReg && h.Name == name
}

func readManifest(reader *tar.Reader, space int64, scope string) (m manifest, err error) {
	h, err := reader.Next()
	if err != nil || !regularHeader(h, manifestName) || h.Size <= 0 || h.Size > maxManifestBytes {
		return m, errInvalid
	}
	data, err := io.ReadAll(reader)
	if err != nil {
		return m, errInvalid
	}
	return parseManifest(data, space, scope)
}

func parseManifest(data []byte, space int64, scope string) (m manifest, err error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&m); err != nil {
		return m, errInvalid
	}
	// Only the canonical encoding emitted by most is valid. This also rejects
	// duplicate JSON keys and trailing data.
	canonical, err := json.Marshal(m)
	if err != nil || !bytes.Equal(canonical, data) {
		return m, errInvalid
	}
	if m.Scope != scope || (scope == photoScope && !supportsPhotoSchema(m.Schema)) ||
		(scope == historyScope && m.Schema != historySchema) {
		return m, errInvalid
	}
	return m, validateManifest(m, space)
}

func stageEntry(ctx context.Context, root *os.Root, reader io.Reader, entry entry) error {
	if parent := path.Dir(entry.Name); parent != "." {
		for _, dir := range []string{"blobs", parent} {
			if err := root.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
				return err
			}
		}
	}
	file, err := root.OpenFile(entry.Name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer file.Close()
	if err = copyEntry(ctx, file, reader, entry, false); err != nil {
		return err
	}
	if err = file.Sync(); err != nil {
		return err
	}
	return file.Close()
}

// unifiedTarRemainder is safe after manifest validation: individual sizes and
// the entry count are bounded by USTAR and maxEntries, well below int64 overflow.
func unifiedTarRemainder(manifestBytes int64, files []entry) int64 {
	padding := func(size int64) int64 { return (tarBlockSize - size%tarBlockSize) % tarBlockSize }
	remaining := int64(2*tarBlockSize) + padding(manifestBytes)
	for _, file := range files {
		remaining += tarBlockSize + file.Bytes + padding(file.Bytes)
	}
	return remaining
}
