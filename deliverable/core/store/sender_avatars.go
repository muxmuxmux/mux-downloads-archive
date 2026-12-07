package store

import (
	"context"
	"encoding/json"
)

// SenderAvatar is the local picture for one sender identity in a group or Blast timeline.
type SenderAvatar struct {
	IdentityID int64  `json:"identity_id"`
	PersonID   int64  `json:"person_id,omitempty"`
	Avatar     string `json:"avatar,omitempty"`
	Name       string `json:"name,omitempty"`
}

func (s *Store) SenderAvatars(ctx context.Context, identities []int64) ([]SenderAvatar, error) {
	out := []SenderAvatar{}
	if len(identities) == 0 {
		return out, nil
	}
	raw, err := json.Marshal(identities)
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.QueryContext(ctx, `
		SELECT i.id, COALESCE(p.id, 0),
			CASE WHEN i.network = 'github' THEN i.avatar ELSE COALESCE(NULLIF(p.avatar, ''), i.avatar) END,
			COALESCE(NULLIF(i.display_name, ''), i.native_id)
		FROM most_identity i
		LEFT JOIN most_person p ON p.id = (
			SELECT MIN(pi.person_id) FROM most_person_identity pi WHERE pi.identity_id = i.id)
		WHERE i.id IN (SELECT value FROM json_each(?))`, string(raw))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var sender SenderAvatar
		if err = rows.Scan(&sender.IdentityID, &sender.PersonID, &sender.Avatar, &sender.Name); err != nil {
			return nil, err
		}
		out = append(out, sender)
	}
	return out, rows.Err()
}
