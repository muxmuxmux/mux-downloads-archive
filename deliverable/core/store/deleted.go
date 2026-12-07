package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

const keepDeletedKey = "keep_deleted_messages"
const keepDeletedSQL = `NOT EXISTS (SELECT 1 FROM most_meta WHERE key = 'keep_deleted_messages' AND value = 'off')`

func (s *Store) KeepDeletedMessages(ctx context.Context) (bool, error) {
	value, err := s.Meta(ctx, keepDeletedKey)
	return value != "off", err
}

func (s *Store) SetKeepDeletedMessages(ctx context.Context, keep bool) error {
	value := "off"
	if keep {
		value = "on"
	}
	return s.SetMeta(ctx, keepDeletedKey, value)
}

// DeletedContent is available only from the conversation's deliberate reveal.
type DeletedContent struct {
	Body    string `json:"body,omitempty"`
	BlobRef string `json:"-"`
	MIME    string `json:"mime,omitempty"`
}

func (s *Store) RevealDeletedContent(ctx context.Context, conversationID, itemID int64) (*DeletedContent, error) {
	var content DeletedContent
	err := s.DB.QueryRowContext(ctx, `
		SELECT kept.body, kept.blob_ref, kept.mime FROM most_deleted_content kept
		JOIN most_item it ON it.id = kept.item_id
		WHERE it.id = ? AND it.conversation_id = ? AND `+keepDeletedSQL, itemID, conversationID).
		Scan(&content.Body, &content.BlobRef, &content.MIME)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &content, err
}

// ArchiveRemovedConversation handles a provider room deletion. The normal history stays archived,
// and content previously kept behind individual redactions is discarded.
func (s *Store) ArchiveRemovedConversation(ctx context.Context, convID int64) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = tx.ExecContext(ctx, `DELETE FROM most_deleted_content WHERE item_id IN (
		SELECT id FROM most_item WHERE conversation_id = ?)`, convID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE most_conversation SET archived = 1 WHERE id = ?`, convID); err != nil {
		return err
	}
	return tx.Commit()
}

type deletionOrigin struct {
	bridgeID    string
	keep        bool
	purge       bool
	mediaExists func(string) bool
}

type deletionOriginKey struct{}

// WithMessageDeletion passes the bridge's evidence while recording a redaction or successful send.
func WithMessageDeletion(ctx context.Context, bridgeID string, keep, purge bool, mediaExists func(string) bool) context.Context {
	return context.WithValue(ctx, deletionOriginKey{}, deletionOrigin{bridgeID, keep, purge, mediaExists})
}

const confirmedRedaction = `d.relates_to <> '' AND d.relation_type = 'redaction' AND d.event_type = 'm.room.redaction'
	AND d.send_status IN ('', 'sent', 'delivered', 'read')`

func messageWasDeleted(ctx context.Context, tx *sql.Tx, target string, convID int64, except string) (bool, error) {
	var deleted bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM most_item d
		WHERE d.relates_to = ? AND d.conversation_id = ? AND d.native_id <> ? AND `+confirmedRedaction+`)`,
		target, convID, except).Scan(&deleted)
	return deleted, err
}

