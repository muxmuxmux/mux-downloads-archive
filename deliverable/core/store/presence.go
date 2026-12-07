package store

import (
	"context"
	"encoding/json"
)

// PresenceIdentity is one identity a received presence snapshot reports as online.
type PresenceIdentity struct {
	AccountID string
	NativeID  string
}

// DiscordOnline lists the Discord friends whose current gateway snapshot says online. Idle, do
// not disturb, invisible and offline are not online (chat-networks.md "Contact presence").
func (s *Store) DiscordOnline(ctx context.Context, nowMS int64) ([]PresenceIdentity, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT b.account_id, i.native_id, b.body FROM most_profile_about b
		JOIN most_identity i ON i.id = b.identity_id
		JOIN most_account a ON a.id = b.account_id AND a.network = i.network
		WHERE i.network = 'discord' AND b.body <> '' AND b.updated_ts <= ?
		ORDER BY b.account_id, i.native_id`, nowMS)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PresenceIdentity
	for rows.Next() {
		var row PresenceIdentity
		var body string
		if err := rows.Scan(&row.AccountID, &row.NativeID, &body); err != nil {
			return nil, err
		}
		if DiscordPresenceOnline(body) {
			out = append(out, row)
		}
	}
	return out, rows.Err()
}

// DiscordPresenceOnline reports whether a Discord snapshot's presence is exactly online.
func DiscordPresenceOnline(body string) bool {
	var snapshot struct{ Presence string }
	return json.Unmarshal([]byte(body), &snapshot) == nil && snapshot.Presence == "Online"
}

// PresencePerson is the person behind an online identity.
type PresencePerson struct {
	ID     int64
	Name   string
	Avatar string
}

// PeopleForIdentities resolves known identities of a network to their people, skipping the
// user's own person. The account must belong to that network.
func (s *Store) PeopleForIdentities(ctx context.Context, network, accountID string, nativeIDs []string) ([]PresencePerson, error) {
	if len(nativeIDs) == 0 {
		return nil, nil
	}
	args := []any{network, accountID}
	for _, id := range nativeIDs {
		args = append(args, id)
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT DISTINCT p.id, p.display_name, p.avatar FROM most_identity i
		JOIN most_person_identity pi ON pi.identity_id = i.id
		JOIN most_person p ON p.id = pi.person_id
		WHERE i.network = ? AND p.is_self = 0
			AND EXISTS (SELECT 1 FROM most_account a WHERE a.id = ? AND a.network = i.network)
			AND i.native_id IN (`+placeholders(len(nativeIDs))+`)
		ORDER BY p.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PresencePerson
	for rows.Next() {
		var p PresencePerson
		if err := rows.Scan(&p.ID, &p.Name, &p.Avatar); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// RecentDirectContacts lists the native IDs of the account's one-to-one chat partners, most
// recent chat first, up to limit. The user's own identity is left out.
func (s *Store) RecentDirectContacts(ctx context.Context, accountID string, limit int) ([]string, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT i.native_id FROM most_conversation c
		JOIN most_conversation_identity ci ON ci.conversation_id = c.id
		JOIN most_identity i ON i.id = ci.identity_id
		WHERE c.account_id = ? AND c.kind = 'dm'
			AND NOT EXISTS (SELECT 1 FROM most_request_chat rc WHERE rc.conversation_id = c.id)
			AND NOT EXISTS (SELECT 1 FROM most_person_identity pi JOIN most_person p ON p.id = pi.person_id
				WHERE pi.identity_id = i.id AND p.is_self = 1)
		GROUP BY i.native_id
		ORDER BY MAX(c.last_activity_ts) DESC, i.native_id
		LIMIT ?`, accountID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
