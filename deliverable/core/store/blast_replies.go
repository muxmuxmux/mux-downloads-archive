package store

import "context"

type BlastIncoming struct {
	GroupID     int64
	GroupName   string
	BroadcastID int64
	ItemID      int64
	TS          int64
	Association string
}

// BlastIncomingItems derives the projection from original provider items, including an own-device
// send learned later. Its result is never emitted as a second source item or repeat notification.
func (s *Store) BlastIncomingItems(ctx context.Context, groupID, itemID int64) ([]BlastIncoming, error) {
	rows, err := s.DB.QueryContext(ctx, `
WITH lanes AS (
	SELECT r.conversation_id, lane.account_id, MIN(o.ts) AS first_ts, MIN(o.id) AS first_id
	FROM most_blast_recipient r
	JOIN most_blast_saved_send b ON b.blast_id = r.blast_id
	JOIN most_blast_route lane ON lane.recipient_id = r.id
	JOIN most_blast_attempt a ON a.recipient_id = r.id
	JOIN most_item o ON o.native_id = a.item_native_id
		AND o.conversation_id = r.conversation_id AND o.account_id = lane.account_id
		AND o.send_status IN ('sent', 'delivered', 'read')
	WHERE (?1 = 0 OR b.group_id = ?1)
		AND (?2 = 0 OR r.conversation_id = (SELECT conversation_id FROM most_item WHERE id = ?2))
	GROUP BY r.conversation_id, lane.account_id
), candidates AS (
	SELECT i.id, i.conversation_id, i.account_id, i.ts, i.kind,
		CASE WHEN NOT json_valid(i.payload) THEN ''
			WHEN i.kind = 'email' THEN COALESCE(json_extract(i.payload, '$.in_reply_to'), '')
			WHEN COALESCE(json_extract(i.payload, '$."m.relates_to".is_falling_back'), 0) = 0
				THEN COALESCE(json_extract(i.payload, '$."m.relates_to"."m.in_reply_to".event_id'), '')
			ELSE '' END AS quote
	FROM lanes lane JOIN most_item i ON i.conversation_id = lane.conversation_id AND i.account_id = lane.account_id
	WHERE i.from_me = 0 AND i.relation_type = '' AND i.kind IN ('message', 'email')
		AND (?2 = 0 OR i.id = ?2)
		AND (i.ts >= lane.first_ts OR i.id > lane.first_id)
		AND NOT EXISTS (SELECT 1 FROM most_item redaction WHERE redaction.relates_to = i.native_id AND redaction.relation_type = 'redaction')
), quote_targets AS (
	SELECT i.id AS incoming_id, COUNT(*) AS target_count, a.recipient_id, o.native_id
	FROM candidates i
	JOIN most_item o ON o.conversation_id = i.conversation_id AND o.account_id = i.account_id
		AND o.kind = i.kind AND o.relation_type = ''
	LEFT JOIN most_blast_attempt a ON a.item_native_id = o.native_id
	WHERE i.quote <> '' AND (CASE WHEN i.kind = 'email' AND json_valid(o.payload)
		THEN json_extract(o.payload, '$.message_id') WHEN i.kind = 'message' THEN o.native_id END) = i.quote
	GROUP BY i.id
), latest AS (
	SELECT i.*, CASE WHEN i.quote = '' OR (q.target_count = 1 AND q.recipient_id IS NULL) THEN (
		SELECT o.ts FROM most_item o
		WHERE o.conversation_id = i.conversation_id AND o.account_id = i.account_id AND o.ts <= i.ts
		AND o.from_me = 1 AND o.relation_type = '' AND o.kind IN ('message', 'email')
		AND o.send_status IN ('', 'sent', 'delivered', 'read')
		ORDER BY o.ts DESC LIMIT 1
	) END AS sent_ts
	FROM candidates i LEFT JOIN quote_targets q ON q.incoming_id = i.id
), matches AS (
	SELECT i.id, i.ts, b.group_id, b.blast_id, 'quote' AS association
	FROM latest i
	JOIN quote_targets q ON q.incoming_id = i.id AND q.target_count = 1
	JOIN most_blast_recipient r ON r.id = q.recipient_id AND r.conversation_id = i.conversation_id
	JOIN most_blast_saved_send b ON b.blast_id = r.blast_id
	JOIN most_item o ON o.native_id = q.native_id AND o.send_status IN ('sent', 'delivered', 'read')
	UNION ALL
	SELECT i.id, i.ts, b.group_id, b.blast_id, 'inferred'
	FROM latest i
	JOIN most_item o ON o.conversation_id = i.conversation_id AND o.account_id = i.account_id AND o.ts = i.sent_ts
		AND o.from_me = 1 AND o.relation_type = '' AND o.kind IN ('message', 'email')
		AND o.send_status IN ('sent', 'delivered', 'read')
	JOIN most_blast_attempt a ON a.item_native_id = o.native_id
	JOIN most_blast_recipient r ON r.id = a.recipient_id AND r.conversation_id = i.conversation_id
	JOIN most_blast_saved_send b ON b.blast_id = r.blast_id
	WHERE i.sent_ts < i.ts AND NOT EXISTS (
		SELECT 1 FROM most_item other WHERE other.conversation_id = i.conversation_id AND other.account_id = i.account_id
		AND other.ts = i.sent_ts AND other.id <> o.id AND other.from_me = 1 AND other.relation_type = ''
		AND other.kind IN ('message', 'email') AND other.send_status IN ('', 'sent', 'delivered', 'read')
	)
), unique_matches AS (
	SELECT id, ts, group_id, blast_id, association FROM matches GROUP BY id HAVING COUNT(*) = 1
)
SELECT m.id, m.ts, m.group_id, g.name, m.blast_id, m.association
FROM unique_matches m JOIN most_blast_group g ON g.id = m.group_id
WHERE ?1 = 0 OR m.group_id = ?1 ORDER BY m.ts, m.id`, groupID, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BlastIncoming
	for rows.Next() {
		var x BlastIncoming
		if err = rows.Scan(&x.ItemID, &x.TS, &x.GroupID, &x.GroupName, &x.BroadcastID, &x.Association); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (s *Store) HasBlastRoute(ctx context.Context, conversationID int64) bool {
	var ok bool
	_ = s.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM most_blast_recipient r
		JOIN most_blast_route lane ON lane.recipient_id = r.id WHERE r.conversation_id = ?)`, conversationID).Scan(&ok)
	return ok
}

type HeldBlastCount struct {
	GroupID   int64
	GroupName string
	Total     int
	Unseen    int
}

func (s *Store) RecordHeldBlastNotice(ctx context.Context, itemID, groupID int64) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO most_blast_held_notice (item_id, group_id) VALUES (?, ?) ON CONFLICT DO NOTHING`, itemID, groupID)
	return err
}

func (s *Store) HeldBlastCounts(ctx context.Context, from, to, chatStart, emailStart int64) (map[int64][]HeldBlastCount, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT i.conversation_id, n.group_id, g.name, COUNT(*),
		SUM(CASE WHEN i.id > g.seen_item_id THEN 1 ELSE 0 END)
		FROM most_blast_held_notice n JOIN most_item i ON i.id = n.item_id
		JOIN most_blast_group g ON g.id = n.group_id
		WHERE i.ts >= ? AND i.ts < ? AND i.ts >= CASE i.kind WHEN 'email' THEN ? ELSE ? END
		GROUP BY i.conversation_id, n.group_id, g.name`, from, to, emailStart, chatStart)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]HeldBlastCount{}
	for rows.Next() {
		var id int64
		var b HeldBlastCount
		if err = rows.Scan(&id, &b.GroupID, &b.GroupName, &b.Total, &b.Unseen); err != nil {
			return nil, err
		}
		out[id] = append(out[id], b)
	}
	return out, rows.Err()
}
