package store

import (
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"math"
	"time"

	"most/core/replies"
)

// The reply bank (data-model.md "Reply bank", suggested-replies.md): user-curated state with no
// foreign key to conversations or accounts, so deleting either leaves it intact.

func msOf(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func timeOfMs(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms)
}

// LoadReplyBank reads the whole bank, with the vectors emb made (nil for the lexical ones); vectors
// another embedder made stay out until a rebuild replaces them.
func (s *Store) LoadReplyBank(ctx context.Context, halfLife time.Duration, emb replies.Embedder) (*replies.Bank, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, norm, uses, score, score_ts, last_ts, pinned, pin_text, suppressed FROM most_reply_group`)
	if err != nil {
		return nil, err
	}
	byID := map[int64]*replies.BankGroup{}
	var groups []*replies.BankGroup
	for rows.Next() {
		g := &replies.BankGroup{}
		var scoreTS, lastTS int64
		if err = rows.Scan(&g.ID, &g.Norm, &g.Uses, &g.Score, &scoreTS, &lastTS, &g.Pinned, &g.PinText, &g.Suppressed); err != nil {
			rows.Close()
			return nil, err
		}
		g.ScoreTS, g.LastTS = timeOfMs(scoreTS), timeOfMs(lastTS)
		g.Variants, g.Langs, g.Features, g.Contacts = map[string]*replies.Variant{}, map[string]int{}, map[string]int{}, map[string]int{}
		byID[g.ID] = g
		groups = append(groups, g)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if rows, err = s.DB.QueryContext(ctx, `SELECT group_id, text, uses, last_ts FROM most_reply_variant`); err != nil {
		return nil, err
	}
	for rows.Next() {
		var id, ts int64
		var text string
		var uses int
		if err = rows.Scan(&id, &text, &uses, &ts); err != nil {
			rows.Close()
			return nil, err
		}
		if g := byID[id]; g != nil {
			g.Variants[text] = &replies.Variant{Uses: uses, LastTS: timeOfMs(ts)}
		}
	}
	rows.Close()
	if rows, err = s.DB.QueryContext(ctx, `SELECT group_id, kind, key, uses FROM most_reply_stat`); err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		var kind, key string
		var uses int
		if err = rows.Scan(&id, &kind, &key, &uses); err != nil {
			rows.Close()
			return nil, err
		}
		g := byID[id]
		if g == nil {
			continue
		}
		switch kind {
		case "lang":
			g.Langs[key] = uses
		case "contact":
			g.Contacts[key] = uses
		case "feature":
			g.Features[key] = uses
		case "pair":
			g.Pairs = uses
		}
	}
	rows.Close()
	b := replies.NewBank(halfLife, groups)
	if rows, err = s.DB.QueryContext(ctx, `SELECT u.item_native_id, g.norm, u.ts FROM most_reply_use u JOIN most_reply_group g ON g.id = u.group_id`); err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var nid, norm string
		var ts int64
		if err = rows.Scan(&nid, &norm, &ts); err != nil {
			return nil, err
		}
		b.Uses[nid] = replies.Use{Norm: norm, TS: timeOfMs(ts)}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	crows, err := s.DB.QueryContext(ctx, `SELECT key, uses FROM most_reply_context`)
	if err != nil {
		return nil, err
	}
	defer crows.Close()
	for crows.Next() {
		var k string
		var n int
		if err = crows.Scan(&k, &n); err != nil {
			return nil, err
		}
		if k == "" {
			b.Turns = n
		} else {
			b.Context[k] = n
		}
	}
	for _, g := range b.Groups {
		b.Refresh(g)
		g.Dirty = false
	}
	if emb != nil {
		b.Similar = replies.NewSimilarWith(emb)
	}
	if err = loadReplyVectors(ctx, s.DB, b); err != nil {
		return nil, err
	}
	return b, nil
}

// loadReplyVectors reads the similar-message model's answered messages, oldest first, so its
// regression learns them in order.
func loadReplyVectors(ctx context.Context, db *sql.DB, b *replies.Bank) error {
	rows, err := db.QueryContext(ctx, `SELECT item_native_id, label, contact, features, vec, ts FROM most_reply_vector
		WHERE model = ? ORDER BY ts, item_native_id`, b.Similar.Embedder.Name())
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var e replies.Example
		var feats string
		var blob []byte
		var ts int64
		if err = rows.Scan(&e.NativeID, &e.Label, &e.Contact, &feats, &blob, &ts); err != nil {
			return err
		}
		_ = json.Unmarshal([]byte(feats), &e.Features)
		e.Vec, e.TS = vecOf(blob), timeOfMs(ts)
		b.Similar.Add(e)
	}
	b.NewExamples = nil
	return rows.Err()
}

func blobOf(v replies.Vector) []byte {
	out := make([]byte, 4*len(v))
	for i, x := range v {
		binary.LittleEndian.PutUint32(out[4*i:], math.Float32bits(x))
	}
	return out
}

func vecOf(b []byte) replies.Vector {
	v := make(replies.Vector, len(b)/4)
	for i := range v {
		v[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[4*i:]))
	}
	return v
}

func saveReplyVectors(ctx context.Context, tx *sql.Tx, model string, es []replies.Example) error {
	if len(es) == 0 {
		return nil
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT OR REPLACE INTO most_reply_vector (item_native_id, label, contact, features, model, vec, ts)
		VALUES (?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, e := range es {
		feats, _ := json.Marshal(e.Features)
		if _, err = stmt.ExecContext(ctx, e.NativeID, e.Label, e.Contact, string(feats), model, blobOf(e.Vec), msOf(e.TS)); err != nil {
			return err
		}
	}
	return nil
}

// SaveReplyGroups writes the bank's changed groups with their variants and counts, the given
// uses (by native ID), and deletes the groups named in gone.
func (s *Store) SaveReplyGroups(ctx context.Context, b *replies.Bank, useIDs []string, gone []int64) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range gone {
		if _, err = tx.ExecContext(ctx, `DELETE FROM most_reply_group WHERE id = ?`, id); err != nil {
			return err
		}
	}
	for _, g := range b.Groups {
		if !g.Dirty {
			continue
		}
		if err = saveReplyGroup(ctx, tx, g); err != nil {
			return err
		}
	}
	for _, nid := range useIDs {
		u, ok := b.Uses[nid]
		g := b.Groups[u.Norm]
		if !ok || g == nil {
			continue
		}
		if _, err = tx.ExecContext(ctx, `INSERT OR REPLACE INTO most_reply_use (item_native_id, group_id, ts) VALUES (?, ?, ?)`,
			nid, g.ID, msOf(u.TS)); err != nil {
			return err
		}
	}
	if err = saveReplyContext(ctx, tx, b, false); err != nil {
		return err
	}
	if err = saveReplyVectors(ctx, tx, b.Similar.Embedder.Name(), b.NewExamples); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	for _, g := range b.Groups {
		g.Dirty = false
	}
	b.ContextDirty = map[string]bool{}
	b.NewExamples = nil
	return nil
}

// saveReplyContext writes the baseline counts: the changed ones, or all.
func saveReplyContext(ctx context.Context, tx *sql.Tx, b *replies.Bank, all bool) error {
	write := func(k string, n int) error {
		_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO most_reply_context (key, uses) VALUES (?, ?)`, k, n)
		return err
	}
	if all || b.ContextDirty[""] {
		if err := write("", b.Turns); err != nil {
			return err
		}
	}
	for k, n := range b.Context {
		if all || b.ContextDirty[k] {
			if err := write(k, n); err != nil {
				return err
			}
		}
	}
	return nil
}

