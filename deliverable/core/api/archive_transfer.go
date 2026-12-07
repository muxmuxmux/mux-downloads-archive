package api

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"most/core/portablebackup"
	"most/core/store"
)

var (
	errArchiveUnavailable   = errors.New("Archive file is unavailable")
	errArchiveTooLarge      = errors.New("Archive exceeds the supported size")
	errArchiveReviewExpired = errors.New("Archive review expired. Review the archive again.")
	errArchiveMismatch      = errors.New("Archive does not match the reviewed input")
)

type archiveTransferParams struct {
	Path               string                          `json:"path"`
	Key                string                          `json:"encryption_key"`
	UseStoredImportKey bool                            `json:"use_stored_import_key"`
	Selection          portablebackup.UnifiedSelection `json:"selection"`
	ProfileID          string                          `json:"profile_id"`
	Token              string                          `json:"token"`
	SHA256             string                          `json:"sha256"`
	Bytes              int64                           `json:"bytes"`
}

type archiveTransferPreview struct {
	Token       string                          `json:"token"`
	SHA256      string                          `json:"sha256"`
	SourceID    string                          `json:"source_id"`
	ProfileID   string                          `json:"profile_id"`
	ProfileName string                          `json:"profile_name"`
	Selection   portablebackup.UnifiedSelection `json:"selection"`
	Counts      map[string]int64                `json:"counts"`
	Unsupported map[string]int64                `json:"unsupported"`
	OwnOrigin   bool                            `json:"own_origin"`
}

type archiveTransferReview struct {
	preview archiveTransferPreview
	parent  string
	active  string
	receipt portablebackup.UnifiedInputReceipt
	expires time.Time
}