// applyMessageDeletion runs after the write that confirms the redaction, in the same transaction.
// Only the first confirmed deletion can keep content.
func applyMessageDeletion(ctx context.Context, tx *sql.Tx, rel *Item) error {
	if rel.RelationType != "redaction" || rel.EventType != "m.room.redaction" || rel.RelatesTo == "" {
		return nil
	}
	switch rel.SendStatus {
	case "", "sent", "delivered", "read":
	default:
		return nil
	}
	var target Item
	var payload string
	err := tx.QueryRowContext(ctx, `SELECT id, kind, event_type, summary, payload, blob_ref
		FROM most_item WHERE native_id = ? AND conversation_id = ? AND relation_type = ''
		AND kind IN ('message', 'pending')`, rel.RelatesTo, rel.ConversationID).
		Scan(&target.ID, &target.Kind, &target.EventType, &target.Summary, &payload, &target.BlobRef)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	target.Payload = json.RawMessage(payload)
	origin, _ := ctx.Value(deletionOriginKey{}).(deletionOrigin)
	if origin.purge {
		if _, err = tx.ExecContext(ctx, `DELETE FROM most_deleted_content WHERE item_id = ?`, target.ID); err != nil {
			return err
		}
	} else if origin.keep && target.Kind == "message" {
		alreadyDeleted, err := messageWasDeleted(ctx, tx, rel.RelatesTo, rel.ConversationID, rel.NativeID)
		if err != nil {
			return err
		}
		if !alreadyDeleted {
			if err = keepMessageContent(ctx, tx, rel, &target, origin); err != nil {
				return err
			}
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE most_item SET summary = '', payload = '{}', blob_ref = ''
		WHERE id = ? OR (relates_to <> '' AND relates_to = ? AND conversation_id = ? AND relation_type IN ('edit', 'live'))`,
		target.ID, rel.RelatesTo, rel.ConversationID); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM most_item_text WHERE item_native_id = ?`, rel.RelatesTo)
	return err
}

func scrubDeletedArrival(ctx context.Context, tx *sql.Tx, it *Item) error {
	var target string
	switch {
	case it.RelationType == "" && (it.Kind == "message" || it.Kind == KindPending):
		target = it.NativeID
	case it.RelationType == "edit" || it.RelationType == "live":
		target = it.RelatesTo
	default:
		return nil
	}
	deleted, err := messageWasDeleted(ctx, tx, target, it.ConversationID, "")
	if err != nil || !deleted {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE most_item SET summary = '', payload = '{}', blob_ref = '' WHERE native_id = ?`, it.NativeID)
	it.Redacted, it.Summary, it.Payload, it.BlobRef = true, "", json.RawMessage("{}"), ""
	return err
}

func keepMessageContent(ctx context.Context, tx *sql.Tx, rel, target *Item, origin deletionOrigin) error {
	if target.EventType != "m.room.message" && target.EventType != "m.sticker" {
		return nil
	}
	var payload struct {
		Type        string          `json:"msgtype"`
		ViewLimited json.RawMessage `json:"com.beeper.view_limited"`
		Filename    string          `json:"filename"`
		Info        struct {
			MIME string `json:"mimetype"`
		} `json:"info"`
	}
	if json.Unmarshal(target.Payload, &payload) != nil || len(payload.ViewLimited) != 0 {
		return nil
	}
	var enabled, disappearing bool
	if err := tx.QueryRowContext(ctx, `SELECT `+keepDeletedSQL).Scan(&enabled); err != nil || !enabled {
		return err
	}
	if origin.bridgeID != "" {
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM disappearing_message
			WHERE bridge_id = ? AND mxid = ?)`, origin.bridgeID, rel.RelatesTo).Scan(&disappearing); err != nil || disappearing {
			// Do not keep content when the bridge's expiration records cannot be checked.
			return nil
		}
	}
	var content DeletedContent
	switch payload.Type {
	case "m.text", "m.emote":
		content.Body = target.Summary
		err := tx.QueryRowContext(ctx, `SELECT e.summary FROM most_item e
			WHERE e.relates_to <> '' AND e.relates_to = ? AND e.conversation_id = ? AND e.relation_type = 'edit'
				AND e.send_status IN ('', 'sent', 'delivered', 'read')
				AND NOT EXISTS (SELECT 1 FROM most_item d WHERE d.relates_to = e.native_id AND `+confirmedRedaction+`)
			ORDER BY e.ts DESC, e.id DESC LIMIT 1`, rel.RelatesTo, rel.ConversationID).Scan(&content.Body)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	case "m.image", "m.video", "m.audio", "m.file", "":
		if payload.Type == "" && target.EventType != "m.sticker" {
			return nil
		}
		if payload.Filename != "" && payload.Filename != target.Summary {
			content.Body = target.Summary
		}
		if target.BlobRef != "" && origin.mediaExists != nil && origin.mediaExists(target.BlobRef) {
			mime := payload.Info.MIME
			if strings.HasPrefix(mime, "image/") || strings.HasPrefix(mime, "video/") || strings.HasPrefix(mime, "audio/") || mime == "application/pdf" {
				content.BlobRef, content.MIME = target.BlobRef, mime
			}
		}
	}
	if content.Body == "" && content.BlobRef == "" {
		return nil
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO most_deleted_content (item_id, body, blob_ref, mime)
		VALUES (?, ?, ?, ?) ON CONFLICT (item_id) DO NOTHING`, target.ID, content.Body, content.BlobRef, content.MIME)
	return err
}
