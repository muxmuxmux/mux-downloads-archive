package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

const incognitoScope = "incognito_chats"
const withheldReceiptScope = "incognito_withheld_receipts"
const sentReceiptScope = "sent_read_receipts"

// IncognitoEligible identifies a native chat lane, independently of any merged Hub row.
func IncognitoEligible(c *Conversation) bool {
	return c != nil && !c.Request && c.AccountID != "" && (c.Kind == "dm" || c.Kind == "group")
}

func incognitoKey(c *Conversation) string {
	// Account IDs and provider room IDs can contain punctuation.
	return fmt.Sprintf("%d:%s%s", len(c.AccountID), c.AccountID, c.NativeID)
}

func (s *Store) ShowInIncognito(ctx context.Context, c *Conversation) (bool, error) {
	var exists bool
	err := s.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM most_pref WHERE scope = ? AND key = ? AND value = '1')`,
		incognitoScope, incognitoKey(c)).Scan(&exists)
	return exists, err
}

func (s *Store) SetShowInIncognito(ctx context.Context, c *Conversation, show bool) error {
	value := ""
	if show {
		value = "1"
	}
	return s.SetPref(ctx, incognitoScope, incognitoKey(c), value)
}

// ReceiptPosition is the exact earlier provider message associated with a receipt. It retains
// the order independently of the message so deleting a message cannot lower the sent watermark.
type ReceiptPosition struct {
	ID       int64  `json:"id"`
	TS       int64  `json:"ts"`
	NativeID string `json:"native_id"`
}

func (p ReceiptPosition) After(other ReceiptPosition) bool {
	return p.ID != 0 && (other.ID == 0 || p.TS > other.TS || p.TS == other.TS && p.ID > other.ID)
}

type receiptQuery interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

const readableChatItem = `i.conversation_id = ? AND i.account_id = ? AND i.from_me = 0
	AND i.kind = 'message' AND i.relation_type = ''
	AND NOT EXISTS (SELECT 1 FROM most_item d WHERE d.conversation_id = i.conversation_id
		AND d.relates_to = i.native_id AND ` + confirmedRedaction + `)`

func latestReceipt(ctx context.Context, q receiptQuery, c *Conversation, before *Item) (ReceiptPosition, error) {
	where := readableChatItem
	args := []any{c.ID, c.AccountID}
	if before != nil {
		where += ` AND i.id < ? AND i.ts <= ?`
		args = append(args, before.ID, before.TS)
	}
	var p ReceiptPosition
	err := q.QueryRowContext(ctx, `SELECT i.id, i.ts, i.native_id FROM most_item i WHERE `+where+
		` ORDER BY i.ts DESC, i.id DESC LIMIT 1`, args...).Scan(&p.ID, &p.TS, &p.NativeID)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return p, err
}

// ReadChatLocally clears the explicit marker and local unread count, capturing the native incoming
// anchor in the same write before the provider can receive any receipt.
func (s *Store) ReadChatLocally(ctx context.Context, c *Conversation, auto, withhold bool) (ReceiptPosition, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return ReceiptPosition{}, err
	}
	defer tx.Rollback()
	var unread int
	err = tx.QueryRowContext(ctx, `SELECT unread_count FROM most_conversation WHERE id = ? AND account_id = ? AND native_id = ?`,
		c.ID, c.AccountID, c.NativeID).Scan(&unread)
	if err != nil {
		return ReceiptPosition{}, err
	}
	var p ReceiptPosition
	if !c.Request && (!auto || unread > 0) {
		p, err = latestReceipt(ctx, tx, c, nil)
		if err != nil {
			return ReceiptPosition{}, err
		}
		if p.ID != 0 {
			key := incognitoKey(c)
			if withhold {
				if err = advanceReceiptPref(ctx, tx, withheldReceiptScope, key, p); err != nil {
					return ReceiptPosition{}, err
				}
			} else if auto {
				pending, err := readReceiptPref(ctx, tx, withheldReceiptScope, key)
				if err != nil {
					return ReceiptPosition{}, err
				}
				if !p.After(pending) {
					p = ReceiptPosition{}
				}
			}
		}
	}
	if err = readConversation(ctx, tx, c.ID); err != nil {
		return ReceiptPosition{}, err
	}
	return p, tx.Commit()
}

func (s *Store) ReceiptBeforePost(ctx context.Context, c *Conversation, outgoing *Item) (ReceiptPosition, error) {
	return latestReceipt(ctx, s.DB, c, outgoing)
}

func readReceiptPref(ctx context.Context, q receiptQuery, scope, key string) (ReceiptPosition, error) {
	var raw string
	var p ReceiptPosition
	err := q.QueryRowContext(ctx, `SELECT value FROM most_pref WHERE scope = ? AND key = ?`, scope, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return p, nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(raw), &p)
	}
	return p, err
}

func advanceReceiptPref(ctx context.Context, tx *sql.Tx, scope, key string, p ReceiptPosition) error {
	current, err := readReceiptPref(ctx, tx, scope, key)
	if err != nil || !p.After(current) {
		return err
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return setPref(ctx, tx, scope, key, string(raw))
}

func (s *Store) SentReceipt(ctx context.Context, c *Conversation) (ReceiptPosition, error) {
	return readReceiptPref(ctx, s.DB, sentReceiptScope, incognitoKey(c))
}

func (s *Store) RecordSentReceipt(ctx context.Context, c *Conversation, p ReceiptPosition) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = advanceReceiptPref(ctx, tx, sentReceiptScope, incognitoKey(c), p); err != nil {
		return err
	}
	return tx.Commit()
}

// WithheldReceipt reports only a covered, still-present item newer than the sent watermark.
func (s *Store) WithheldReceipt(ctx context.Context, c *Conversation) (ReceiptPosition, error) {
	p, err := readReceiptPref(ctx, s.DB, withheldReceiptScope, incognitoKey(c))
	if err != nil || p.ID == 0 {
		return ReceiptPosition{}, err
	}
	sent, err := s.SentReceipt(ctx, c)
	if err != nil || !p.After(sent) {
		return ReceiptPosition{}, err
	}
	present, err := s.ReceiptTargetExists(ctx, c, p)
	if err != nil || !present {
		return ReceiptPosition{}, err
	}
	return p, nil
}

func (s *Store) ReceiptTargetExists(ctx context.Context, c *Conversation, p ReceiptPosition) (bool, error) {
	var exists bool
	err := s.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM most_item i WHERE `+readableChatItem+
		` AND i.id = ? AND i.native_id = ? AND i.ts = ?)`, c.ID, c.AccountID, p.ID, p.NativeID, p.TS).Scan(&exists)
	return exists, err
}

