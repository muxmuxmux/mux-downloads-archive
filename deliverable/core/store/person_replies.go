package store

import (
	"context"
	"encoding/json"
)

// PersonReplyMessage holds only the fields needed by the on-device ranker.
type PersonReplyMessage struct {
	SentMessage
	Settled bool
}

// PersonReplyHistory reads a bounded recent sample in the same account and person scope as
// the merged timeline. It excludes redacted messages and keeps the newest chat across routes.
func (s *Store) PersonReplyHistory(ctx context.Context, personID int64, profileID string, since, before int64) ([]PersonReplyMessage, error) {
	snapshot, done, err := s.readSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	scope, err := snapshot.PersonMultiSendScope(ctx, personID, profileID)
	if err != nil || len(scope) == 0 {
		return nil, err
	}
	ids := make([]int64, 0, len(scope))
	for id := range scope {
		ids = append(ids, id)
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := snapshot.queryer().QueryContext(ctx, `
		SELECT it.conversation_id, it.native_id, it.from_me, it.ts, substr(it.summary, 1, 4096),
			COALESCE(CASE WHEN json_valid(it.payload) THEN json_extract(it.payload, '$.msgtype') END, ''),
			it.event_type, it.blob_ref, it.send_status IN ('', 'sent', 'delivered', 'read')
		FROM most_item it JOIN most_conversation c ON c.id = it.conversation_id
		JOIN most_account a ON a.id = c.account_id AND a.id = it.account_id
		WHERE it.conversation_id IN (SELECT value FROM json_each(?))
			AND c.kind = 'dm' AND a.network NOT IN ('github', 'localsend')
			AND it.kind = 'message' AND it.ts BETWEEN ? AND ? AND `+searchableItemSQL+`
		ORDER BY it.ts DESC, it.id DESC LIMIT 120`, string(raw), since, before)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PersonReplyMessage
	for rows.Next() {
		var m PersonReplyMessage
		var eventType, blobRef string
		if err = rows.Scan(&m.ConversationID, &m.NativeID, &m.FromMe, &m.TS, &m.Text, &m.MsgType,
			&eventType, &blobRef, &m.Settled); err != nil {
			return nil, err
		}
		switch {
		case eventType == "m.sticker":
			m.MsgType = "m.sticker"
		case m.MsgType == "" && blobRef != "":
			m.MsgType = "attachment"
		case m.MsgType == "":
			m.MsgType = "m.text"
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
