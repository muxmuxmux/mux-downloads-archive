package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// Person marks, forgotten identities and the person action history (people.md "Hiding, blocking
// and forgetting", data-model.md "Person marks").

// Person marks.
const (
	MarkHidden  = "hidden"
	MarkBlocked = "blocked"
)

// Person action kinds of the mux-side actions; network-side actions add their own.
const (
	ActionHide    = "hide"
	ActionUnhide  = "unhide"
	ActionBlock   = "block_mux"
	ActionUnblock = "unblock_mux"
	ActionForget  = "forget"
)

// ErrSelfPerson refuses a mark or Forget on the user's own person.
var ErrSelfPerson = errors.New("the user's own person can't be hidden, blocked or forgotten")

// ErrNoPerson reports a person ID that no longer exists.
var ErrNoPerson = errors.New("no such person")

// cardNetworks are the contacts networks whose identities are contact cards (data-model.md
// "Contact cards"); Forget never removes them.
var cardNetworks = map[string]bool{"androidcontacts": true, "maccontacts": true, "qrcontacts": true}

// PersonMarkState is a person's marks: hidden and blocked, with the latest time each was set.
type PersonMarkState struct {
	Hidden    bool  `json:"hidden,omitempty"`
	HiddenTS  int64 `json:"hidden_ts,omitempty"`
	Blocked   bool  `json:"blocked,omitempty"`
	BlockedTS int64 `json:"blocked_ts,omitempty"`
}

// Concealed reports whether the person is left out of search, Graph and suggestions: hidden or
// blocked.
func (m PersonMarkState) Concealed() bool { return m.Hidden || m.Blocked }

// anchor is one identity by its stable key.
type anchor struct {
	ID       int64
	Network  string
	NativeID string
}

func (a anchor) key() string { return a.Network + "/" + a.NativeID }

// personAnchors lists the identities of a person and whether it is the user's own.
func (s *Store) personAnchors(ctx context.Context, q querier, personID int64) ([]anchor, bool, error) {
	var self int
	err := q.QueryRowContext(ctx, `SELECT is_self FROM most_person WHERE id = ?`, personID).Scan(&self)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, ErrNoPerson
	} else if err != nil {
		return nil, false, err
	}
	rows, err := q.QueryContext(ctx, `SELECT i.id, i.network, i.native_id FROM most_person_identity pi
		JOIN most_identity i ON i.id = pi.identity_id WHERE pi.person_id = ? ORDER BY i.id`, personID)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var out []anchor
	for rows.Next() {
		var a anchor
		if err = rows.Scan(&a.ID, &a.Network, &a.NativeID); err != nil {
			return nil, false, err
		}
		out = append(out, a)
	}
	return out, self != 0, rows.Err()
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func anchorKeys(as []anchor) []string {
	out := make([]string, len(as))
	for i, a := range as {
		out[i] = a.key()
	}
	return out
}

