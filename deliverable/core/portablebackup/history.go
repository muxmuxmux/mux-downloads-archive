package portablebackup

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// HistoryItem is an offline record. The numeric identifiers are local to
// this projection and never authorize linking to a fresh account.
type HistoryItem struct {
	Owner                 int64  `json:"owner"`
	Conversation          int64  `json:"conversation"`
	Kind                  string `json:"kind"`
	Network               string `json:"network"`
	Title                 string `json:"title"`
	Summary               string `json:"summary"`
	Timestamp             int64  `json:"timestamp"`
	Outgoing              bool   `json:"outgoing"`
	Retained              bool   `json:"retained"`
	Attachment            string `json:"attachment,omitempty"`
	AttachmentUnavailable bool   `json:"attachment_unavailable,omitempty"`
}

type historyProjection struct {
	items           []HistoryItem
	attachments     []entry
	attachmentBytes int64
	unavailable     int
}

// projectHistory extracts the currently reviewed historical fields into an
// offline projection. Blob storage here is a private stage supplied by the
// caller. No account configuration or live-store update is produced.
func projectHistory(ctx context.Context, source *sql.DB, blobs *os.Root, stage string) (historyProjection, error) {
	result := historyProjection{}
	// The single statement sees one SQLite read snapshot. A successful stage
	// contains only a verified immutable copy of each referenced blob.
	rows, err := source.QueryContext(ctx, `
		SELECT dense_rank() OVER (ORDER BY i.account_id), c.id, i.kind, coalesce(a.network, ''), c.title,
			coalesce(d.body, i.summary), i.ts, i.from_me, d.item_id IS NOT NULL,
			CASE WHEN i.kind = 'message' THEN coalesce(d.blob_ref, i.blob_ref) ELSE '' END
		FROM most_item i JOIN most_conversation c ON c.id = i.conversation_id AND c.account_id = i.account_id
		LEFT JOIN most_account a ON a.id = i.account_id
		LEFT JOIN most_deleted_content d ON d.item_id = i.id
		WHERE i.kind IN ('message', 'email') AND i.relation_type = ''
			AND i.send_status IN ('', 'sent', 'delivered', 'read')
			AND (coalesce(d.body, i.summary) <> '' OR (i.kind = 'message' AND coalesce(d.blob_ref, i.blob_ref) <> ''))
		ORDER BY i.id LIMIT ?`, maxHistoryItems+1)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	digests := make(map[string]bool)
	textBytes := 0
	for rows.Next() {
		var item HistoryItem
		var ref string
		if err = rows.Scan(&item.Owner, &item.Conversation, &item.Kind, &item.Network, &item.Title, &item.Summary,
			&item.Timestamp, &item.Outgoing, &item.Retained, &ref); err != nil {
			return historyProjection{}, err
		}
		textBytes += len(item.Title) + len(item.Summary) + len(item.Network)
		if len(result.items) >= maxHistoryItems || textBytes > maxHistoryTextBytes {
			return historyProjection{}, errInvalid
		}
		if ref != "" {
			hash := strings.TrimPrefix(ref, localBlobPrefix)
			found, cached := digests[hash]
			if !cached && isDigest(hash) && blobs != nil {
				e, err := projectHistoryBlob(ctx, blobs, stage, hash, maxHistoryBytes-result.attachmentBytes)
				if err != nil {
					return historyProjection{}, err
				}
				found = e.Name != ""
				if found {
					result.attachments = append(result.attachments, e)
					result.attachmentBytes += e.Bytes
				}
				digests[hash] = found
			}
			if found {
				item.Attachment = hash
			} else {
				result.unavailable++
				item.AttachmentUnavailable = true
			}
		}
		result.items = append(result.items, item)
	}
	return result, rows.Err()
}

func projectHistoryBlob(ctx context.Context, root *os.Root, stage, hash string, remaining int64) (entry, error) {
	info, err := root.Lstat(filepath.Join(hash[:2], hash))
	if os.IsNotExist(err) || err == nil && !info.Mode().IsRegular() {
		return entry{}, nil
	}
	if err != nil {
		return entry{}, errors.New("could not inspect a referenced attachment")
	}
	if info.Size() == 0 {
		return entry{}, nil
	}
	if info.Size() > remaining {
		return entry{}, errSpace
	}
	return stageKnownBlob(ctx, root, stage, hash, info.Size())
}
