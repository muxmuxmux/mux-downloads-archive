package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

// A person's default send channel (data-model.md "Default send channel"): a preference in most_pref,
// scope "person:<network>/<native_id>" of one of the person's identities, key "default_channel".

const defaultChannelKey = "default_channel"

// DefaultChannel is a person's default send channel: a 1:1 conversation, or an email address.
type DefaultChannel struct {
	// ConversationID is the 1:1, resolved from its native ID; 0 for an email address.
	ConversationID int64  `json:"conversation_id,omitempty"`
	Address        string `json:"address,omitempty"`
	AccountID      string `json:"account_id,omitempty"`
	Peer           string `json:"peer,omitempty"`
}

// storedChannel is the stored value: no local row IDs, so it means the same on every device.
type storedChannel struct {
	Conversation string `json:"conversation,omitempty"`
	Address      string `json:"address,omitempty"`
	Account      string `json:"account,omitempty"`
	Peer         string `json:"peer,omitempty"`
}

// personScopes lists the preference scopes of a person's identities.
func (s *Store) personScopes(ctx context.Context, personID int64) ([]string, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT i.network, i.native_id FROM most_person_identity pi JOIN most_identity i ON i.id = pi.identity_id
		WHERE pi.person_id = ? ORDER BY i.id`, personID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var network, native string
		if err = rows.Scan(&network, &native); err != nil {
			return nil, err
		}
		out = append(out, PersonPinKey(network, native))
	}
	return out, rows.Err()
}

// PersonDefaultChannel returns a person's default send channel, or nil when none is set or the
// conversation it names no longer exists (the composer then falls back silently).
func (s *Store) PersonDefaultChannel(ctx context.Context, personID int64) (*DefaultChannel, error) {
	scopes, err := s.personScopes(ctx, personID)
	if err != nil || len(scopes) == 0 {
		return nil, err
	}
	args := make([]any, 0, len(scopes)+1)
	for _, sc := range scopes {
		args = append(args, sc)
	}
	args = append(args, defaultChannelKey)
	var raw string
	// After a merge the person may hold several; the most recently set wins.
	err = s.DB.QueryRowContext(ctx, `SELECT value FROM most_pref WHERE scope IN (`+placeholders(len(scopes))+`) AND key = ?
		ORDER BY updated_ts DESC LIMIT 1`, args...).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var v storedChannel
	if json.Unmarshal([]byte(raw), &v) != nil {
		return nil, nil
	}
	if v.Address != "" {
		return &DefaultChannel{Address: v.Address, AccountID: v.Account}, nil
	}
	id, account, err := s.ConversationIDByNativeID(ctx, v.Conversation)
	if err != nil || id == 0 || (v.Account != "" && account != v.Account) {
		return nil, err
	}
	return &DefaultChannel{ConversationID: id, AccountID: account, Peer: v.Peer}, nil
}

// SetPersonDefaultChannel sets a person's default send channel, or clears it when ch is nil. It is
// stored on the person's first identity and removed from the others.
func (s *Store) SetPersonDefaultChannel(ctx context.Context, personID int64, ch *DefaultChannel) error {
	scopes, err := s.personScopes(ctx, personID)
	if err != nil {
		return err
	}
	if len(scopes) == 0 {
		return errors.New("no such person")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, scope := range scopes {
		if _, err := tx.ExecContext(ctx, `DELETE FROM most_pref WHERE scope = ? AND key = ?`, scope, defaultChannelKey); err != nil {
			return err
		}
	}
	if ch == nil {
		return tx.Commit()
	}
	var v storedChannel
	switch {
	case strings.TrimSpace(ch.Address) != "":
		v = storedChannel{Address: strings.TrimSpace(ch.Address), Account: ch.AccountID}
	case ch.ConversationID != 0:
		var native, account string
		if err = tx.QueryRowContext(ctx, `SELECT native_id, account_id FROM most_conversation WHERE id = ?`, ch.ConversationID).Scan(&native, &account); err != nil {
			return errors.New("no such conversation")
		}
		v = storedChannel{Conversation: native, Account: account, Peer: ch.Peer}
	default:
		return errors.New("a default channel needs a conversation or an address")
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO most_pref (scope, key, value, updated_ts) VALUES (?, ?, ?, ?)`,
		scopes[0], defaultChannelKey, string(raw), now()); err != nil {
		return err
	}
	return tx.Commit()
}