// MarkPerson marks every identity the person holds now (Hide or Block in mux) and logs the action.
func (s *Store) MarkPerson(ctx context.Context, personID int64, mark string) error {
	if mark != MarkHidden && mark != MarkBlocked {
		return fmt.Errorf("unknown person mark %q", mark)
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	as, self, err := s.personAnchors(ctx, tx, personID)
	if err != nil {
		return err
	}
	if self {
		return ErrSelfPerson
	}
	ts := now()
	for _, a := range as {
		if _, err = tx.ExecContext(ctx, `INSERT INTO most_person_mark (network, native_id, mark, ts) VALUES (?, ?, ?, ?)
			ON CONFLICT (network, native_id, mark) DO UPDATE SET ts = excluded.ts`, a.Network, a.NativeID, mark, ts); err != nil {
			return err
		}
	}
	kind := ActionHide
	if mark == MarkBlocked {
		kind = ActionBlock
	}
	if err = logPersonAction(ctx, tx, ts, kind, "", "", anchorKeys(as), "ok"); err != nil {
		return err
	}
	return tx.Commit()
}

// UnmarkPerson removes a mark from every identity of the person and logs the action.
func (s *Store) UnmarkPerson(ctx context.Context, personID int64, mark string) error {
	if mark != MarkHidden && mark != MarkBlocked {
		return fmt.Errorf("unknown person mark %q", mark)
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	as, _, err := s.personAnchors(ctx, tx, personID)
	if err != nil {
		return err
	}
	for _, a := range as {
		if _, err = tx.ExecContext(ctx, `DELETE FROM most_person_mark WHERE network = ? AND native_id = ? AND mark = ?`,
			a.Network, a.NativeID, mark); err != nil {
			return err
		}
	}
	kind := ActionUnhide
	if mark == MarkBlocked {
		kind = ActionUnblock
		// What arrived while blocked stays read (people.md "Block in mux"); the caller re-archives.
		if _, err = tx.ExecContext(ctx, `UPDATE most_conversation SET unread_count = 0
			WHERE thread_kind = 'person' AND thread_person_id = ?`, personID); err != nil {
			return err
		}
	}
	if err = logPersonAction(ctx, tx, now(), kind, "", "", anchorKeys(as), "ok"); err != nil {
		return err
	}
	return tx.Commit()
}

// UnmarkIdentities removes a mark from identities named by "network/native_id", for a Hidden and
// blocked entry whose identities no longer belong to a person.
func (s *Store) UnmarkIdentities(ctx context.Context, keys []string, mark string) error {
	for _, k := range keys {
		network, native, ok := strings.Cut(k, "/")
		if !ok {
			continue
		}
		if _, err := s.DB.ExecContext(ctx, `DELETE FROM most_person_mark WHERE network = ? AND native_id = ? AND mark = ?`,
			network, native, mark); err != nil {
			return err
		}
	}
	return nil
}

// PersonMarks maps every currently marked person to its marks. A person carries a mark while any
// of its identities does; the time is the latest of them.
func (s *Store) PersonMarks(ctx context.Context) (map[int64]PersonMarkState, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT pi.person_id, m.mark, MAX(m.ts) FROM most_person_mark m
		JOIN most_identity i ON i.network = m.network AND i.native_id = m.native_id
		JOIN most_person_identity pi ON pi.identity_id = i.id
		GROUP BY pi.person_id, m.mark`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]PersonMarkState{}
	for rows.Next() {
		var pid, ts int64
		var mark string
		if err = rows.Scan(&pid, &mark, &ts); err != nil {
			return nil, err
		}
		st := out[pid]
		switch mark {
		case MarkHidden:
			st.Hidden, st.HiddenTS = true, ts
		case MarkBlocked:
			st.Blocked, st.BlockedTS = true, ts
		}
		out[pid] = st
	}
	return out, rows.Err()
}

// PersonMarkOf is one person's marks.
func (s *Store) PersonMarkOf(ctx context.Context, personID int64) (PersonMarkState, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT m.mark, MAX(m.ts) FROM most_person_mark m
		JOIN most_identity i ON i.network = m.network AND i.native_id = m.native_id
		JOIN most_person_identity pi ON pi.identity_id = i.id
		WHERE pi.person_id = ? GROUP BY m.mark`, personID)
	if err != nil {
		return PersonMarkState{}, err
	}
	defer rows.Close()
	var st PersonMarkState
	for rows.Next() {
		var mark string
		var ts int64
		if err = rows.Scan(&mark, &ts); err != nil {
			return st, err
		}
		switch mark {
		case MarkHidden:
			st.Hidden, st.HiddenTS = true, ts
		case MarkBlocked:
			st.Blocked, st.BlockedTS = true, ts
		}
	}
	return st, rows.Err()
}

// ConcealedPersonIDs is the set of people left out of search, Graph and suggestions.
func (s *Store) ConcealedPersonIDs(ctx context.Context) (map[int64]bool, error) {
	marks, err := s.PersonMarks(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]bool, len(marks))
	for pid, m := range marks {
		if m.Concealed() {
			out[pid] = true
		}
	}
	return out, nil
}

