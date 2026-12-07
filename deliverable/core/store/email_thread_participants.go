package store

import (
	"context"
	"strings"
)

// ThreadEmails lists the visible emails of one thread in time order, for its participant
// baseline and change points (email.md "Thread participants").
func (s *Store) ThreadEmails(ctx context.Context, conversationID int64) ([]*Item, error) {
	rows, err := s.queryer().QueryContext(ctx, `SELECT it.id, it.account_id, it.from_me, it.ts, it.payload, it.blob_ref,
			it.sender_identity_id
		FROM most_item it
		WHERE it.conversation_id = ? AND it.kind = 'email' AND `+searchableItemSQL+`
		ORDER BY it.ts, it.id`, conversationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Item
	for rows.Next() {
		it := &Item{ConversationID: conversationID, Kind: "email"}
		var payload string
		if err := rows.Scan(&it.ID, &it.AccountID, &it.FromMe, &it.TS, &payload, &it.BlobRef, &it.SenderIdentityID); err != nil {
			return nil, err
		}
		it.Payload = []byte(payload)
		out = append(out, it)
	}
	return out, rows.Err()
}

// SelfEmailAddresses returns the user's own normalised email addresses: those the user marked
// as their own and those of the self person. Account addresses are added by the caller.
func (s *Store) SelfEmailAddresses(ctx context.Context) (map[string]bool, error) {
	rows, err := s.queryer().QueryContext(ctx, `
		SELECT native_id FROM most_self_identity WHERE state = 'mine' AND native_id LIKE '%@%'
		UNION
		SELECT k.value FROM most_identity_key k
		JOIN most_person_identity pi ON pi.identity_id = k.identity_id
		JOIN most_person p ON p.id = pi.person_id AND p.is_self = 1
		WHERE k.type = 'email'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var addr string
		if err := rows.Scan(&addr); err != nil {
			return nil, err
		}
		if addr = strings.ToLower(strings.TrimSpace(addr)); addr != "" {
			out[addr] = true
		}
	}
	return out, rows.Err()
}

// PersonsPinnedInitials reports which of the persons pinned initials as their picture
// (views.md "Choose photo"), so no automatic picture replaces them.
func (s *Store) PersonsPinnedInitials(ctx context.Context, persons []int64) (map[int64]bool, error) {
	out := map[int64]bool{}
	if len(persons) == 0 {
		return out, nil
	}
	args := make([]any, 0, len(persons))
	for _, p := range persons {
		args = append(args, p)
	}
	rows, err := s.queryer().QueryContext(ctx, `SELECT DISTINCT pi.person_id FROM most_person_identity pi
		JOIN most_identity member ON member.id = pi.identity_id
		JOIN most_pref pref ON pref.scope = 'person:' || member.network || '/' || member.native_id AND pref.key = 'photo'
		WHERE pi.person_id IN (`+placeholders(len(persons))+`)
			AND CASE WHEN json_valid(pref.value) THEN json_extract(pref.value, '$.logo') END = 'initials'`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}