const owedReceiptScope = "owed_read_receipts"

// OwedReceipt is the latest read receipt of a conversation that could not reach its provider.
type OwedReceipt owedReceiptValue

type owedReceiptValue struct {
	ConversationID int64           `json:"conversation_id"`
	AccountID      string          `json:"account_id"`
	NativeID       string          `json:"conversation_native_id"`
	Position       ReceiptPosition `json:"position"`
}

func readOwedReceipt(ctx context.Context, q receiptQuery, key string) (OwedReceipt, error) {
	var raw string
	var v owedReceiptValue
	err := q.QueryRowContext(ctx, `SELECT value FROM most_pref WHERE scope = ? AND key = ?`, owedReceiptScope, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return OwedReceipt{}, nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(raw), &v)
	}
	return OwedReceipt(v), err
}

// RecordOwedReceipt keeps p as the conversation's owed receipt unless a later one is already owed.
func (s *Store) RecordOwedReceipt(ctx context.Context, c *Conversation, p ReceiptPosition) error {
	if p.ID == 0 || !IncognitoEligible(c) {
		return nil
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	key := incognitoKey(c)
	current, err := readOwedReceipt(ctx, tx, key)
	if err != nil || !p.After(current.Position) {
		return err
	}
	raw, err := json.Marshal(owedReceiptValue{ConversationID: c.ID, AccountID: c.AccountID, NativeID: c.NativeID, Position: p})
	if err != nil {
		return err
	}
	if err = setPref(ctx, tx, owedReceiptScope, key, string(raw)); err != nil {
		return err
	}
	return tx.Commit()
}

// OwedReceipt returns the conversation's owed receipt, if any.
func (s *Store) OwedReceipt(ctx context.Context, c *Conversation) (ReceiptPosition, error) {
	o, err := readOwedReceipt(ctx, s.DB, incognitoKey(c))
	return o.Position, err
}

// OwedReceipts lists the owed receipts of one account.
func (s *Store) OwedReceipts(ctx context.Context, accountID string) ([]OwedReceipt, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT value FROM most_pref WHERE scope = ? AND json_extract(value, '$.account_id') = ?`,
		owedReceiptScope, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OwedReceipt
	for rows.Next() {
		var raw string
		var v owedReceiptValue
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		if json.Unmarshal([]byte(raw), &v) == nil && v.Position.ID != 0 {
			out = append(out, OwedReceipt(v))
		}
	}
	return out, rows.Err()
}

// ClearOwedReceipt forgets the owed receipt when it is not later than p, so a newer owed
// receipt recorded meanwhile is kept.
func (s *Store) ClearOwedReceipt(ctx context.Context, c *Conversation, p ReceiptPosition) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	key := incognitoKey(c)
	current, err := readOwedReceipt(ctx, tx, key)
	if err != nil || current.Position.ID == 0 || current.Position.After(p) {
		return err
	}
	if err = setPref(ctx, tx, owedReceiptScope, key, ""); err != nil {
		return err
	}
	return tx.Commit()
}
