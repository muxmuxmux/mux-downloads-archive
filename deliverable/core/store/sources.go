package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

// Store helpers for the native sources (sources/…): per-account sync state and the item, identity
// and conversation writes email and contacts need beyond what localmx uses.

// SourceState reads one value of a source's sync state ("" when unset).
func (s *Store) SourceState(ctx context.Context, accountID, key string) (string, error) {
	var v string
	err := s.DB.QueryRowContext(ctx, `SELECT value FROM most_source_state WHERE account_id = ? AND key = ?`, accountID, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func (s *Store) SetSourceState(ctx context.Context, accountID, key, value string) error {
	_, err := s.DB.ExecContext(ctx, `
		INSERT INTO most_source_state (account_id, key, value) VALUES (?, ?, ?)
		ON CONFLICT (account_id, key) DO UPDATE SET value = excluded.value`, accountID, key, value)
	return err
}

// SourceStateJSON decodes a JSON state value into v; ok is false when unset.
func (s *Store) SourceStateJSON(ctx context.Context, accountID, key string, v any) (bool, error) {
	raw, err := s.SourceState(ctx, accountID, key)
	if err != nil || raw == "" {
		return false, err
	}
	return true, json.Unmarshal([]byte(raw), v)
}

func (s *Store) SetSourceStateJSON(ctx context.Context, accountID, key string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.SetSourceState(ctx, accountID, key, string(data))
}

// ListAccountsByNetwork returns the accounts of one network.
func (s *Store) ListAccountsByNetwork(ctx context.Context, network string) ([]*Account, error) {
	all, err := s.ListAccounts(ctx)
	if err != nil {
		return nil, err
	}
	out := []*Account{}
	for _, a := range all {
		if a.Network == network {
			out = append(out, a)
		}
	}
	return out, nil
}

// AddItemIdentity links a participant to an item with a role (from, to, cc, bcc, …).
func (s *Store) AddItemIdentity(ctx context.Context, itemID, identityID int64, role string) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO most_item_identity (item_id, identity_id, role) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, itemID, identityID, role)
	return err
}

// UpdateItemContent replaces an item's payload and summary (an email whose flags or labels changed,
// or a sent email that came back from the server).
func (s *Store) UpdateItemContent(ctx context.Context, itemID int64, summary string, payload json.RawMessage, blobRef string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE most_item SET summary = ?, payload = ?, blob_ref = CASE WHEN ? <> '' THEN ? ELSE blob_ref END WHERE id = ?`,
		summary, string(payload), blobRef, blobRef, itemID)
	return err
}

// SetItemPayload replaces an item's payload.
func (s *Store) SetItemPayload(ctx context.Context, itemID int64, payload json.RawMessage) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE most_item SET payload = ? WHERE id = ?`, string(payload), itemID)
	return err
}

// ConversationItems returns every timeline item of a conversation, oldest first, without folding.
func (s *Store) ConversationItems(ctx context.Context, convID int64) ([]*Item, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+itemCols+itemFrom+` WHERE it.conversation_id = ? AND it.relation_type = '' ORDER BY it.ts, it.id`, convID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Item{}
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// SetConversationUnreadCount sets the unread count to an exact value (email threads count their
// unseen messages).
func (s *Store) SetConversationUnreadCount(ctx context.Context, id int64, n int) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE most_conversation SET unread_count =
		CASE WHEN `+unreadStartExists+` THEN MAX(unread_count, ?) ELSE ? END WHERE id = ?`, n, n, id)
	return err
}

// SetConversationThread stores a conversation's thread classification (views.md).
func (s *Store) SetConversationThread(ctx context.Context, id int64, threadKind string, personID *int64) error {
	var p any
	if personID != nil {
		p = *personID
	}
	_, err := s.DB.ExecContext(ctx, `UPDATE most_conversation SET thread_kind = ?, thread_person_id = ? WHERE id = ?`, threadKind, p, id)
	return err
}

// ConversationsOfAccount lists the conversation IDs of an account.
func (s *Store) ConversationsOfAccount(ctx context.Context, accountID string) ([]int64, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id FROM most_conversation WHERE account_id = ?`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// IdentitiesWithPrefix lists the identities of a network whose native ID starts with prefix.
func (s *Store) IdentitiesWithPrefix(ctx context.Context, network, prefix string) ([]*Identity, error) {
	esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(prefix)
	rows, err := s.DB.QueryContext(ctx, `SELECT id, network, native_id, COALESCE(mxid, ''), display_name, avatar FROM most_identity
		WHERE network = ? AND native_id LIKE ? ESCAPE '\' ORDER BY id`, network, esc+"%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Identity
	for rows.Next() {
		var i Identity
		if err = rows.Scan(&i.ID, &i.Network, &i.NativeID, &i.MXID, &i.DisplayName, &i.Avatar); err != nil {
			return nil, err
		}
		out = append(out, &i)
	}
	return out, rows.Err()
}

// DeleteIdentity removes an identity with its keys and person links.
func (s *Store) DeleteIdentity(ctx context.Context, id int64) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM most_identity WHERE id = ?`, id)
	return err
}

// DeleteItem removes one item (an email deleted on the server or by the user).
func (s *Store) DeleteItem(ctx context.Context, id int64) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM most_item WHERE id = ?`, id)
	return err
}

