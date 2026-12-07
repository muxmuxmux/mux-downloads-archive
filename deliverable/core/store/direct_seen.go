package store

import (
	"context"
	"encoding/json"
	"errors"
)

// DirectSeen projects the newest recorded outgoing read in each direct conversation whose
// exact account and membership establish a single remote reader.
func (s *Store) DirectSeen(ctx context.Context, ids []int64, profile string) ([]GroupReadPosition, error) {
	out := []GroupReadPosition{}
	if len(ids) == 0 {
		return out, nil
	}
	if len(ids) > 512 {
		return nil, errors.New("too many conversations")
	}
	snapshot, done, err := s.readSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	convs, err := snapshot.liteConversations(ctx, `c.id IN (SELECT value FROM json_each(?)) AND c.kind = 'dm'`, string(raw))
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
	scoped := make([]int64, 0, len(convs))
	for _, conv := range convs {
		if membership == nil || membership.In(conv, profile) {
			scoped = append(scoped, conv.ID)
		}
	}
	raw, err = json.Marshal(scoped)
	if err != nil {
		return nil, err
	}

	rows, err := snapshot.queryer().QueryContext(ctx, `
		WITH readers AS (
			SELECT c.id AS conversation_id, MIN(i.id) AS identity_id
			FROM most_conversation c JOIN most_account a ON a.id = c.account_id
			JOIN most_conversation_identity ci ON ci.conversation_id = c.id
			JOIN most_identity i ON i.id = ci.identity_id
			WHERE c.id IN (SELECT value FROM json_each(?)) AND `+visibleReadIdentitySQL+`
			GROUP BY c.id HAVING COUNT(*) = 1
		)
		SELECT c.id, it.id, i.id, i.network,
			COALESCE(NULLIF(i.display_name, ''), NULLIF(c.title, ''), 'Recipient'),
			COALESCE(NULLIF(person.avatar, ''), NULLIF(i.avatar, ''), c.avatar, ''),
			COALESCE(NULLIF(i.avatar, ''), c.avatar, '')
		FROM readers r JOIN most_conversation c ON c.id = r.conversation_id
		JOIN most_identity i ON i.id = r.identity_id`+readPersonPhotoJoin+`
		JOIN most_item it ON it.id = (
			SELECT it.id FROM most_item it
			WHERE it.conversation_id = c.id AND it.account_id = c.account_id AND it.kind = 'message'
				AND it.from_me = 1 AND it.send_status = 'read' AND `+searchableItemSQL+`
			ORDER BY it.ts DESC, it.id DESC LIMIT 1
		)
		ORDER BY c.id`, string(raw))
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