// ConcealedIdentityIDs is the set of identities whose person is hidden or blocked: every identity of
// a marked person, not only the marked ones.
func (s *Store) ConcealedIdentityIDs(ctx context.Context) (map[int64]bool, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT DISTINCT pi2.identity_id FROM most_person_mark m
		JOIN most_identity i ON i.network = m.network AND i.native_id = m.native_id
		JOIN most_person_identity pi ON pi.identity_id = i.id
		JOIN most_person_identity pi2 ON pi2.person_id = pi.person_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// BlockedIdentityIDs is the set of identities whose person is blocked in mux.
func (s *Store) BlockedIdentityIDs(ctx context.Context) (map[int64]bool, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT DISTINCT pi2.identity_id FROM most_person_mark m
		JOIN most_identity i ON i.network = m.network AND i.native_id = m.native_id
		JOIN most_person_identity pi ON pi.identity_id = i.id
		JOIN most_person_identity pi2 ON pi2.person_id = pi.person_id
		WHERE m.mark = 'blocked'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// IdentityBlocked reports whether an identity's person is blocked in mux.
func (s *Store) IdentityBlocked(ctx context.Context, identityID int64) (bool, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_person_identity pi
		JOIN most_person_identity pi2 ON pi2.person_id = pi.person_id
		JOIN most_identity i ON i.id = pi2.identity_id
		JOIN most_person_mark m ON m.network = i.network AND m.native_id = i.native_id AND m.mark = 'blocked'
		WHERE pi.identity_id = ?`, identityID).Scan(&n)
	return n > 0, err
}

// ConversationBlocked reports whether a 1:1 conversation's other participant is blocked in mux.
func (s *Store) ConversationBlocked(ctx context.Context, convID int64) (bool, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_conversation c
		JOIN most_person_identity pi ON pi.person_id = c.thread_person_id
		JOIN most_identity i ON i.id = pi.identity_id
		JOIN most_person_mark m ON m.network = i.network AND m.native_id = i.native_id AND m.mark = 'blocked'
		WHERE c.id = ? AND c.thread_kind = 'person'`, convID).Scan(&n)
	return n > 0, err
}

// MarkedPerson is one entry of Settings → People & contacts → Hidden and blocked.
type MarkedPerson struct {
	PersonID   int64    `json:"person_id,omitempty"`
	Name       string   `json:"name"`
	Avatar     string   `json:"avatar,omitempty"`
	Networks   []string `json:"networks"`
	Identities []string `json:"identities"`
	PersonMarkState
}

// MarkedPeople lists the hidden and blocked people, most recently marked first. Marked identities
// no longer in the store are listed by their key so they can still be undone.
func (s *Store) MarkedPeople(ctx context.Context) ([]*MarkedPerson, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT m.network, m.native_id, m.mark, m.ts,
			COALESCE(pi.person_id, 0), COALESCE(p.display_name, ''), COALESCE(p.avatar, '')
		FROM most_person_mark m
		LEFT JOIN most_identity i ON i.network = m.network AND i.native_id = m.native_id
		LEFT JOIN most_person_identity pi ON pi.identity_id = i.id
		LEFT JOIN most_person p ON p.id = pi.person_id
		ORDER BY m.ts DESC, m.network, m.native_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byPerson := map[int64]*MarkedPerson{}
	byKey := map[string]*MarkedPerson{}
	var out []*MarkedPerson
	for rows.Next() {
		var network, native, mark, name, avatar string
		var ts, pid int64
		if err = rows.Scan(&network, &native, &mark, &ts, &pid, &name, &avatar); err != nil {
			return nil, err
		}
		key := network + "/" + native
		var e *MarkedPerson
		if pid != 0 {
			e = byPerson[pid]
		} else {
			e = byKey[key]
		}
		if e == nil {
			e = &MarkedPerson{PersonID: pid, Name: name, Avatar: avatar}
			if pid != 0 {
				byPerson[pid] = e
			} else {
				e.Name = key
				byKey[key] = e
			}
			out = append(out, e)
		}
		if !containsStr(e.Identities, key) {
			e.Identities = append(e.Identities, key)
		}
		if !containsStr(e.Networks, network) {
			e.Networks = append(e.Networks, network)
		}
		switch mark {
		case MarkHidden:
			e.Hidden = true
			e.HiddenTS = max(e.HiddenTS, ts)
		case MarkBlocked:
			e.Blocked = true
			e.BlockedTS = max(e.BlockedTS, ts)
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	for _, e := range out {
		sort.Strings(e.Networks)
	}
	return out, nil
}

// ---- action history ----

// PersonAction is one entry of a person's action history.
type PersonAction struct {
	ID         int64    `json:"id"`
	TS         int64    `json:"ts"`
	Kind       string   `json:"kind"`
	Network    string   `json:"network,omitempty"`
	AccountID  string   `json:"account_id,omitempty"`
	Identities []string `json:"identities"`
	Detail     string   `json:"detail,omitempty"`
}

func logPersonAction(ctx context.Context, db execer, ts int64, kind, network, accountID string, identities []string, detail string) error {
	if identities == nil {
		identities = []string{}
	}
	b, err := json.Marshal(identities)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `INSERT INTO most_person_action (ts, kind, network, account_id, identities, detail) VALUES (?, ?, ?, ?, ?, ?)`,
		ts, kind, network, accountID, string(b), detail)
	return err
}

// LogPersonAction records a network-side action on a person's identities.
func (s *Store) LogPersonAction(ctx context.Context, kind, network, accountID string, identities []string, detail string) error {
	return logPersonAction(ctx, s.DB, now(), kind, network, accountID, identities, detail)
}

// PersonActions lists the action history of the person's current identities, newest first.
func (s *Store) PersonActions(ctx context.Context, personID int64) ([]*PersonAction, error) {
	as, _, err := s.personAnchors(ctx, s.DB, personID)
	if err != nil {
		return nil, err
	}
	mine := map[string]bool{}
	for _, a := range as {
		mine[a.key()] = true
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT id, ts, kind, network, account_id, identities, detail FROM most_person_action ORDER BY ts DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*PersonAction{}
	for rows.Next() {
		a := &PersonAction{}
		var ids string
		if err = rows.Scan(&a.ID, &a.TS, &a.Kind, &a.Network, &a.AccountID, &ids, &a.Detail); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(ids), &a.Identities)
		for _, k := range a.Identities {
			if mine[k] {
				out = append(out, a)
				break
			}
		}
	}
	return out, rows.Err()
}

// ---- forget ----

// ForgetIdentity is one identity in a Forget plan.
type ForgetIdentity struct {
	IdentityID int64  `json:"identity_id"`
	Network    string `json:"network"`
	Name       string `json:"name"`
	Handle     string `json:"handle,omitempty"`
	// Origins are how the identity is known that Forget removes ("search", "lookup").
	Origins []string `json:"origins,omitempty"`
	// Kept says why the identity stays: "card", "directory", "email", "import", "history" or
	// "groups". Empty when Forget removes it.
	Kept string `json:"kept,omitempty"`
	// KeptRelation is the directory relation of a "directory" identity, for its explanation.
	KeptRelation string `json:"kept_relation,omitempty"`
}

// ForgetChat is one 1:1 conversation of the person, which Forget deletes only on request.
type ForgetChat struct {
	ConversationID int64  `json:"conversation_id"`
	Network        string `json:"network"`
	AccountID      string `json:"account_id"`
	Messages       int    `json:"messages"`
}

// ForgetPlan is what Forget would remove and keep, for the confirmation.
type ForgetPlan struct {
	PersonID   int64             `json:"person_id"`
	Name       string            `json:"name"`
	Identities []*ForgetIdentity `json:"identities"`
	Chats      []*ForgetChat     `json:"chats"`
}

// PlanForget lists what Forget would remove and keep for a person (people.md "Forget"). The
// history choice is the caller's: identities kept only for their 1:1 history carry "history".
func (s *Store) PlanForget(ctx context.Context, personID int64) (*ForgetPlan, error) {
	return s.planForget(ctx, s.DB, personID)
}

func (s *Store) planForget(ctx context.Context, q querier, personID int64) (*ForgetPlan, error) {
	as, self, err := s.personAnchors(ctx, q, personID)
	if err != nil {
		return nil, err
	}
	if self {
		return nil, ErrSelfPerson
	}
	plan := &ForgetPlan{PersonID: personID, Identities: []*ForgetIdentity{}, Chats: []*ForgetChat{}}
	_ = q.QueryRowContext(ctx, `SELECT display_name FROM most_person WHERE id = ?`, personID).Scan(&plan.Name)
	chats := map[int64]*ForgetChat{}
	for _, a := range as {
		fi := &ForgetIdentity{IdentityID: a.ID, Network: a.Network}
		_ = q.QueryRowContext(ctx, `SELECT display_name, COALESCE(json_extract(extra, '$.handle'), '') FROM most_identity WHERE id = ?`, a.ID).
			Scan(&fi.Name, &fi.Handle)
		plan.Identities = append(plan.Identities, fi)
		if cardNetworks[a.Network] {
			fi.Kept = "card"
			continue
		}
		rows, err := q.QueryContext(ctx, `SELECT account_id, origin, relation FROM most_identity_source WHERE identity_id = ?`, a.ID)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var acct, origin, relation string
			if err = rows.Scan(&acct, &origin, &relation); err != nil {
				rows.Close()
				return nil, err
			}
			switch {
			case strings.HasPrefix(acct, "file-import/"):
				fi.Kept = keepFirst(fi.Kept, "import")
			case origin == OriginSearch || origin == OriginLookup:
				if !containsStr(fi.Origins, origin) {
					fi.Origins = append(fi.Origins, origin)
				}
			case origin == OriginChat:
				// A network's chat list; the conversations themselves decide below.
			case origin == OriginCard:
				fi.Kept = keepFirst(fi.Kept, "card")
			case origin == OriginDirectory:
				if fi.Kept == "" {
					fi.KeptRelation = relation
				}
				fi.Kept = keepFirst(fi.Kept, "directory")
			default:
				fi.Kept = keepFirst(fi.Kept, origin)
			}
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return nil, err
		}
		if fi.Kept != "" {
			continue
		}
		// Group conversations and items outside the person's 1:1 chats keep the identity.
		var groups int
		if err = q.QueryRowContext(ctx, `SELECT
				(SELECT COUNT(*) FROM most_conversation_identity ci JOIN most_conversation c ON c.id = ci.conversation_id
					WHERE ci.identity_id = ?1 AND NOT (c.kind = 'dm' AND c.thread_kind = 'person')) +
				(SELECT COUNT(*) FROM most_item it JOIN most_conversation c ON c.id = it.conversation_id
					WHERE it.sender_identity_id = ?1 AND NOT (c.kind = 'dm' AND c.thread_kind = 'person')) +
				(SELECT COUNT(*) FROM most_item_identity ii JOIN most_item it ON it.id = ii.item_id JOIN most_conversation c ON c.id = it.conversation_id
					WHERE ii.identity_id = ?1 AND NOT (c.kind = 'dm' AND c.thread_kind = 'person'))`, a.ID).Scan(&groups); err != nil {
			return nil, err
		}
		if groups > 0 {
			fi.Kept = "groups"
			continue
		}
		crows, err := q.QueryContext(ctx, `SELECT c.id, c.account_id, (SELECT COUNT(*) FROM most_item it WHERE it.conversation_id = c.id AND it.relation_type = '')
			FROM most_conversation_identity ci JOIN most_conversation c ON c.id = ci.conversation_id
			WHERE ci.identity_id = ? AND c.kind = 'dm' AND c.thread_kind = 'person'`, a.ID)
		if err != nil {
			return nil, err
		}
		for crows.Next() {
			ch := &ForgetChat{Network: a.Network}
			if err = crows.Scan(&ch.ConversationID, &ch.AccountID, &ch.Messages); err != nil {
				crows.Close()
				return nil, err
			}
			if chats[ch.ConversationID] == nil {
				chats[ch.ConversationID] = ch
				plan.Chats = append(plan.Chats, ch)
			}
			fi.Kept = "history"
		}
		crows.Close()
		if err = crows.Err(); err != nil {
			return nil, err
		}
	}
	sort.Slice(plan.Chats, func(i, j int) bool { return plan.Chats[i].ConversationID < plan.Chats[j].ConversationID })
	return plan, nil
}

func keepFirst(cur, next string) string {
	if cur != "" {
		return cur
	}
	return next
}

// ForgetResult is what Forget did.
type ForgetResult struct {
	Removed      int     `json:"removed"`
	Kept         int     `json:"kept"`
	DeletedChats []int64 `json:"deleted_chats,omitempty"`
	KeptHidden   bool    `json:"kept_hidden"`
	// Forgotten are the deleted identities, for Graph to forget too.
	Forgotten []string `json:"-"`
}

// ForgetPerson removes what mux learned about a person only from search and lookups (people.md
// "Forget"). With deleteHistory, the person's 1:1 conversations and their items are deleted from
// this device. Identities left with no provenance, conversation or item are deleted and remembered
// as forgotten; whatever stays is hidden. Contact cards, directory, email and import data are never
// touched.
func (s *Store) ForgetPerson(ctx context.Context, personID int64, deleteHistory bool) (*ForgetResult, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	plan, err := s.planForget(ctx, tx, personID)
	if err != nil {
		return nil, err
	}
	as, _, err := s.personAnchors(ctx, tx, personID)
	if err != nil {
		return nil, err
	}
	byID := map[int64]anchor{}
	for _, a := range as {
		byID[a.ID] = a
	}
	res := &ForgetResult{}
	ts := now()
	if deleteHistory {
		for _, ch := range plan.Chats {
			if _, err = tx.ExecContext(ctx, `DELETE FROM most_pref WHERE scope = ? AND key = CAST(? AS TEXT)`, UnreadFromScope, ch.ConversationID); err != nil {
				return nil, err
			}
			if _, err = tx.ExecContext(ctx, `DELETE FROM most_conversation WHERE id = ?`, ch.ConversationID); err != nil {
				return nil, err
			}
			res.DeletedChats = append(res.DeletedChats, ch.ConversationID)
		}
	}
	var keptKeys, goneKeys []string
	for _, fi := range plan.Identities {
		a := byID[fi.IdentityID]
		if fi.Kept != "" && !(deleteHistory && fi.Kept == "history") {
			keptKeys = append(keptKeys, a.key())
			res.Kept++
			continue
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM most_identity_source WHERE identity_id = ? AND origin IN ('search', 'lookup', 'chat')`, a.ID); err != nil {
			return nil, err
		}
		var left int
		if err = tx.QueryRowContext(ctx, `SELECT
				(SELECT COUNT(*) FROM most_identity_source WHERE identity_id = ?1) +
				(SELECT COUNT(*) FROM most_conversation_identity WHERE identity_id = ?1) +
				(SELECT COUNT(*) FROM most_item_identity WHERE identity_id = ?1) +
				(SELECT COUNT(*) FROM most_item WHERE sender_identity_id = ?1)`, a.ID).Scan(&left); err != nil {
			return nil, err
		}
		if left > 0 {
			keptKeys = append(keptKeys, a.key())
			res.Kept++
			continue
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM most_identity WHERE id = ?`, a.ID); err != nil {
			return nil, err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO most_forgotten_identity (network, native_id, ts) VALUES (?, ?, ?)
			ON CONFLICT (network, native_id) DO UPDATE SET ts = excluded.ts`, a.Network, a.NativeID, ts); err != nil {
			return nil, err
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM most_person_mark WHERE network = ? AND native_id = ?`, a.Network, a.NativeID); err != nil {
			return nil, err
		}
		goneKeys = append(goneKeys, a.key())
		res.Removed++
	}
	for _, k := range keptKeys {
		network, native, _ := strings.Cut(k, "/")
		if _, err = tx.ExecContext(ctx, `INSERT INTO most_person_mark (network, native_id, mark, ts) VALUES (?, ?, 'hidden', ?)
			ON CONFLICT (network, native_id, mark) DO UPDATE SET ts = excluded.ts`, network, native, ts); err != nil {
			return nil, err
		}
		res.KeptHidden = true
	}
	res.Forgotten = goneKeys
	detail := fmt.Sprintf("removed %d, kept %d, chats deleted %d", res.Removed, res.Kept, len(res.DeletedChats))
	all := append(append([]string{}, goneKeys...), keptKeys...)
	if err = logPersonAction(ctx, tx, ts, ActionForget, "", "", all, detail); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	for _, c := range res.DeletedChats {
		s.conversationChanged(c)
	}
	s.identityChanged(0)
	return res, nil
}

// ForgottenKeys returns which of the given "network/native_id" keys the user forgot and that have
// no identity in the store now.
func (s *Store) ForgottenKeys(ctx context.Context, keys []string) (map[string]bool, error) {
	out := map[string]bool{}
	for _, k := range keys {
		network, native, ok := strings.Cut(k, "/")
		if !ok {
			continue
		}
		var n int
		if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_forgotten_identity f
			WHERE f.network = ? AND f.native_id = ?
			AND NOT EXISTS (SELECT 1 FROM most_identity i WHERE i.network = f.network AND i.native_id = f.native_id)`,
			network, native).Scan(&n); err != nil {
			return nil, err
		}
		if n > 0 {
			out[k] = true
		}
	}
	return out, nil
}

// ClearForgotten drops the forgotten entries of identities stored again by an explicit lookup.
func (s *Store) ClearForgotten(ctx context.Context, keys []string) error {
	for _, k := range keys {
		network, native, ok := strings.Cut(k, "/")
		if !ok {
			continue
		}
		if _, err := s.DB.ExecContext(ctx, `DELETE FROM most_forgotten_identity WHERE network = ? AND native_id = ?`, network, native); err != nil {
			return err
		}
	}
	return nil
}

// PersonAnchorKeys lists a person's identities as "network/native_id", for the action history.
func (s *Store) PersonAnchorKeys(ctx context.Context, personID int64) ([]string, error) {
	as, _, err := s.personAnchors(ctx, s.DB, personID)
	if err != nil {
		return nil, err
	}
	return anchorKeys(as), nil
}

// NetworkPersonActionsSince counts an account's network-side person actions since ts, for pacing
// (safety.md "Person actions on a network").
func (s *Store) NetworkPersonActionsSince(ctx context.Context, accountID string, ts int64) (int, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_person_action WHERE account_id = ? AND network <> '' AND ts >= ?`,
		accountID, ts).Scan(&n)
	return n, err
}
