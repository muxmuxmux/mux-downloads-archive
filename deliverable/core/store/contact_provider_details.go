package store

import (
	"context"
	"encoding/json"
	"time"
)

// ContactProviderField is a stored assertion about a contact received through one account.
type ContactProviderField struct {
	IdentityID                   int64
	AccountID, Account, Network  string
	Collection, Key, Kind, Value string
}

func (s *Store) ContactProviderFields(ctx context.Context, personID int64, accounts map[string]bool, all bool, now time.Time) ([]ContactProviderField, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT r.identity_id, a.id, a.remote_name, a.network, p.collection, r.native_key, f.predicate, f.value
		FROM most_person_identity pi
		JOIN most_provider_record r ON r.identity_id=pi.identity_id AND r.kind='identity'
		JOIN most_provider_fact f USING (stream_id,native_key)
		JOIN most_provider_stream p ON p.id=r.stream_id
		JOIN most_account a ON a.id=p.account_id
		WHERE pi.person_id=?
		UNION ALL
		SELECT b.identity_id, a.id, a.remote_name, a.network, 'profile', '',
			CASE WHEN a.network IN ('slack', 'github', 'gmail', 'outlook', 'imap', 'pop3') THEN 'profile.status' ELSE 'profile.bio' END, b.body
		FROM most_person_identity pi JOIN most_profile_about b ON b.identity_id=pi.identity_id
		JOIN most_account a ON a.id=b.account_id
		WHERE pi.person_id=? AND a.network<>'discord' AND b.updated_ts <= ? AND b.body<>''
			AND (b.expires_ts=0 OR b.expires_ts>?)
			AND (a.network<>'whatsapp' OR b.updated_ts>?)
		ORDER BY 4,2,5,6,7,8`,
		personID, personID, now.UnixMilli(), now.UnixMilli(), now.Add(-whatsappAboutFreshness).UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var fields []ContactProviderField
	for rows.Next() {
		var f ContactProviderField
		if err := rows.Scan(&f.IdentityID, &f.AccountID, &f.Account, &f.Network, &f.Collection, &f.Key, &f.Kind, &f.Value); err != nil {
			return nil, err
		}
		if all || accounts[f.AccountID] {
			fields = append(fields, f)
		}
	}
	return fields, rows.Err()
}

// ScopedContactNames reads provider names for shared identities using only authorized accounts.
func (s *Store) ScopedContactNames(ctx context.Context, ids []int64, accounts map[string]bool) (map[int64][]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	keys, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT r.identity_id, p.account_id, f.value
		FROM json_each(?) wanted
		JOIN most_provider_record r ON r.identity_id = wanted.value AND r.kind = 'identity'
		JOIN most_provider_fact f USING (stream_id,native_key)
		JOIN most_provider_stream p ON p.id = r.stream_id
		WHERE f.predicate = 'contact.name' ORDER BY r.identity_id, p.account_id, f.value`, string(keys))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]string{}
	for rows.Next() {
		var id int64
		var account, name string
		if err := rows.Scan(&id, &account, &name); err != nil {
			return nil, err
		}
		if accounts[account] {
			out[id] = append(out[id], name)
		}
	}
	return out, rows.Err()
}