type archiveTransferDigest struct {
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

func archiveErrorCode(method string, err error) string {
	switch method {
	case "archive.current.preview", "archive.current.apply", "archive.current.export", "archive.current.verify_export",
		"archive.current.discard", "archive.key.status", "archive.key.reveal", "archive.key.rotate",
		"archive.import_key.set", "archive.import_key.status":
	default:
		return ""
	}
	switch {
	case err == nil:
		return ""
	case errors.Is(err, portablebackup.ErrUnifiedEmpty):
		return "archive_empty"
	case errors.Is(err, portablebackup.ErrUnifiedUnsupported):
		return "archive_unsupported"
	case errors.Is(err, portablebackup.ErrUnifiedIncomplete):
		return "archive_incomplete"
	case errors.Is(err, portablebackup.ErrUnifiedCodeRequired):
		return "archive_key_required"
	case errors.Is(err, portablebackup.ErrUnifiedWrongKey), errors.Is(err, errArchiveInvalidKey):
		return "archive_wrong_key"
	case errors.Is(err, store.ErrCurrentArchiveProfile):
		return "archive_wrong_profile"
	case errors.Is(err, errArchiveTooLarge), errors.Is(err, portablebackup.ErrUnifiedTooLarge):
		return "archive_too_large"
	case errors.Is(err, portablebackup.ErrArchiveSettingsTooLarge):
		return "archive_settings_too_large"
	case errors.Is(err, portablebackup.ErrArchiveWorkspaceFull), errors.Is(err, syscall.ENOSPC):
		return "archive_workspace_full"
	case errors.Is(err, portablebackup.ErrArchiveIntegrity):
		return "archive_integrity"
	case errors.Is(err, errArchiveReviewExpired):
		return "archive_review_expired"
	case errors.Is(err, errArchiveMismatch):
		return "archive_mismatch"
	case errors.Is(err, errArchiveUnavailable), errors.Is(err, errArchiveSecureStore),
		errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "archive_unavailable"
	default:
		return "archive_corrupt"
	}
}

func transferSelection(s portablebackup.UnifiedSelection) (portablebackup.UnifiedSelection, error) {
	if len(s.Networks) != 0 || len(s.Categories) > 3 {
		return s, store.ErrCurrentArchive
	}
	s.Networks = nil
	s.Categories = append([]string{}, s.Categories...)
	slices.Sort(s.Categories)
	for i, category := range s.Categories {
		if (category != "contacts" && category != "history" && category != "graph") ||
			(i > 0 && s.Categories[i-1] == category) {
			return s, store.ErrCurrentArchive
		}
	}
	return s, nil
}

func (c *Core) handleArchiveTransfer(method string, raw json.RawMessage) (any, error) {
	p, err := parse[archiveTransferParams](raw)
	if err != nil {
		return nil, err
	}
	c.archiveMu.Lock()
	defer c.archiveMu.Unlock()
	ctx := c.ctx
	for token, review := range c.archiveReviews {
		if time.Now().After(review.expires) {
			c.discardArchiveTransfer(token)
		}
	}
	switch method {
	case "archive.current.preview":
		return c.previewArchiveTransfer(ctx, p)
	case "archive.current.apply":
		return c.applyArchiveTransfer(ctx, p)
	case "archive.current.discard":
		c.discardArchiveTransfer(p.Token)
		return nil, nil
	case "archive.current.export":
		return c.exportArchiveTransfer(ctx, p.Path)
	case "archive.current.verify_export":
		if !store.ValidCurrentArchiveHash(p.SHA256) || p.Bytes <= 0 {
			return nil, errArchiveMismatch
		}
		return c.verifyArchiveTransfer(ctx, p.Path, archiveTransferDigest{p.SHA256, p.Bytes})
	}
	return nil, store.ErrCurrentArchive
}

func (c *Core) discardArchiveTransfer(token string) {
	if review := c.archiveReviews[token]; review != nil {
		_ = os.RemoveAll(review.parent)
		delete(c.archiveReviews, token)
	}
}

func (c *Core) archiveScratch() (string, error) {
	// The live app owns this cache root. Each operation owns only its own child.
	dir := filepath.Join(c.cfg.CacheDir, "archive-transfer")
	if !c.archiveScratchReady {
		if err := os.RemoveAll(dir); err != nil {
			return "", archiveWorkspaceError(err)
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", archiveWorkspaceError(err)
		}
		c.archiveScratchReady = true
	}
	path, err := os.MkdirTemp(dir, "transfer-")
	if err != nil {
		return "", archiveWorkspaceError(err)
	}
	return path, nil
}

func openArchiveTransfer(path string) (*os.File, error) {
	if !filepath.IsAbs(path) {
		return nil, errArchiveUnavailable
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, errArchiveUnavailable
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errArchiveUnavailable
	}
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		f.Close()
		return nil, errArchiveUnavailable
	}
	switch {
	case opened.Size() > portablebackup.MaxTransferBytes:
		err = errArchiveTooLarge
	case opened.Size() == 0:
		err = portablebackup.ErrUnifiedEmpty
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func (c *Core) importArchiveKey(f *os.File, p archiveTransferParams) (string, error) {
	const plainMagic = "MOST-PORTABLE-PLAIN/1\n"
	var header [len(plainMagic)]byte
	_, _ = f.ReadAt(header[:], 0)
	if string(header[:]) == plainMagic {
		return "", nil
	}
	if p.Key != "" {
		return normalizeArchiveKey(p.Key)
	}
	st, err := c.protectedArchiveStore()
	if err != nil {
		return "", err
	}
	name := archiveExportKey
	if p.UseStoredImportKey {
		name = archiveImportKey
	}
	return readArchiveKey(st, name, false)
}

func (c *Core) archiveOrigin(generate bool) (ed25519.PrivateKey, error) {
	st, err := c.protectedArchiveStore()
	if err != nil {
		return nil, err
	}
	value, err := readArchiveKey(st, archiveOriginKey, generate)
	if err != nil || value == "" {
		return nil, err
	}
	seed, err := base64.RawURLEncoding.DecodeString(value)
	defer clear(seed)
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errArchiveSecureStore
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

func (c *Core) previewArchiveTransfer(ctx context.Context, p archiveTransferParams) (any, error) {
	if len(c.archiveReviews) >= 2 {
		return nil, errArchiveUnavailable
	}
	if p.Key != "" && p.UseStoredImportKey {
		return nil, errArchiveInvalidKey
	}
	selection, err := transferSelection(p.Selection)
	if err != nil {
		return nil, err
	}
	active, profile, err := c.archiveTransferProfile(ctx, p.ProfileID)
	if err != nil {
		return nil, err
	}
	f, err := openArchiveTransfer(p.Path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	key, err := c.importArchiveKey(f, p)
	if err != nil {
		return nil, err
	}
	parent, err := c.archiveScratch()
	if err != nil {
		return nil, err
	}
	retained := false
	defer func() {
		if !retained {
			_ = os.RemoveAll(parent)
		}
	}()
	origin, originErr := c.archiveOrigin(false)
	staged, err := portablebackup.StageUnified(ctx, f, parent, key, nil)
	if p.UseStoredImportKey && origin != nil && (errors.Is(err, portablebackup.ErrUnifiedWrongKey) || errors.Is(err, portablebackup.ErrUnifiedCodeRequired)) {
		st, storageErr := c.protectedArchiveStore()
		if storageErr == nil {
			activeKey, storageErr := readArchiveKey(st, archiveExportKey, false)
			if storageErr == nil && activeKey != "" && activeKey != key {
				if _, seekErr := f.Seek(0, io.SeekStart); seekErr == nil {
					own, verifyErr := portablebackup.StageUnified(ctx, f, parent, activeKey, nil)
					if verifyErr == nil && own.Manifest.OriginID() == portablebackup.OriginID(origin) {
						staged, err = own, nil
					}
				}
			}
		}
	}
	if err != nil {
		return nil, err
	}
	if originErr != nil && !(errors.Is(originErr, errArchiveSecureStore) && !staged.Manifest.Encrypted) {
		return nil, originErr
	}
	defer clear(origin)
	if err != nil {
		return nil, err
	}
	review := archiveTransferReview{
		parent: parent, active: active, expires: time.Now().Add(30 * time.Minute),
		receipt: portablebackup.UnifiedInputReceipt{Digest: staged.Digest, Bytes: staged.Bytes, Encrypted: staged.Manifest.Encrypted},
		preview: archiveTransferPreview{
			Token: staged.StageToken, SHA256: staged.Digest, SourceID: staged.SourceID,
			ProfileID: profile.ID, ProfileName: profile.Name, Selection: selection,
			OwnOrigin: origin != nil && staged.Manifest.OriginID() == portablebackup.OriginID(origin),
		},
	}
	err = portablebackup.WithTransferArchive(ctx, parent, staged.StageToken, review.receipt, selection,
		func(preview portablebackup.CurrentArchivePreview, archive store.CurrentArchiveImport) error {
			review.preview.Counts = transferCounts(preview)
			if preview.ContactDecisions > 0 {
				conflicts, err := c.reads.ArchiveContactConflictCount(ctx, archive)
				if err != nil {
					return err
				}
				review.preview.Counts["contact_decision_conflicts"] = conflicts
			}
			review.preview.Unsupported = preview.Unsupported
			return nil
		})
	if err != nil {
		return nil, err
	}
	if c.archiveReviews == nil {
		c.archiveReviews = make(map[string]*archiveTransferReview)
	}
	c.archiveReviews[review.preview.Token] = &review
	retained = true
	return review.preview, nil
}

func transferCounts(preview portablebackup.CurrentArchivePreview) map[string]int64 {
	return map[string]int64{
		"contacts": preview.Contacts, "history": preview.Items, "graph": preview.GraphRows,
		"map": preview.MapRows, "accounts": preview.Accounts, "contact_decisions": preview.ContactDecisions,
	}
}

func (c *Core) applyArchiveTransfer(ctx context.Context, p archiveTransferParams) (any, error) {
	r := c.archiveReviews[p.Token]
	if r == nil {
		return nil, errArchiveReviewExpired
	}
	selection, err := transferSelection(p.Selection)
	if err != nil || p.SHA256 != r.preview.SHA256 || !slices.Equal(selection.Categories, r.preview.Selection.Categories) {
		return nil, errArchiveMismatch
	}
	if p.ProfileID != r.preview.ProfileID {
		return nil, store.ErrCurrentArchiveProfile
	}
	var result store.CurrentArchiveReceipt
	err = portablebackup.WithTransferArchive(ctx, r.parent, p.Token, r.receipt, selection,
		func(_ portablebackup.CurrentArchivePreview, archive store.CurrentArchiveImport) error {
			archive.ExpectedActiveProfile = r.active
			result, err = c.applyArchive(ctx, r.preview.ProfileID, archive)
			return err
		})
	if err != nil {
		return nil, err
	}
	c.discardArchiveTransfer(p.Token)
	added := map[string]int64{"contacts": result.ContactsAdded, "history": result.ItemsAdded, "graph": result.GraphRowsAdded, "accounts": result.AccountsAdded, "contact_decisions": result.ContactDecisionsAdded}
	skipped := map[string]int64{}
	for category, count := range added {
		skipped[category] = max(0, r.preview.Counts[category]-count)
	}
	return map[string]any{"sha256": p.SHA256, "source_id": r.preview.SourceID, "profile_id": p.ProfileID,
		"added": added, "skipped": skipped, "contact_decision_conflicts": result.ContactDecisionConflicts}, nil
}

func (c *Core) exportArchiveTransfer(ctx context.Context, path string) (archiveTransferDigest, error) {
	if !filepath.IsAbs(path) {
		return archiveTransferDigest{}, errArchiveUnavailable
	}
	st, err := c.protectedArchiveStore()
	if err != nil {
		return archiveTransferDigest{}, err
	}
	key, err := readArchiveKey(st, archiveExportKey, true)
	if err != nil {
		return archiveTransferDigest{}, err
	}
	origin, err := c.archiveOrigin(true)
	if err != nil {
		return archiveTransferDigest{}, err
	}
	defer clear(origin)
	scratch, err := c.archiveScratch()
	if err != nil {
		return archiveTransferDigest{}, err
	}
	defer os.RemoveAll(scratch)
	f, err := os.CreateTemp(filepath.Dir(path), ".mux-export-")
	if err != nil {
		return archiveTransferDigest{}, archiveWorkspaceError(err)
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err = portablebackup.WriteTransfer(ctx, f, c.cfg.DataDir, scratch, key, origin); err != nil {
		return archiveTransferDigest{}, err
	}
	if err = f.Sync(); err != nil {
		return archiveTransferDigest{}, archiveWorkspaceError(err)
	}
	if err = f.Close(); err != nil {
		return archiveTransferDigest{}, archiveWorkspaceError(err)
	}
	actual, err := c.verifyArchiveTransfer(ctx, f.Name(), archiveTransferDigest{})
	if err != nil {
		return archiveTransferDigest{}, err
	}
	// Publish the verified artifact without truncating any existing file.
	if err = publishVerifiedArchive(f.Name(), path); err != nil {
		return archiveTransferDigest{}, errArchiveUnavailable
	}
	return actual, nil
}

func (c *Core) verifyArchiveTransfer(ctx context.Context, path string, expected archiveTransferDigest) (archiveTransferDigest, error) {
	f, err := openArchiveTransfer(path)
	if err != nil {
		return archiveTransferDigest{}, err
	}
	defer f.Close()
	st, err := c.protectedArchiveStore()
	if err != nil {
		return archiveTransferDigest{}, err
	}
	key, err := readArchiveKey(st, archiveExportKey, false)
	if err != nil {
		return archiveTransferDigest{}, err
	}
	scratch, err := c.archiveScratch()
	if err != nil {
		return archiveTransferDigest{}, err
	}
	defer os.RemoveAll(scratch)
	hash := sha256.New()
	manifest, err := portablebackup.VerifyUnified(ctx, io.TeeReader(f, hash), scratch, key)
	if err != nil {
		return archiveTransferDigest{}, err
	}
	origin, err := c.archiveOrigin(false)
	defer clear(origin)
	if err != nil {
		return archiveTransferDigest{}, err
	}
	if !manifest.Encrypted || origin == nil || manifest.OriginID() != portablebackup.OriginID(origin) {
		return archiveTransferDigest{}, errArchiveMismatch
	}
	bytes, err := f.Seek(0, io.SeekCurrent)
	if err != nil {
		return archiveTransferDigest{}, errArchiveUnavailable
	}
	actual := archiveTransferDigest{hex.EncodeToString(hash.Sum(nil)), bytes}
	if expected != (archiveTransferDigest{}) && expected != actual {
		return archiveTransferDigest{}, errArchiveMismatch
	}
	return actual, nil
}

func archiveWorkspaceError(err error) error {
	if errors.Is(err, syscall.ENOSPC) {
		return portablebackup.ErrArchiveWorkspaceFull
	}
	return errArchiveUnavailable
}
