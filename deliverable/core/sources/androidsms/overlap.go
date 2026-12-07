package androidsms

import (
	"context"
	"database/sql"
	"errors"

	"most/core/store"
)

// ReconcileOverlap drops a local copy only where both sides have one exact message and one common
// validated phone key. An uncertain match keeps the local copy.
func ReconcileOverlap(ctx context.Context, st *store.Store, nativeID string) (int64, error) {
	var id, conv int64
	err := st.DB.QueryRowContext(ctx, `
WITH source AS (
	SELECT i.id, i.account_id, i.conversation_id, i.from_me, i.ts, json_extract(i.payload, '$.body') AS body
	FROM most_item i JOIN most_conversation c ON c.id = i.conversation_id
	WHERE i.native_id = ?1 AND c.kind = 'dm' AND i.kind = 'message' AND i.relation_type = ''
		AND json_valid(i.payload) AND json_extract(i.payload, '$.msgtype') = 'm.text'
		AND EXISTS (SELECT 1 FROM most_account acc WHERE acc.id = ?3)
), peer AS (
	SELECT DISTINCT k.value FROM source s JOIN most_conversation_identity ci ON ci.conversation_id = s.conversation_id
	JOIN most_identity_key k ON k.identity_id = ci.identity_id AND k.type = 'phone' AND k.value LIKE '+%'
	JOIN most_identity ident ON ident.id = ci.identity_id
	WHERE NOT EXISTS (
		SELECT 1 FROM most_person_identity pi JOIN most_person p ON p.id = pi.person_id
		WHERE pi.identity_id = ident.id AND p.is_self = 1
	)
), duplicates AS (
	SELECT i.id, i.conversation_id, a.network
	FROM source s
	JOIN most_conversation c ON c.kind = 'dm' AND c.id IN (
		SELECT ci.conversation_id FROM peer p
		JOIN most_identity_key k ON k.value = p.value AND k.type = 'phone'
		JOIN most_conversation_identity ci ON ci.identity_id = k.identity_id
	)
	JOIN most_account a ON a.id = c.account_id AND a.network IN ('gmessages', ?2)
	JOIN most_item i ON i.conversation_id = c.id AND i.ts = s.ts AND i.from_me = s.from_me
	WHERE i.kind = 'message' AND i.relation_type = '' AND i.send_status NOT IN ('failed', 'pending', 'retrying', 'uncertain')
		AND json_valid(i.payload) AND json_extract(i.payload, '$.msgtype') = 'm.text'
		AND json_extract(i.payload, '$.body') = s.body
)
SELECT id, conversation_id FROM duplicates WHERE network = ?2
	AND (SELECT COUNT(*) FROM peer) = 1
	AND (SELECT COUNT(*) FROM duplicates WHERE network = ?2) = 1
	AND (SELECT COUNT(*) FROM duplicates WHERE network = 'gmessages') = 1`, nativeID, Network, AccountID).Scan(&id, &conv)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	// Delete only the native copy; a bridged message always remains in its original conversation.
	if err = st.DeleteItem(ctx, id); err != nil {
		return 0, err
	}
	if err = st.RefreshConversationActivity(ctx, conv); err != nil {
		return 0, err
	}
	st.MarkThreadsDirty()
	return conv, nil
}
