package store

import (
	"context"
	"encoding/json"
)

// emailAddressItems selects messages by their synced participants. The incoming
// sender and outgoing To/CC roles are deliberately kept separate.
const emailAddressItems = `
	SELECT it.id, it.sender_identity_id AS identity_id
	FROM most_identity_key k JOIN most_item it ON it.sender_identity_id = k.identity_id
	WHERE k.type = 'email' AND k.value = ?1 AND it.from_me = 0
	AND it.kind = 'email' AND it.account_id IN (SELECT value FROM json_each(?2)) AND ` + searchableItemSQL + `
	UNION
	SELECT it.id, mi.identity_id
	FROM most_identity_key k JOIN most_item_identity mi ON mi.identity_id = k.identity_id
	JOIN most_item it ON it.id = mi.item_id
	WHERE k.type = 'email' AND k.value = ?1 AND mi.role IN ('to', 'cc') AND it.from_me = 1
	AND it.kind = 'email' AND it.account_id IN (SELECT value FROM json_each(?2)) AND ` + searchableItemSQL

// EmailAddressPeople returns people and their matching identities whose exact
// address is known from an allowed account or a local address book.
func (s *Store) EmailAddressPeople(ctx context.Context, address string, mailAccounts, sourceAccounts []string, localCards bool) (map[int64][]int64, error) {
	mail, err := json.Marshal(mailAccounts)
	if err != nil {
		return nil, err
	}
	sources, err := json.Marshal(sourceAccounts)
	if err != nil {
		return nil, err
	}
	rows, err := s.queryer().QueryContext(ctx, `
		SELECT p.id, k.identity_id FROM most_identity_key k
		JOIN most_person_identity pi ON pi.identity_id = k.identity_id
		JOIN most_person p ON p.id = pi.person_id AND p.is_self = 0
		JOIN most_identity i ON i.id = k.identity_id
		WHERE k.type = 'email' AND k.value = ?1 AND (
			(?4 AND i.network IN ('androidcontacts', 'maccontacts', 'qrcontacts'))
			OR k.identity_id IN (SELECT identity_id FROM (`+emailAddressItems+`))
			OR EXISTS (SELECT 1 FROM most_identity_source src
				WHERE src.identity_id = k.identity_id AND src.origin IN ('chat', 'card', 'directory', 'email')
				AND src.account_id IN (SELECT value FROM json_each(?3)))
		) ORDER BY p.id, i.network NOT IN ('androidcontacts', 'maccontacts', 'qrcontacts'), i.id
	`, address, string(mail), string(sources), localCards)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]int64{}
	for rows.Next() {
		var personID, identityID int64
		if err := rows.Scan(&personID, &identityID); err != nil {
			return nil, err
		}
		out[personID] = append(out[personID], identityID)
	}
	return out, rows.Err()
}

// EmailAddressTimeline pages mail directly associated with the address in the
// allowed mailboxes. A different message in the same provider thread is excluded.
func (s *Store) EmailAddressTimeline(ctx context.Context, address string, accounts []string, q TimelineQuery) ([]*TimelineEntry, error) {
	out := []*TimelineEntry{}
	if len(accounts) == 0 {
		return out, nil
	}
	allowed, err := json.Marshal(accounts)
	if err != nil {
		return nil, err
	}
	items, err := s.timelineItems(ctx, "it.id IN (SELECT id FROM ("+emailAddressItems+"))", []any{address, string(allowed)}, q)
	if err != nil || len(items) == 0 {
		return out, err
	}
	networks, err := s.accountNetworks(ctx)
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		out = append(out, &TimelineEntry{Type: "item", TS: item.TS, Network: networks[item.AccountID], Item: item})
	}
	return out, nil
}
