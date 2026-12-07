package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

// KindReactionActivity marks a reaction that was eligible as unread activity when received.
// Its relation type remains "reaction", so it is folded into the original message.
const KindReactionActivity = "reaction_activity"

const reactionLineField = "most.reaction_line"

// visibleReactionActivity is used by the hub preview and notification summaries. A deleted
// reaction or target leaves neither a preview nor a counted entry in a later summary.
const visibleReactionActivity = `activity.kind = '` + KindReactionActivity + `'
	AND NOT EXISTS (SELECT 1 FROM most_item d WHERE d.conversation_id = activity.conversation_id
		AND d.relates_to = activity.native_id AND ` + confirmedRedaction + `)
	AND EXISTS (SELECT 1 FROM most_item target WHERE target.native_id = activity.relates_to
		AND target.conversation_id = activity.conversation_id AND target.account_id = activity.account_id
		AND NOT EXISTS (SELECT 1 FROM most_item d WHERE d.conversation_id = target.conversation_id
			AND d.relates_to = target.native_id AND ` + confirmedRedaction + `))`

// InsertLiveReaction reports the notification line only for a new, qualifying reaction.
func (s *Store) InsertLiveReaction(ctx context.Context, it *Item) (inserted bool, line string, err error) {
	inserted, err = s.insertItem(ctx, it, true, true, &line)
	if err != nil || !inserted {
		line = ""
	}
	return
}

func recordReactionActivity(ctx context.Context, tx *sql.Tx, it *Item) (string, error) {
	if it.RelationType != "reaction" || it.RelatesTo == "" || it.FromMe || it.SenderIdentityID == nil ||
		strings.TrimSpace(it.Summary) == "" {
		return "", nil
	}
	var eventType, msgType string
	err := tx.QueryRowContext(ctx, `
		SELECT target.event_type, CASE WHEN json_valid(target.payload) THEN
			COALESCE(json_extract(target.payload, '$.msgtype'), '') ELSE '' END
		FROM most_item target JOIN most_conversation c ON c.id = target.conversation_id
		WHERE target.native_id = ? AND target.conversation_id = ? AND target.account_id = ?
			AND target.relation_type = '' AND target.kind = 'message' AND target.from_me = 1
			AND target.send_status <> 'failed'
			AND c.kind IN ('dm', 'group') AND NOT EXISTS (
				SELECT 1 FROM most_request_chat rc WHERE rc.conversation_id = c.id)
			AND NOT EXISTS (SELECT 1 FROM most_item d WHERE d.conversation_id = target.conversation_id
				AND d.relates_to = target.native_id AND `+confirmedRedaction+`)
			AND NOT EXISTS (SELECT 1 FROM most_item d WHERE d.conversation_id = target.conversation_id
				AND d.relates_to = ? AND `+confirmedRedaction+`)
	`, it.RelatesTo, it.ConversationID, it.AccountID, it.NativeID).Scan(&eventType, &msgType)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var duplicate bool
	// A replay may carry a fresh native ID. An active same-key reaction, or one for that key
	// at an equal or newer timestamp, already represents it. A replacement redacts the old
	// reaction at the new one's timestamp before writing the replacement.
	err = tx.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM most_item prior
		WHERE prior.relates_to = ? AND prior.relation_type = 'reaction'
			AND prior.conversation_id = ? AND prior.account_id = ? AND prior.sender_identity_id = ?
			AND ((prior.summary = ? AND (prior.ts >= ? OR NOT EXISTS (
					SELECT 1 FROM most_item d WHERE d.conversation_id = prior.conversation_id
						AND d.relates_to = prior.native_id AND `+confirmedRedaction+`)))
				OR EXISTS (SELECT 1 FROM most_item d WHERE d.conversation_id = prior.conversation_id
					AND d.relates_to = prior.native_id AND d.ts = ? AND `+confirmedRedaction+`))
	)`, it.RelatesTo, it.ConversationID, it.AccountID, *it.SenderIdentityID, it.Summary, it.TS, it.TS).Scan(&duplicate)
	if err != nil || duplicate {
		return "", err
	}
	line := reactionLine(it.Summary, eventType, msgType)
	var payload map[string]json.RawMessage
	if err = json.Unmarshal(it.Payload, &payload); err != nil || payload == nil {
		return "", err
	}
	payload[reactionLineField], err = json.Marshal(line)
	if err != nil {
		return "", err
	}
	it.Payload, err = json.Marshal(payload)
	if err != nil {
		return "", err
	}
	it.Kind = KindReactionActivity
	return line, nil
}

func reactionLine(key, eventType, msgType string) string {
	target := "message"
	switch {
	case eventType == "m.sticker":
		target = "sticker"
	case msgType == "m.image":
		target = "photo"
	case msgType == "m.video":
		target = "video"
	case msgType == "m.audio":
		target = "audio message"
	case msgType == "m.file":
		target = "file"
	}
	key = strings.TrimSpace(key)
	switch base := strings.TrimRight(key, "\ufe0f🏻🏼🏽🏾🏿"); base {
	case "👍":
		return "liked your " + target
	case "❤":
		return "loved your " + target
	}
	// Custom keys may be names or URLs. Only short emoji-style symbols belong in the preview.
	if utf8.RuneCountInString(key) <= 12 && strings.IndexFunc(key, func(r rune) bool {
		return !unicode.IsSymbol(r) && !unicode.IsMark(r) && r != '\u200d'
	}) == -1 {
		return "reacted " + key + " to your " + target
	}
	return "reacted to your " + target
}