func saveReplyGroup(ctx context.Context, tx *sql.Tx, g *replies.BankGroup) error {
	var id any
	if g.ID != 0 {
		id = g.ID
	}
	err := tx.QueryRowContext(ctx, `
		INSERT INTO most_reply_group (id, norm, intent, lang, uses, score, score_ts, last_ts, pinned, pin_text, suppressed, updated_ts)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (norm) DO UPDATE SET intent = excluded.intent, lang = excluded.lang, uses = excluded.uses,
			score = excluded.score, score_ts = excluded.score_ts, last_ts = excluded.last_ts, pinned = excluded.pinned,
			pin_text = excluded.pin_text, suppressed = excluded.suppressed, updated_ts = excluded.updated_ts
		RETURNING id`,
		id, g.Norm, g.Intent, g.Lang, g.Uses, g.Score, msOf(g.ScoreTS), msOf(g.LastTS), g.Pinned, g.PinText, g.Suppressed, now(),
	).Scan(&g.ID)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM most_reply_variant WHERE group_id = ?`, g.ID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM most_reply_stat WHERE group_id = ?`, g.ID); err != nil {
		return err
	}
	for text, v := range g.Variants {
		if _, err = tx.ExecContext(ctx, `INSERT INTO most_reply_variant (group_id, text, uses, last_ts) VALUES (?, ?, ?, ?)`,
			g.ID, text, v.Uses, msOf(v.LastTS)); err != nil {
			return err
		}
	}
	stat := func(kind string, m map[string]int) error {
		for k, n := range m {
			if n == 0 {
				continue
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO most_reply_stat (group_id, kind, key, uses) VALUES (?, ?, ?, ?)`,
				g.ID, kind, k, n); err != nil {
				return err
			}
		}
		return nil
	}
	if err = stat("lang", g.Langs); err != nil {
		return err
	}
	if err = stat("contact", g.Contacts); err != nil {
		return err
	}
	if err = stat("feature", g.Features); err != nil {
		return err
	}
	return stat("pair", map[string]int{"": g.Pairs})
}

// ReplaceReplyBank replaces the whole bank (a rebuild) in one transaction. Groups keep their IDs
// when they had one.
func (s *Store) ReplaceReplyBank(ctx context.Context, b *replies.Bank) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = clearReplyTables(ctx, tx); err != nil {
		return err
	}
	for _, g := range b.Groups {
		if err = saveReplyGroup(ctx, tx, g); err != nil {
			return err
		}
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO most_reply_use (item_native_id, group_id, ts) VALUES (?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for nid, u := range b.Uses {
		if g := b.Groups[u.Norm]; g != nil {
			if _, err = stmt.ExecContext(ctx, nid, g.ID, msOf(u.TS)); err != nil {
				return err
			}
		}
	}
	if err = saveReplyContext(ctx, tx, b, true); err != nil {
		return err
	}
	if err = saveReplyVectors(ctx, tx, b.Similar.Embedder.Name(), b.Similar.Examples); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	for _, g := range b.Groups {
		g.Dirty = false
	}
	b.ContextDirty = map[string]bool{}
	b.NewExamples = nil
	return nil
}

func clearReplyTables(ctx context.Context, tx *sql.Tx) error {
	for _, t := range []string{"most_reply_use", "most_reply_stat", "most_reply_variant", "most_reply_group", "most_reply_context", "most_reply_vector"} {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+t); err != nil {
			return err
		}
	}
	return nil
}

// ClearReplyBank deletes every row of the bank (Clear all learned data).
func (s *Store) ClearReplyBank(ctx context.Context) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = clearReplyTables(ctx, tx); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM most_reply_shown`); err != nil {
		return err
	}
	return tx.Commit()
}

// replyShownKeep is how long the shown notes are kept.
const replyShownKeep = 30 * 24 * time.Hour

// NoteReplyShown notes that learned suggestions showed for an incoming message on a surface
// ("chat" or "notification"), once per message and surface, and drops notes older than 30 days.
func (s *Store) NoteReplyShown(ctx context.Context, itemNativeID, surface string, at time.Time) error {
	if itemNativeID == "" {
		return nil
	}
	if _, err := s.DB.ExecContext(ctx, `INSERT OR IGNORE INTO most_reply_shown (item_native_id, surface, ts) VALUES (?, ?, ?)`,
		itemNativeID, surface, at.UnixMilli()); err != nil {
		return err
	}
	_, err := s.DB.ExecContext(ctx, `DELETE FROM most_reply_shown WHERE ts < ?`, at.Add(-replyShownKeep).UnixMilli())
	return err
}

// ReplyShownSince counts the incoming messages learned suggestions showed for since a time, on any
// surface.
func (s *Store) ReplyShownSince(ctx context.Context, since time.Time) (int, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(DISTINCT item_native_id) FROM most_reply_shown WHERE ts >= ?`, since.UnixMilli()).Scan(&n)
	return n, err
}

// ReplyNetworkUses is how many of the bank's counted messages came from one network.
type ReplyNetworkUses struct {
	Network string `json:"network"`
	Uses    int    `json:"uses"`
}

// ReplyUsesByNetwork counts the bank's counted messages by the network of the stored message,
// largest first. A message no longer stored (its chat deleted) is not counted here.
func (s *Store) ReplyUsesByNetwork(ctx context.Context) ([]ReplyNetworkUses, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT COALESCE(a.network, CASE WHEN instr(i.account_id, ':') > 0 THEN substr(i.account_id, 1, instr(i.account_id, ':') - 1)
			ELSE i.account_id END) AS net, COUNT(*) FROM most_reply_use u
		JOIN most_item i ON i.native_id = u.item_native_id
		LEFT JOIN most_account a ON a.id = i.account_id
		GROUP BY net ORDER BY COUNT(*) DESC, net`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ReplyNetworkUses{}
	for rows.Next() {
		var r ReplyNetworkUses
		if err = rows.Scan(&r.Network, &r.Uses); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SentMessage is one of the user's messages, or one they answered, as the reply backfill reads it.
type SentMessage struct {
	ConversationID int64
	NativeID       string
	FromMe         bool
	TS             int64
	Text           string
	MsgType        string
	// Reaction marks a reaction (an annotation) rather than a message.
	Reaction bool
}

// ReplyScanCount counts the chat messages since a time, for the backfill's progress.
func (s *Store) ReplyScanCount(ctx context.Context, since int64) (int, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_item WHERE `+replyChatItem+` AND ts >= ?`, since).Scan(&n)
	return n, err
}

const replyChatItem = `((kind = 'message' AND relation_type IN ('', 'reaction')) OR kind = '` + KindReactionActivity + `')`

// ScanChatMessages calls fn for every chat message (kind message, so never email or GitHub) and
// reaction since a time, conversation by conversation, oldest first.
func (s *Store) ScanChatMessages(ctx context.Context, since int64, fn func(SentMessage) error) error {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT conversation_id, native_id, from_me, ts, summary,
			COALESCE(CASE WHEN json_valid(payload) THEN json_extract(payload, '$.msgtype') END, ''),
			event_type, relation_type
		FROM most_item
		WHERE `+replyChatItem+` AND ts >= ?
		ORDER BY conversation_id, ts, id`, since)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var m SentMessage
		var evtType, rel string
		if err = rows.Scan(&m.ConversationID, &m.NativeID, &m.FromMe, &m.TS, &m.Text, &m.MsgType, &evtType, &rel); err != nil {
			return err
		}
		m.Reaction = rel == "reaction"
		if evtType == "m.sticker" {
			m.MsgType = "m.sticker"
		}
		if err = fn(m); err != nil {
			return err
		}
	}
	return rows.Err()
}

// RecentChatMessages answers the conversation's latest messages and reactions before a time
// (inclusive), newest first.
func (s *Store) RecentChatMessages(ctx context.Context, convID int64, beforeTS int64, limit int) ([]SentMessage, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT conversation_id, native_id, from_me, ts, summary,
			COALESCE(CASE WHEN json_valid(payload) THEN json_extract(payload, '$.msgtype') END, ''),
			event_type, relation_type
		FROM most_item
		WHERE conversation_id = ? AND `+replyChatItem+` AND ts <= ?
		ORDER BY ts DESC, id DESC LIMIT ?`, convID, beforeTS, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SentMessage
	for rows.Next() {
		var m SentMessage
		var evtType, rel string
		if err = rows.Scan(&m.ConversationID, &m.NativeID, &m.FromMe, &m.TS, &m.Text, &m.MsgType, &evtType, &rel); err != nil {
			return nil, err
		}
		m.Reaction = rel == "reaction"
		if evtType == "m.sticker" {
			m.MsgType = "m.sticker"
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ConversationKeys answers the stable key of every conversation, by ID.
func (s *Store) ConversationKeys(ctx context.Context) (map[int64]string, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, native_id FROM most_conversation`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]string{}
	for rows.Next() {
		var id int64
		var nid string
		if err = rows.Scan(&id, &nid); err != nil {
			return nil, err
		}
		out[id] = "conv:" + nid
	}
	return out, rows.Err()
}
