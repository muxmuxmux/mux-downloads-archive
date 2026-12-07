package portablebackup

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
)

const (
	historyScope        = "offline-message-and-attachment-history"
	historySchema       = 1
	historyIndexName    = "history.json"
	maxHistoryItems     = 50_000
	maxHistoryTextBytes = 8 << 20
	maxHistoryIndex     = 32 << 20
	maxHistoryBytes     = 1 << 30
)

// HistoryDocumentStats reports the scope actually written or validated.
type HistoryDocumentStats struct {
	Items                  int `json:"items"`
	Attachments            int `json:"attachments"`
	UnavailableAttachments int `json:"unavailable_attachments"`
}

// WriteHistoryDocument prepares an independent offline history document. The
// source store is only queried and the destination receives encrypted bytes.
func WriteHistoryDocument(ctx context.Context, dst io.Writer, source *sql.DB, blobs *os.Root, stagingParent, code string) (HistoryDocumentStats, error) {
	var stats HistoryDocumentStats
	if _, err := canonicalCode(code); err != nil {
		return stats, err
	}
	dir, err := os.MkdirTemp(stagingParent, ".most-history-export-")
	if err != nil {
		return stats, err
	}
	defer os.RemoveAll(dir)
	projected, err := projectHistory(ctx, source, blobs, dir)
	if err != nil {
		return stats, err
	}
	items := projected.items
	if items == nil {
		items = []HistoryItem{}
	}
	index, err := json.Marshal(items)
	if err != nil || len(index) > maxHistoryIndex {
		return stats, errInvalid
	}
	if projected.attachmentBytes > maxHistoryBytes-int64(len(index)) {
		return stats, errSpace
	}
	filename := filepath.Join(dir, historyIndexName)
	if err = os.WriteFile(filename, index, 0o600); err != nil {
		return stats, err
	}
	metadata, err := fileEntry(ctx, filename, historyIndexName)
	if err != nil {
		return stats, err
	}
	m := manifest{Version: formatVersion, Schema: historySchema, Scope: historyScope,
		Bytes: metadata.Bytes, Files: append(projected.attachments, metadata)}
	for _, file := range projected.attachments {
		m.Bytes += file.Bytes
	}
	sort.Slice(m.Files, func(i, j int) bool { return m.Files[i].Name < m.Files[j].Name })
	root, err := os.OpenRoot(dir)
	if err != nil {
		return stats, err
	}
	defer root.Close()
	if err := writeArchive(ctx, dst, root, m, code); err != nil {
		return stats, err
	}
	return HistoryDocumentStats{len(items), len(projected.attachments), projected.unavailable}, nil
}

// HistoryArchive contains verified offline data, without a live-store
// generation or a capability to activate it. The caller is responsible for Close.
type HistoryArchive struct {
	Items []HistoryItem
	Stats HistoryDocumentStats
	dir   string
	media map[string]bool
}

// OpenHistoryDocument authenticates, validates and stages a history document.
// The staging tree is private and cannot be used as a Photos restore.
func OpenHistoryDocument(ctx context.Context, src io.Reader, stagingParent, code string, availableBytes int64) (*HistoryArchive, error) {
	stage, m, err := stageArchive(ctx, src, stagingParent, code, availableBytes, historyScope)
	if err != nil {
		return nil, err
	}
	archive, err := validateHistoryStage(stage, m)
	if err != nil {
		_ = os.RemoveAll(stage)
		return nil, err
	}
	return archive, nil
}

func (a *HistoryArchive) Close() error {
	if a.dir == "" {
		return nil
	}
	if err := os.RemoveAll(a.dir); err != nil {
		return err
	}
	a.dir = ""
	return nil
}

func (a *HistoryArchive) OpenAttachment(digest string) (io.ReadCloser, error) {
	if a.dir == "" || !a.media[digest] {
		return nil, os.ErrNotExist
	}
	root, err := os.OpenRoot(a.dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return root.Open("blobs/" + digest[:2] + "/" + digest)
}

func validateHistoryStage(dir string, m manifest) (*HistoryArchive, error) {
	filename := filepath.Join(dir, historyIndexName)
	file, err := os.Open(filename)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, maxHistoryIndex+1))
	if err != nil || len(raw) > maxHistoryIndex {
		return nil, errInvalid
	}
	var items []HistoryItem
	if err := json.Unmarshal(raw, &items); err != nil || items == nil || len(items) > maxHistoryItems {
		return nil, errInvalid
	}
	canonical, err := json.Marshal(items)
	if err != nil || !bytes.Equal(raw, canonical) {
		return nil, errInvalid
	}
	media := make(map[string]bool)
	unavailable := 0
	textBytes := 0
	for _, item := range items {
		textBytes += len(item.Title) + len(item.Summary) + len(item.Network)
		if textBytes > maxHistoryTextBytes || item.Owner <= 0 || item.Conversation <= 0 ||
			(item.Kind != "message" && item.Kind != "email") {
			return nil, errInvalid
		}
		if item.AttachmentUnavailable {
			unavailable++
		}
		if item.Attachment != "" {
			if item.Kind != "message" || item.AttachmentUnavailable || !isDigest(item.Attachment) {
				return nil, errInvalid
			}
			media[item.Attachment] = true
		}
	}
	if len(m.Files) != len(media)+1 {
		return nil, errInvalid
	}
	for _, file := range m.Files {
		if file.Name != historyIndexName && !media[file.SHA256] {
			return nil, errInvalid
		}
	}
	return &HistoryArchive{Items: items, Stats: HistoryDocumentStats{len(items), len(media), unavailable},
		dir: dir, media: media}, nil
}