// DeleteConversation removes a conversation with its items (an email thread with no messages left).
func (s *Store) DeleteConversation(ctx context.Context, id int64) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `DELETE FROM most_pref WHERE scope = ? AND key = CAST(? AS TEXT)`, UnreadFromScope, id); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM most_conversation WHERE id = ?`, id); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.conversationChanged(id)
	return nil
}

// RefreshConversationActivity recomputes a conversation's last activity from its remaining items.
func (s *Store) RefreshConversationActivity(ctx context.Context, id int64) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE most_conversation SET last_activity_ts = COALESCE(
		(SELECT MAX(ts) FROM most_item WHERE conversation_id = ? AND relation_type = '' AND kind <> 'pending'), 0) WHERE id = ?`, id, id)
	return err
}

// MoveItem moves an item and its relations into another conversation (a sent email joining its
// Gmail thread).
func (s *Store) MoveItem(ctx context.Context, itemID, convID int64) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE most_item SET conversation_id = ? WHERE id = ? OR relates_to = (SELECT native_id FROM most_item WHERE id = ?)`,
		convID, itemID, itemID)
	if err == nil {
		s.conversationChanged(convID)
	}
	return err
}

// DeleteAccountData deletes an account and everything stored for it on this device: its
// conversations (their items follow by cascade) and its source state (login-and-health.md
// "Account settings"). Identities and persons stay; regrouping drops what no longer applies.
func (s *Store) DeleteAccountData(ctx context.Context, accountID string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if strings.HasPrefix(accountID, CalendarFeedNetwork+":") {
		if _, err = tx.ExecContext(ctx, `DELETE FROM most_profile_member WHERE member_key = ?`, "acct:"+accountID); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM most_pref
			WHERE scope LIKE 'calendar.workspace/%' AND key = ?`, "show/"+accountID); err != nil {
			return err
		}
	}
	for _, q := range []string{
		`DELETE FROM most_pref WHERE scope = 'unread_from' AND key IN
			(SELECT CAST(id AS TEXT) FROM most_conversation WHERE account_id = ?)`,
		`DELETE FROM most_item WHERE account_id = ?`,
		`DELETE FROM most_conversation WHERE account_id = ?`,
		`DELETE FROM most_source_state WHERE account_id = ?`,
		`DELETE FROM most_request WHERE account_id = ?`,
		`DELETE FROM most_mail_correspondent WHERE account_id = ?`,
		`DELETE FROM most_mail_pair WHERE account_id = ?`,
		`DELETE FROM most_mail_seen WHERE account_id = ?`,
		`DELETE FROM most_account WHERE id = ?`,
	} {
		if _, err = tx.ExecContext(ctx, q, accountID); err != nil {
			return err
		}
	}
	importID := FileImportAccountID(accountID)
	if err = deleteFileImportRows(ctx, tx, importID, 1<<63-1); err != nil {
		return err
	}
	if err = deleteFileImportState(ctx, tx, importID); err != nil {
		return err
	}
	return tx.Commit()
}

// SourceStatesWithPrefix returns an account's sync-state values whose key starts with prefix, by key.
func (s *Store) SourceStatesWithPrefix(ctx context.Context, accountID, prefix string) (map[string]string, error) {
	esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(prefix)
	rows, err := s.DB.QueryContext(ctx, `SELECT key, value FROM most_source_state WHERE account_id = ? AND key LIKE ? ESCAPE '\' AND value <> ''`,
		accountID, esc+"%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err = rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

// IdentityIDsByNative maps native IDs of one network to their identity IDs; unknown ones are absent.
func (s *Store) IdentityIDsByNative(ctx context.Context, network string, nativeIDs []string) (map[string]int64, error) {
	out := make(map[string]int64, len(nativeIDs))
	for start := 0; start < len(nativeIDs); start += 500 {
		chunk := nativeIDs[start:min(start+500, len(nativeIDs))]
		args := make([]any, 0, len(chunk)+1)
		args = append(args, network)
		for _, n := range chunk {
			args = append(args, n)
		}
		rows, err := s.DB.QueryContext(ctx, `SELECT native_id, id FROM most_identity WHERE network = ? AND native_id IN (`+placeholders(len(chunk))+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var native string
			var identityID int64
			if err = rows.Scan(&native, &identityID); err != nil {
				rows.Close()
				return nil, err
			}
			out[native] = identityID
		}
		if err = rows.Close(); err != nil {
			return nil, err
		}
	}
	return out, nil
}
