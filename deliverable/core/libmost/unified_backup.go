package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"time"

	"most/core/store"

	"most/core/portablebackup"
)

type unifiedReceipt struct {
	Manifest     portablebackup.UnifiedManifest `json:"manifest"`
	RecoveryCode string                         `json:"recoveryCode,omitempty"`
	Bytes        int64                          `json:"bytes"`
	Digest       string                         `json:"digest"`
}

func runUnifiedBackup(req backupRequest) (any, error) {
	const scratchName = ".most-unified-scratch"
	switch req.Method {
	case "unified.activate":
		mu.Lock()
		defer mu.Unlock()
		if core != nil {
			return nil, os.ErrExist
		}
		if err := portablebackup.ActivateUnified(req.Parent, req.Token); err != nil {
			return nil, err
		}
		_ = portablebackup.RemoveUnifiedReview(req.Parent)
		return nil, nil
	case "unified.cleanup":
		if err := clearHistoryScratch(req.Parent, scratchName); err != nil {
			return nil, err
		}
		return nil, portablebackup.CleanupUnified(req.Parent, req.Token)
	case "unified.discard":
		return nil, portablebackup.DiscardUnified(req.Parent, req.Token)
	case "unified.current_preview", "unified.current_apply":
		return runCurrentArchive(req)
	case "unified.prepare_staged":
		if req.Encrypted == nil || req.FD != 0 || req.Code != "" {
			return nil, os.ErrInvalid
		}
		expected := portablebackup.UnifiedInputReceipt{Digest: req.Digest, Bytes: req.Bytes, Encrypted: *req.Encrypted}
		return portablebackup.PrepareUnifiedStaged(context.Background(), req.Parent, req.StageToken, req.Selection, expected)
	case "unified.write", "unified.verify", "unified.stage", "unified.prepare":
	default:
		return nil, os.ErrInvalid
	}
	if req.FD < 3 {
		return nil, os.ErrInvalid
	}
	live := filepath.Join(req.Parent, "most")
	if req.Method == "unified.write" {
		mu.Lock()
		same := core == nil || coreDataDir == live
		mu.Unlock()
		info, err := os.Lstat(live)
		if !same || err != nil || !info.IsDir() || req.Encrypted == nil {
			return nil, os.ErrInvalid
		}
	}
	file, err := backupDescriptor(req.FD)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	ctx := context.Background()
	var progress func(portablebackup.UnifiedManifest) error
	if req.ProgressFD != 0 {
		if req.ProgressFD < 3 || req.ProgressFD == req.FD || (req.Method != "unified.verify" && req.Method != "unified.stage") {
			return nil, os.ErrInvalid
		}
		progressPipe, err := backupDescriptor(req.ProgressFD)
		if err != nil {
			return nil, err
		}
		defer progressPipe.Close()
		encoder := json.NewEncoder(progressPipe)
		progress = func(manifest portablebackup.UnifiedManifest) error {
			return encoder.Encode(struct {
				Event    string                         `json:"event"`
				Manifest portablebackup.UnifiedManifest `json:"manifest"`
			}{"manifest", manifest})
		}
	}
	if req.Method == "unified.stage" {
		return portablebackup.StageUnified(ctx, file, req.Parent, req.Code, progress)
	}
	// This fixed private directory owns only transient, bounded work for the
	// serialized unified operations. A new operation can clean up a killed one.
	if err = clearHistoryScratch(req.Parent, scratchName); err != nil {
		return nil, err
	}
	scratch := filepath.Join(req.Parent, scratchName)
	if err = os.Mkdir(scratch, 0o700); err != nil {
		return nil, err
	}
	defer os.RemoveAll(scratch)
	digest := sha256.New()
	size := &countWriter{}
	switch req.Method {
	case "unified.write":
		summary, code, err := portablebackup.WriteUnified(ctx, io.MultiWriter(file, digest, size), live, scratch, *req.Encrypted, req.Code)
		return unifiedReceipt{summary, code, size.bytes, hex.EncodeToString(digest.Sum(nil))}, err
	case "unified.verify":
		summary, err := portablebackup.VerifyUnifiedWithProgress(ctx, io.TeeReader(file, io.MultiWriter(digest, size)), scratch, req.Code, progress)
		return unifiedReceipt{Manifest: summary, Bytes: size.bytes, Digest: hex.EncodeToString(digest.Sum(nil))}, err
	case "unified.prepare":
		if req.Encrypted == nil {
			return nil, os.ErrInvalid
		}
		expected := portablebackup.UnifiedInputReceipt{Digest: req.Digest, Bytes: req.Bytes, Encrypted: *req.Encrypted}
		return portablebackup.PrepareUnified(ctx, file, req.Parent, scratch, req.Code, req.Selection, expected)
	}
	return nil, os.ErrInvalid
}

func runCurrentArchive(req backupRequest) (any, error) {
	apply := req.Method == "unified.current_apply"
	if req.Encrypted == nil || req.FD != 0 || req.Code != "" || (apply && req.ProfileID == "") {
		return nil, os.ErrInvalid
	}
	// most_backup_call holds backupMu, which also protects shutdown while this uses Core.
	mu.Lock()
	live := core
	same := coreDataDir == req.ActiveData
	mu.Unlock()
	if live == nil || !same {
		return nil, os.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	active, destination, err := live.CurrentArchiveProfile(ctx, req.ProfileID)
	if err != nil {
		return nil, err
	}
	expected := portablebackup.UnifiedInputReceipt{Digest: req.Digest, Bytes: req.Bytes, Encrypted: *req.Encrypted}
	var response any
	err = portablebackup.WithCurrentArchive(ctx, req.Parent, req.StageToken, expected, req.Selection,
		func(preview portablebackup.CurrentArchivePreview, archive store.CurrentArchiveImport) error {
			if !apply {
				preview.ProfileID, preview.ProfileName = destination.ID, destination.Name
				response = struct {
					portablebackup.CurrentArchivePreview
					ActiveProfile string `json:"active_profile"`
				}{preview, active}
				return nil
			}
			if preview.Contacts+preview.Conversations+preview.GraphRows == 0 {
				return store.ErrCurrentArchive
			}
			archive.ExpectedActiveProfile = active
			response, err = live.ApplyCurrentArchive(ctx, destination.ID, archive)
			return err
		})
	return response, err
}
