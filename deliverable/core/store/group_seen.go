package store

import (
	"context"
	"encoding/json"
	"slices"
)

type GroupReadPosition struct {
	ConversationID int64  `json:"conversation_id"`
	ItemID         int64  `json:"item_id"`
	IdentityID     int64  `json:"identity_id"`
	Network        string `json:"network"`
	Name           string `json:"name"`
	Avatar         string `json:"avatar,omitempty"`
	FallbackAvatar string `json:"fallback_avatar,omitempty"`
}

// GroupSeen scopes native group rooms and their readers in one read snapshot.
func (s *Store) GroupSeen(ctx context.Context, id int64, exact bool, profile string, q TimelineQuery, ownerMXID string) ([]GroupReadPosition, error) {
	snapshot, done, err := s.readSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	scope, args := `c.id = ?`, []any{id}
	if !exact {
		scope = `(c.id = ? OR c.thread_group_id = (SELECT thread_group_id FROM most_conversation WHERE id = ?))`
		args = append(args, id)
	}
	convs, err := snapshot.liteConversations(ctx, scope+` AND c.kind = 'group'
		AND EXISTS (SELECT 1 FROM most_group_read_position p WHERE p.conversation_id = c.id)`, args...)
	if err != nil {
		return nil, err
	}
	var membership *Membership
	if len(convs) > 0 && profile != "" && profile != EverythingProfile {
		membership, err = snapshot.LoadMembership(ctx)
		if err != nil {
			return nil, err
		}
	}
	var ids []int64
	for _, conv := range convs {
		if membership != nil && !membership.In(conv, profile) ||
			len(q.AccountIDs) > 0 && !slices.Contains(q.AccountIDs, conv.AccountID) ||
			len(q.Networks) > 0 && !slices.Contains(q.Networks, conv.Network) {
			continue
		}
		ids = append(ids, conv.ID)
	}
	return snapshot.GroupReadPositions(ctx, ids, ownerMXID)
}

const joinedGroupReadUsersSQL = `
	JOIN most_mx_state owner ON owner.room_id = c.native_id AND owner.type = 'm.room.member' AND owner.state_key = ?
	JOIN most_mx_state reader ON reader.room_id = c.native_id AND reader.type = 'm.room.member' AND reader.state_key = i.mxid`

const visibleReadIdentitySQL = `i.network = a.network AND i.native_id <> COALESCE(a.login_id, '')
	AND NOT EXISTS (SELECT 1 FROM most_request_chat req WHERE req.conversation_id = c.id)
	AND NOT EXISTS (SELECT 1 FROM most_person_identity pi JOIN most_person p ON p.id = pi.person_id
		WHERE pi.identity_id = i.id AND p.is_self = 1)
	AND NOT EXISTS (SELECT 1 FROM most_self_identity s WHERE s.network = i.network AND s.native_id = i.native_id AND s.state = 'mine')`

const visibleGroupReadUsersSQL = `c.kind = 'group' AND i.mxid <> owner.state_key
	AND CASE WHEN json_valid(owner.content) THEN json_extract(owner.content, '$.membership') = 'join' END
	AND CASE WHEN json_valid(reader.content) THEN json_extract(reader.content, '$.membership') = 'join' END
	AND ` + visibleReadIdentitySQL

const readPersonPhotoJoin = ` LEFT JOIN most_person person ON person.id = (
	SELECT MIN(pi.person_id) FROM most_person_identity pi WHERE pi.identity_id = i.id)`

// AdvanceGroupReadPosition records an explicit receipt target from the owning provider route.
// Timeline order is stable when events share the same timestamp. Keep the prior position even
// if its message was removed, so a replay cannot move the reader backwards.
func (s *Store) AdvanceGroupReadPosition(ctx context.Context, convID int64, accountID, ownerMXID, readerMXID, targetNativeID string) (bool, error) {
	result, err := s.DB.ExecContext(ctx, `
		INSERT INTO most_group_read_position (conversation_id, reader_identity_id, item_native_id, item_id, item_ts)
		SELECT c.id, i.id, it.native_id, it.id, it.ts
		FROM most_conversation c
		JOIN most_account a ON a.id = c.account_id
		JOIN most_item it ON it.conversation_id = c.id AND it.account_id = c.account_id AND it.native_id = ?
		JOIN most_identity i ON i.mxid = ?`+joinedGroupReadUsersSQL+`
		WHERE c.id = ? AND c.account_id = ? AND it.kind = 'message'
			AND `+searchableItemSQL+` AND `+visibleGroupReadUsersSQL+`
		ON CONFLICT(conversation_id, reader_identity_id) DO UPDATE SET
			item_native_id = excluded.item_native_id, item_id = excluded.item_id, item_ts = excluded.item_ts
		WHERE (excluded.item_ts, excluded.item_id) > (most_group_read_position.item_ts, most_group_read_position.item_id)`,
		targetNativeID, readerMXID, ownerMXID, convID, accountID)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n > 0, err
}

// GroupReadPositions returns one current position per reader and native conversation. Its
// callers supply only conversations in the active view, including its account and network scope.
func (s *Store) GroupReadPositions(ctx context.Context, convIDs []int64, ownerMXID string) ([]GroupReadPosition, error) {
	out := []GroupReadPosition{}
	if len(convIDs) == 0 {
		return out, nil
	}
	ids, err := json.Marshal(convIDs)
	if err != nil {
		return nil, err
	}
	rows, err := s.queryer().QueryContext(ctx, `
		SELECT c.id, it.id, i.id, i.network,
			COALESCE(NULLIF(json_extract(reader.content, '$.displayname'), ''), i.display_name),
			COALESCE(NULLIF(person.avatar, ''), NULLIF(i.avatar, ''), json_extract(reader.content, '$.avatar_url'), ''),
			COALESCE(NULLIF(i.avatar, ''), json_extract(reader.content, '$.avatar_url'), '')
		FROM most_group_read_position p JOIN most_conversation c ON c.id = p.conversation_id
		JOIN most_account a ON a.id = c.account_id
		JOIN most_item it ON it.id = p.item_id AND it.native_id = p.item_native_id
			AND it.conversation_id = c.id AND it.account_id = c.account_id
		JOIN most_identity i ON i.id = p.reader_identity_id`+joinedGroupReadUsersSQL+readPersonPhotoJoin+`
		WHERE c.id IN (SELECT value FROM json_each(?)) AND it.kind = 'message'
			AND `+searchableItemSQL+` AND `+visibleGroupReadUsersSQL+`
		ORDER BY c.id, it.ts, it.id, i.id`, ownerMXID, string(ids))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var pos GroupReadPosition
		if err := rows.Scan(&pos.ConversationID, &pos.ItemID, &pos.IdentityID, &pos.Network, &pos.Name, &pos.Avatar, &pos.FallbackAvatar); err != nil {
			return nil, err
		}
		out = append(out, pos)
	}
	return out, rows.Err()
}
