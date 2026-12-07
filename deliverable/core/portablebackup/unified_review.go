package portablebackup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
)

const unifiedReviewDir = ".most-unified-review"
const unifiedReviewReceipt = "receipt.json"

type UnifiedReview struct {
	Manifest   UnifiedManifest `json:"manifest"`
	Bytes      int64           `json:"bytes"`
	Digest     string          `json:"digest"`
	StageToken string          `json:"stageToken"`
	SourceID   string          `json:"-"`
}

type unifiedReviewRecord struct {
	Input    UnifiedInputReceipt `json:"input"`
	Manifest manifest            `json:"manifest"`
}

func freshUnifiedReviewParent(parent string) bool {
	_, err := os.Lstat(filepath.Join(parent, liveName))
	return errors.Is(err, os.ErrNotExist)
}

// StageUnified retains one verified extraction in this private review session.
// Progress reports manifest counts before verification authorizes the receipt.
func StageUnified(ctx context.Context, src io.Reader, parent, code string, progress func(UnifiedManifest) error) (UnifiedReview, error) {
	if !freshUnifiedReviewParent(parent) {
		return UnifiedReview{}, errInvalid
	}
	session, err := os.OpenRoot(parent)
	if err != nil {
		return UnifiedReview{}, err
	}
	defer session.Close()
	if err = session.RemoveAll(unifiedReviewDir); err != nil {
		return UnifiedReview{}, err
	}
	if err = session.Mkdir(unifiedReviewDir, 0o700); err != nil {
		return UnifiedReview{}, err
	}
	retained := false
	defer func() {
		if !retained {
			_ = session.RemoveAll(unifiedReviewDir)
		}
	}()

	digest := sha256.New()
	bounded := &io.LimitedReader{R: src, N: maxUnifiedStream + 1}
	stage, original, err := verifyUnifiedWithProgress(ctx, io.TeeReader(bounded, digest), filepath.Join(parent, unifiedReviewDir), code, progress)
	if err != nil {
		return UnifiedReview{}, err
	}
	input := UnifiedInputReceipt{
		Bytes: maxUnifiedStream + 1 - bounded.N, Digest: hex.EncodeToString(digest.Sum(nil)), Encrypted: original.Unified.Encrypted,
	}
	token := filepath.Base(stage)
	data, err := json.Marshal(unifiedReviewRecord{input, original})
	if err != nil || bounded.N < 1 || input.Bytes < 1 || !validStageID(token) {
		return UnifiedReview{}, errInvalid
	}
	if err = session.WriteFile(path.Join(unifiedReviewDir, token, unifiedReviewReceipt), data, 0o600); err != nil {
		return UnifiedReview{}, err
	}
	retained = true
	review := UnifiedReview{Manifest: *original.Unified, Bytes: input.Bytes, Digest: input.Digest, StageToken: token}
	for _, entry := range original.Files {
		if entry.Name == unifiedDB {
			review.SourceID = entry.SHA256
			break
		}
	}
	return review, nil
}

// RemoveUnifiedReview removes the private preview once its review session has
// been closed or restore has succeeded.
func RemoveUnifiedReview(parent string) error {
	session, err := os.OpenRoot(parent)
	if err != nil {
		return err
	}
	defer session.Close()
	return session.RemoveAll(unifiedReviewDir)
}

func openUnifiedReview(ctx context.Context, parent, token string, expected UnifiedInputReceipt) (string, manifest, error) {
	if !validStageID(token) || expected.Bytes < 1 || expected.Bytes > maxUnifiedStream || !isDigest(expected.Digest) {
		return "", manifest{}, errInvalid
	}
	session, err := os.OpenRoot(parent)
	if err != nil {
		return "", manifest{}, err
	}
	defer session.Close()
	relative := path.Join(unifiedReviewDir, token)
	for _, directory := range []string{unifiedReviewDir, relative} {
		info, err := session.Lstat(directory)
		if err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
			return "", manifest{}, errInvalid
		}
	}
	root, err := session.OpenRoot(relative)
	if err != nil {
		return "", manifest{}, err
	}
	defer root.Close()
	info, err := root.Lstat(unifiedReviewReceipt)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxManifestBytes+1024 {
		return "", manifest{}, errInvalid
	}
	marker, err := root.Open(unifiedReviewReceipt)
	if err != nil {
		return "", manifest{}, err
	}
	defer marker.Close()
	var record unifiedReviewRecord
	decoder := json.NewDecoder(io.LimitReader(marker, maxManifestBytes+1024))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(&record); err != nil || !errors.Is(decoder.Decode(new(any)), io.EOF) ||
		record.Input != expected || record.Manifest.Scope != unifiedScope || record.Manifest.Unified == nil ||
		record.Manifest.Unified.Encrypted != expected.Encrypted {
		return "", manifest{}, errInvalid
	}
	original := record.Manifest
	if err = validateManifest(original, maxUnifiedBytes); err != nil {
		return "", manifest{}, err
	}
	// Selection reads database rows directly. Recheck its retained digest, and
	// let selectUnified recheck the hashes of every selected attachment/settings
	// file as it copies it to the prepared destination.
	for _, item := range original.Files {
		if item.Name == unifiedDB {
			info, err := root.Lstat(item.Name)
			if err != nil || !info.Mode().IsRegular() || info.Size() != item.Bytes {
				return "", manifest{}, errInvalid
			}
			file, err := root.Open(item.Name)
			if err != nil {
				return "", manifest{}, err
			}
			err = copyEntry(ctx, io.Discard, file, item, true)
			file.Close()
			if err != nil {
				return "", manifest{}, err
			}
			break
		}
	}
	return filepath.Join(parent, unifiedReviewDir, token), original, nil
}

func PrepareUnifiedStaged(ctx context.Context, parent, token string, selection UnifiedSelection, expected UnifiedInputReceipt) (UnifiedRestore, error) {
	if !freshUnifiedReviewParent(parent) {
		return UnifiedRestore{}, errInvalid
	}
	stage, original, err := openUnifiedReview(ctx, parent, token, expected)
	if err != nil {
		return UnifiedRestore{}, err
	}
	return prepareUnifiedSnapshot(ctx, stage, parent, selection, original)
}
