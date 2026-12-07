package main

/*
#include <stdlib.h>
*/
import "C"

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"most/core/api"
	"most/core/portablebackup"
	"most/core/store"
)

var backupMu sync.Mutex
var coreDataDir string // guarded by mu

type backupRequest struct {
	Method     string                          `json:"method"`
	Parent     string                          `json:"parent"`
	Scratch    string                          `json:"scratch"`
	Code       string                          `json:"code"`
	Token      string                          `json:"token"`
	ProfileID  string                          `json:"profile_id"`
	ActiveData string                          `json:"active_data"`
	StageToken string                          `json:"stageToken"`
	FD         int                             `json:"fd"`
	ProgressFD int                             `json:"progress_fd"`
	Space      int64                           `json:"space"`
	Bytes      int64                           `json:"bytes"`
	Digest     string                          `json:"digest"`
	Offset     int                             `json:"offset"`
	Query      string                          `json:"query"`
	Encrypted  *bool                           `json:"encrypted"`
	Selection  portablebackup.UnifiedSelection `json:"selection"`
}

type backupResult struct {
	Stats  portablebackup.PhotoDocumentStats `json:"stats"`
	Token  string                            `json:"token,omitempty"`
	Digest string                            `json:"digest,omitempty"`
	Bytes  int64                             `json:"bytes,omitempty"`
}

type countWriter struct{ bytes int64 }

func (w *countWriter) Write(p []byte) (int, error) { w.bytes += int64(len(p)); return len(p), nil }

//export most_backup_call
func most_backup_call(raw *C.char) *C.char {
	var req backupRequest
	if err := json.Unmarshal([]byte(C.GoString(raw)), &req); err != nil {
		return result(api.Response{Error: "Invalid backup request"})
	}
	backupMu.Lock()
	defer backupMu.Unlock()
	out, err := runBackup(req)
	if err != nil {
		for _, diagnostic := range []error{portablebackup.ErrUnifiedCodeRequired, portablebackup.ErrUnifiedEmpty,
			portablebackup.ErrUnifiedIncomplete, portablebackup.ErrUnifiedUnsupported, store.ErrCurrentArchiveProfile} {
			if errors.Is(err, diagnostic) {
				return result(api.Response{Error: diagnostic.Error()})
			}
		}
		// Never include recovery codes, provider details or private file names.
		return result(api.Response{Error: "The backup operation could not be completed"})
	}
	return result(api.Response{OK: true, Result: out})
}

func backupDescriptor(fd int) (*os.File, error) {
	copy, err := syscall.Dup(fd)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(copy), "backup document"), nil
}

func runBackup(req backupRequest) (any, error) {
	if req.Method == "code" {
		return portablebackup.GenerateRecoveryCode()
	}
	if !filepath.IsAbs(req.Parent) || filepath.Clean(req.Parent) != req.Parent {
		return nil, os.ErrInvalid
	}
	if strings.HasPrefix(req.Method, "unified.") {
		return runUnifiedBackup(req)
	}
	if strings.HasPrefix(req.Method, "history.") {
		return runHistoryBackup(req)
	}
	live := filepath.Join(req.Parent, "most")
	switch req.Method {
	case "activate", "discard", "stage":
		mu.Lock()
		defer mu.Unlock()
		if req.Method == "discard" {
			return nil, portablebackup.DiscardPhotoDocument(req.Parent, req.Token)
		}
		if core != nil {
			return nil, os.ErrExist
		}
		if req.Method == "activate" {
			return nil, portablebackup.ActivateFreshPhotoDocument(req.Parent, req.Token)
		}
		if _, err := os.Lstat(live); !errors.Is(err, os.ErrNotExist) {
			return nil, os.ErrExist
		}
	case "write":
		mu.Lock()
		same := core == nil || coreDataDir == live
		mu.Unlock()
		if !same {
			return nil, os.ErrInvalid
		}
		info, err := os.Lstat(live)
		if err != nil || !info.IsDir() {
			return nil, os.ErrInvalid
		}
	case "verify":
	default:
		return nil, os.ErrInvalid
	}
	if req.FD < 3 {
		return nil, os.ErrInvalid
	}
	file, err := backupDescriptor(req.FD)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	ctx := context.Background()
	switch req.Method {
	case "stage":
		token, stats, err := portablebackup.StagePhotoDocument(ctx, file, req.Parent, req.Code, req.Space)
		return backupResult{Token: token, Stats: stats}, err
	case "write":
		digest := sha256.New()
		size := &countWriter{}
		stats, err := portablebackup.WritePhotoDocument(ctx, io.MultiWriter(file, digest, size),
			filepath.Join(live, "most.db"), filepath.Join(live, "blobs"), req.Parent, req.Code)
		return backupResult{Stats: stats, Digest: hex.EncodeToString(digest.Sum(nil)), Bytes: size.bytes}, err
	case "verify":
		if req.Bytes <= 0 || req.Bytes == int64(^uint64(0)>>1) {
			return nil, os.ErrInvalid
		}
		digest := sha256.New()
		n, err := io.Copy(digest, io.LimitReader(file, req.Bytes+1))
		if err != nil || n != req.Bytes || hex.EncodeToString(digest.Sum(nil)) != req.Digest {
			return nil, os.ErrInvalid
		}
		return nil, nil
	}
	return nil, os.ErrInvalid
}
