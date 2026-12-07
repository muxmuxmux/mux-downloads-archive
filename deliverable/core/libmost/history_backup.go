package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"most/core/portablebackup"
)

const historyScratch = ".most-history-preview"
const historyExportScratch = ".most-history-export"
const historyPageSize = 30

type historySession struct {
	token   string
	parent  string
	archive *portablebackup.HistoryArchive
}

var activeHistory *historySession // guarded by backupMu

type historyPage struct {
	Items []portablebackup.HistoryItem `json:"items"`
	Total int                          `json:"total"`
}

type historyOpened struct {
	Token string                              `json:"token"`
	Stats portablebackup.HistoryDocumentStats `json:"stats"`
	Page  historyPage                         `json:"page"`
}

type historyReceipt struct {
	Digest string `json:"digest"`
	Bytes  int64  `json:"bytes"`
}

func closeHistory() error {
	if activeHistory == nil {
		return nil
	}
	if err := activeHistory.archive.Close(); err != nil {
		return err
	}
	activeHistory = nil
	return nil
}

func clearHistoryScratch(parent, name string) error {
	root, err := os.OpenRoot(parent)
	if err != nil {
		return err
	}
	defer root.Close()
	return root.RemoveAll(name)
}

// Called only inside the backup mutex, so an export cannot be active while
// its scratch is swept. Viewer staging has a different root and lifetime.
func clearHistoryExports(parent, cache string) error {
	if !filepath.IsAbs(cache) || filepath.Clean(cache) != cache {
		return os.ErrInvalid
	}
	if err := clearHistoryScratch(cache, historyExportScratch); err != nil {
		return err
	}
	root, err := os.OpenRoot(parent)
	if err != nil {
		return err
	}
	defer root.Close()
	if err = root.RemoveAll(historyExportScratch); err != nil {
		return err
	}
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	for {
		entries, err := dir.ReadDir(128)
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		for _, entry := range entries {
			if entry.IsDir() && legacyHistoryExportName(entry.Name()) {
				if err := root.RemoveAll(entry.Name()); err != nil {
					return err
				}
			}
		}
	}
}

func legacyHistoryExportName(name string) bool {
	digits, ok := strings.CutPrefix(name, historyExportScratch+"-")
	if !ok || digits == "" || len(digits) > 20 {
		return false
	}
	for _, char := range digits {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}

func historyItems(items []portablebackup.HistoryItem, pattern string, offset int) historyPage {
	page := historyPage{Items: make([]portablebackup.HistoryItem, 0, historyPageSize)}
	query := strings.ToLower(strings.TrimSpace(pattern))
	for _, item := range items {
		if query != "" && !strings.Contains(strings.ToLower(item.Title), query) &&
			!strings.Contains(strings.ToLower(item.Summary), query) &&
			!strings.Contains(strings.ToLower(item.Network), query) {
			continue
		}
		if page.Total >= offset && len(page.Items) < historyPageSize {
			page.Items = append(page.Items, item)
		}
		page.Total++
	}
	return page
}

func runHistoryBackup(req backupRequest) (any, error) {
	if req.Method == "history.cleanup" {
		if err := clearHistoryExports(req.Parent, req.Scratch); err != nil {
			return nil, err
		}
		if activeHistory != nil {
			return nil, nil
		}
		return nil, clearHistoryScratch(req.Parent, historyScratch)
	}
	if req.Method == "history.write" {
		mu.Lock()
		matches := core != nil && coreDataDir == filepath.Join(req.Parent, "most")
		mu.Unlock()
		if !matches {
			return nil, os.ErrInvalid
		}
	} else if req.Method != "history.open" {
		if activeHistory == nil || activeHistory.parent != req.Parent || activeHistory.token != req.Token {
			return nil, os.ErrNotExist
		}
		switch req.Method {
		case "history.close":
			return nil, closeHistory()
		case "history.page":
			if req.Offset < 0 || req.Offset > len(activeHistory.archive.Items) || len(req.Query) > 512 {
				return nil, os.ErrInvalid
			}
			return historyItems(activeHistory.archive.Items, req.Query, req.Offset), nil
		case "history.attachment":
		default:
			return nil, os.ErrInvalid
		}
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
	case "history.write":
		return writeHistoryTo(ctx, file, req)
	case "history.open":
		return openHistoryFrom(ctx, file, req)
	case "history.attachment":
		attachment, err := activeHistory.archive.OpenAttachment(req.Digest)
		if err != nil {
			return nil, err
		}
		defer attachment.Close()
		hash := sha256.New()
		size, err := io.Copy(io.MultiWriter(file, hash), attachment)
		if err != nil || hex.EncodeToString(hash.Sum(nil)) != req.Digest {
			return nil, os.ErrInvalid
		}
		return historyReceipt{Digest: req.Digest, Bytes: size}, nil
	}
	return nil, os.ErrInvalid
}

func writeHistoryTo(ctx context.Context, dst io.Writer, req backupRequest) (historyReceipt, error) {
	if err := clearHistoryExports(req.Parent, req.Scratch); err != nil {
		return historyReceipt{}, err
	}
	scratch := filepath.Join(req.Scratch, historyExportScratch)
	if err := os.Mkdir(scratch, 0o700); err != nil {
		return historyReceipt{}, err
	}
	defer clearHistoryScratch(req.Scratch, historyExportScratch)
	live := filepath.Join(req.Parent, "most")
	dsn := (&url.URL{Scheme: "file", Path: filepath.Join(live, "most.db"), RawQuery: "mode=ro"}).String()
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return historyReceipt{}, err
	}
	defer db.Close()
	blobs, err := os.OpenRoot(filepath.Join(live, "blobs"))
	if err != nil {
		return historyReceipt{}, err
	}
	defer blobs.Close()
	hash := sha256.New()
	size := &countWriter{}
	if _, err := portablebackup.WriteHistoryDocument(ctx, io.MultiWriter(dst, hash, size), db, blobs, scratch, req.Code); err != nil {
		return historyReceipt{}, err
	}
	return historyReceipt{Digest: hex.EncodeToString(hash.Sum(nil)), Bytes: size.bytes}, nil
}

func openHistoryFrom(ctx context.Context, src io.Reader, req backupRequest) (historyOpened, error) {
	if err := closeHistory(); err != nil {
		return historyOpened{}, err
	}
	if err := clearHistoryScratch(req.Parent, historyScratch); err != nil {
		return historyOpened{}, err
	}
	scratch := filepath.Join(req.Parent, historyScratch)
	if err := os.Mkdir(scratch, 0o700); err != nil {
		return historyOpened{}, err
	}
	archive, err := portablebackup.OpenHistoryDocument(ctx, src, scratch, req.Code, req.Space)
	if err != nil {
		return historyOpened{}, err
	}
	sort.SliceStable(archive.Items, func(i, j int) bool { return archive.Items[i].Timestamp > archive.Items[j].Timestamp })
	token := rand.Text()
	activeHistory = &historySession{token: token, parent: req.Parent, archive: archive}
	return historyOpened{Token: token, Stats: archive.Stats, Page: historyItems(archive.Items, "", 0)}, nil
}
