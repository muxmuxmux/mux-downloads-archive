package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// ItemText is text the device derived from an item: a transcript, a translation, or the user's
// original before translate-and-send (data-model.md "Item texts").
type ItemText struct {
	ItemID     int64  `json:"item_id"`
	Kind       string `json:"kind"`
	Lang       string `json:"lang"`
	SourceLang string `json:"source_lang,omitempty"`
	Text       string `json:"text"`
	Engine     string `json:"engine,omitempty"`
	UpdatedTS  int64  `json:"updated_ts"`
}

// ItemTextKinds are the kinds an item text can have.
var ItemTextKinds = map[string]bool{"transcript": true, "translation": true, "original": true, "transliteration": true}

// ItemTexts returns the stored texts of the given items.
func (s *Store) ItemTexts(ctx context.Context, itemIDs []int64) ([]*ItemText, error) {
	out := []*ItemText{}
	if len(itemIDs) == 0 {
		return out, nil
	}
	args := make([]any, len(itemIDs))
	for i, id := range itemIDs {
		args[i] = id
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(args)), ",")
	rows, err := s.DB.QueryContext(ctx, `
		SELECT it.id, t.kind, t.lang, t.source_lang, t.text, t.engine, t.updated_ts
		FROM most_item it JOIN most_item_text t ON t.item_native_id = it.native_id
		WHERE it.id IN (`+placeholders+`) ORDER BY it.id, t.kind`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var t ItemText
		if err = rows.Scan(&t.ItemID, &t.Kind, &t.Lang, &t.SourceLang, &t.Text, &t.Engine, &t.UpdatedTS); err != nil {
			return nil, err
		}
		out = append(out, &t)
	}
	return out, rows.Err()
}

func (s *Store) itemRef(ctx context.Context, itemID int64) (nativeID string, convID int64, err error) {
	err = s.DB.QueryRowContext(ctx, `SELECT native_id, conversation_id FROM most_item WHERE id = ?`, itemID).Scan(&nativeID, &convID)
	if errors.Is(err, sql.ErrNoRows) {
		err = errors.New("no such item")
	}
	return
}

// PutItemText stores a text for an item, replacing one of the same kind. It returns the item's
// conversation, for the change event.
func (s *Store) PutItemText(ctx context.Context, t *ItemText) (int64, error) {
	if !ItemTextKinds[t.Kind] {
		return 0, fmt.Errorf("unknown item text kind %q", t.Kind)
	}
	nativeID, convID, err := s.itemRef(ctx, t.ItemID)
	if err != nil {
		return 0, err
	}
	t.UpdatedTS = now()
	_, err = s.DB.ExecContext(ctx, `
		INSERT INTO most_item_text (item_native_id, kind, lang, source_lang, text, engine, updated_ts)
		SELECT ?, ?, ?, ?, ?, ?, ? WHERE NOT EXISTS (
			SELECT 1 FROM most_item d WHERE d.relates_to = ? AND d.conversation_id = ? AND `+confirmedRedaction+`)
		ON CONFLICT (item_native_id, kind) DO UPDATE SET lang = excluded.lang, source_lang = excluded.source_lang,
			text = excluded.text, engine = excluded.engine, updated_ts = excluded.updated_ts`,
		nativeID, t.Kind, t.Lang, t.SourceLang, t.Text, t.Engine, t.UpdatedTS, nativeID, convID)
	return convID, err
}

// DeleteItemText removes one text of an item. It returns the item's conversation.
func (s *Store) DeleteItemText(ctx context.Context, itemID int64, kind string) (int64, error) {
	nativeID, convID, err := s.itemRef(ctx, itemID)
	if err != nil {
		return 0, err
	}
	_, err = s.DB.ExecContext(ctx, `DELETE FROM most_item_text WHERE item_native_id = ? AND kind = ?`, nativeID, kind)
	return convID, err
}

// ---- preferences (data-model.md "Preferences") ----

// ConversationScope is the preference scope of a conversation, by its native ID. Conversation 0 is
// the global scope, "".
func (s *Store) ConversationScope(ctx context.Context, convID int64) (string, error) {
	if convID == 0 {
		return "", nil
	}
	var nativeID string
	err := s.DB.QueryRowContext(ctx, `SELECT native_id FROM most_conversation WHERE id = ?`, convID).Scan(&nativeID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errors.New("no such conversation")
	} else if err != nil {
		return "", err
	}
	return "conv:" + nativeID, nil
}

// Prefs returns every setting of a scope.
func (s *Store) Prefs(ctx context.Context, scope string) (map[string]string, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT key, value FROM most_pref WHERE scope = ?`, scope)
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

type writeExecutor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

// SetPref stores a setting; an empty value removes it.
func (s *Store) SetPref(ctx context.Context, scope, key, value string) error {
	return setPref(ctx, s.DB, scope, key, value)
}

func setPref(ctx context.Context, db writeExecutor, scope, key, value string) error {
	if key == "" {
		return errors.New("empty preference key")
	}
	if value == "" {
		_, err := db.ExecContext(ctx, `DELETE FROM most_pref WHERE scope = ? AND key = ?`, scope, key)
		return err
	}
	_, err := db.ExecContext(ctx, `
		INSERT INTO most_pref (scope, key, value, updated_ts) VALUES (?, ?, ?, ?)
		ON CONFLICT (scope, key) DO UPDATE SET value = excluded.value, updated_ts = excluded.updated_ts`,
		scope, key, value, now())
	return err
}
