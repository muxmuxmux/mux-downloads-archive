package people

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The user's own identities beyond the accounts' logins (people.md "Marking yourself"): marks and
// dismissed candidates are user-curated rows of most_self_identity, keyed by network and normalised
// native ID, so they survive regrouping and rebuilds of the derived tables.

// Self-identity states.
const (
	SelfMine    = "mine"
	SelfNotMine = "not_mine"
)

// selfKey normalises a native ID for most_self_identity: an email address is lowercased.
func selfKey(network, nativeID string) Ref {
	nativeID = strings.TrimSpace(nativeID)
	if strings.Contains(nativeID, "@") && !strings.Contains(nativeID, "/") {
		nativeID = strings.ToLower(nativeID)
	}
	return Ref{Network: network, NativeID: nativeID}
}

// loadSelfMarks returns the refs the user marked as their own.
func loadSelfMarks(ctx context.Context, db *sql.DB) (map[Ref]bool, error) {
	rows, err := db.QueryContext(ctx, `SELECT network, native_id FROM most_self_identity WHERE state = ?`, SelfMine)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[Ref]bool{}
	for rows.Next() {
		var r Ref
		if err = rows.Scan(&r.Network, &r.NativeID); err != nil {
			return nil, err
		}
		out[r] = true
	}
	return out, rows.Err()
}

func (e *Engine) setSelfState(ctx context.Context, refs []Ref, state string) error {
	tx, err := e.s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	for _, r := range refs {
		k := selfKey(r.Network, r.NativeID)
		if state == "" {
			_, err = tx.ExecContext(ctx, `DELETE FROM most_self_identity WHERE network = ? AND native_id = ?`, k.Network, k.NativeID)
		} else {
			_, err = tx.ExecContext(ctx, `INSERT INTO most_self_identity (network, native_id, state, ts) VALUES (?, ?, ?, ?)
				ON CONFLICT (network, native_id) DO UPDATE SET state = excluded.state, ts = excluded.ts`, k.Network, k.NativeID, state, now)
		}
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

// MarkSelf marks every identity of the given persons and the given identities as the user's own
// ("This is me", "This address is mine").
func (e *Engine) MarkSelf(ctx context.Context, personIDs, identityIDs []int64) (*Change, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	all, err := e.expand(ctx, personIDs, identityIDs)
	if err != nil {
		return nil, err
	}
	refs, err := e.refsOfIdentities(ctx, all)
	if err != nil {
		return nil, err
	}
	if len(refs) == 0 {
		return nil, errors.New("nothing to mark")
	}
	if err = e.setSelfState(ctx, refs, SelfMine); err != nil {
		return nil, err
	}
	return e.recomputeLocked(ctx)
}

// MarkSelfRef marks one network/native ID as the user's own, such as an "Is this you?" candidate
// that has no identity yet; state is SelfMine, SelfNotMine, or "" to remove the row (unmark).
func (e *Engine) MarkSelfRef(ctx context.Context, r Ref, state string) (*Change, error) {
	if r.Network == "" || r.NativeID == "" {
		return nil, errors.New("missing network or address")
	}
	if state != "" && state != SelfMine && state != SelfNotMine {
		return nil, errors.New("unknown state")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.setSelfState(ctx, []Ref{r}, state); err != nil {
		return nil, err
	}
	return e.recomputeLocked(ctx)
}

// UnmarkSelf removes the user's marks from the given identities.
func (e *Engine) UnmarkSelf(ctx context.Context, identityIDs []int64) (*Change, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	refs, err := e.refsOfIdentities(ctx, identityIDs)
	if err != nil {
		return nil, err
	}
	if err = e.setSelfState(ctx, refs, ""); err != nil {
		return nil, err
	}
	return e.recomputeLocked(ctx)
}

// syncMarkedMail makes email from a marked identity count as sent by the user, and restores the
// email of an identity that is no longer marked (email.md "Direction"). most_self_mail remembers
// which items a mark turned, so unmarking restores only those. It reports whether any item changed.
func (e *Engine) syncMarkedMail(ctx context.Context, snap *snapshot) (bool, error) {
	var ids []string
	for _, r := range snap.idents {
		if snap.markedRefs[selfKey(r.Ref.Network, r.Ref.NativeID)] {
			ids = append(ids, itoa(r.ID))
		}
	}
	in := "(" + strings.Join(ids, ",") + ")"
	stale := ""
	if len(ids) > 0 {
		stale = ` AND sender_identity_id IN ` + in
	}
	tx, err := e.s.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	changed := false
	exec := func(q string) error {
		res, err := tx.ExecContext(ctx, q)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n > 0 && strings.HasPrefix(q, "UPDATE") {
			changed = true
		}
		return nil
	}
	// Unmarked: back to received. An item whose sender is still marked keeps its row.
	q := `UPDATE most_item SET from_me = 0 WHERE from_me = 1 AND native_id IN (SELECT item_native_id FROM most_self_mail)`
	keep := `DELETE FROM most_self_mail`
	if len(ids) > 0 {
		q += ` AND (sender_identity_id IS NULL OR sender_identity_id NOT IN ` + in + `)`
		keep += ` WHERE item_native_id NOT IN (SELECT native_id FROM most_item WHERE kind = 'email'` + stale + `)`
	}
	if err = exec(q); err != nil {
		return false, err
	}
	if err = exec(keep); err != nil {
		return false, err
	}
	if len(ids) > 0 {
		if err = exec(`INSERT OR IGNORE INTO most_self_mail (item_native_id)
			SELECT native_id FROM most_item WHERE kind = 'email' AND from_me = 0` + stale); err != nil {
			return false, err
		}
		if err = exec(`UPDATE most_item SET from_me = 1 WHERE kind = 'email' AND from_me = 0` + stale); err != nil {
			return false, err
		}
	}
	return changed, tx.Commit()
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// SelfAddress is one of the user's own identities, or an "Is this you?" candidate.
type SelfAddress struct {
	IdentityID int64  `json:"identity_id,omitempty"`
	Network    string `json:"network"`
	NativeID   string `json:"native_id"`
	Name       string `json:"name,omitempty"`
	// Account is true for an account's own identity (and what is grouped with it): not removable.
	Account bool `json:"account,omitempty"`
	// Marked is true for an identity the user marked: Remove undoes the mark.
	Marked bool `json:"marked,omitempty"`
	// Messages counts the sent messages a candidate was seen on.
	Messages int `json:"messages,omitempty"`
	// Reason says why a candidate that is not a sending address is offered.
	Reason string `json:"reason,omitempty"`
}

// SelfAddresses lists every identity of the self persons.
func (e *Engine) SelfAddresses(ctx context.Context) ([]SelfAddress, error) {
	marks, err := loadSelfMarks(ctx, e.s.DB)
	if err != nil {
		return nil, err
	}
	rows, err := e.s.DB.QueryContext(ctx, `
		SELECT i.id, i.network, i.native_id, i.display_name FROM most_person p
		JOIN most_person_identity pi ON pi.person_id = p.id JOIN most_identity i ON i.id = pi.identity_id
		WHERE p.is_self = 1 ORDER BY i.network, i.native_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SelfAddress{}
	for rows.Next() {
		var a SelfAddress
		if err = rows.Scan(&a.IdentityID, &a.Network, &a.NativeID, &a.Name); err != nil {
			return nil, err
		}
		a.Marked = marks[selfKey(a.Network, a.NativeID)]
		a.Account = !a.Marked
		out = append(out, a)
	}
	return out, rows.Err()
}

// SelfCandidates finds addresses the user sends from that no account owns and that are not marked
// or dismissed: the sender of email the user sent, and the Reply-To of email from the user's own
// addresses (people.md "Is this you?"). The most used come first.
func (e *Engine) SelfCandidates(ctx context.Context) ([]SelfAddress, error) {
	db := e.s.DB
	decided := map[Ref]bool{}
	rows, err := db.QueryContext(ctx, `SELECT network, native_id FROM most_self_identity`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r Ref
		if err = rows.Scan(&r.Network, &r.NativeID); err != nil {
			rows.Close()
			return nil, err
		}
		decided[r] = true
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	self := map[Ref]bool{}
	rows, err = db.QueryContext(ctx, `SELECT i.network, i.native_id FROM most_person p
		JOIN most_person_identity pi ON pi.person_id = p.id JOIN most_identity i ON i.id = pi.identity_id WHERE p.is_self = 1`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r Ref
		if err = rows.Scan(&r.Network, &r.NativeID); err != nil {
			rows.Close()
			return nil, err
		}
		self[selfKey(r.Network, r.NativeID)] = true
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}

	byRef := map[Ref]*SelfAddress{}
	add := func(r Ref, id int64, name string, n int) {
		r = selfKey(r.Network, r.NativeID)
		if r.NativeID == "" || self[r] || decided[r] {
			return
		}
		a := byRef[r]
		if a == nil {
			a = &SelfAddress{Network: r.Network, NativeID: r.NativeID}
			byRef[r] = a
		}
		if a.IdentityID == 0 {
			a.IdentityID = id
		}
		if a.Name == "" {
			a.Name = name
		}
		a.Messages += n
	}
	// Senders of email the user sent (a sent folder's copy, or the account's own From).
	rows, err = db.QueryContext(ctx, `
		SELECT i.id, i.network, i.native_id, i.display_name, COUNT(*) FROM most_item it
		JOIN most_identity i ON i.id = it.sender_identity_id
		WHERE it.kind = 'email' AND it.from_me = 1 GROUP BY i.id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r Ref
		var id int64
		var name string
		var n int
		if err = rows.Scan(&id, &r.Network, &r.NativeID, &name, &n); err != nil {
			rows.Close()
			return nil, err
		}
		add(r, id, name, n)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	// Reply-To of email the user sent.
	rows, err = db.QueryContext(ctx, `
		SELECT a.network, it.payload FROM most_item it JOIN most_account a ON a.id = it.account_id
		WHERE it.kind = 'email' AND it.from_me = 1 AND it.payload LIKE '%"reply_to"%'`)
	if err != nil {
		return nil, err
	}
	type replyTo struct {
		ReplyTo []struct {
			Name string `json:"name"`
			Addr string `json:"addr"`
		} `json:"reply_to"`
	}
	for rows.Next() {
		var network, payload string
		if err = rows.Scan(&network, &payload); err != nil {
			rows.Close()
			return nil, err
		}
		var p replyTo
		if json.Unmarshal([]byte(payload), &p) != nil {
			continue
		}
		for _, a := range p.ReplyTo {
			if addr := NormalizeEmail(a.Addr); addr != "" {
				add(Ref{network, addr}, 0, a.Name, 1)
			}
		}
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	// Identities that carry one of the other numbers or addresses on the user's own contact card
	// and belong to no one with a card (people.md "Your own card").
	var cards []any
	for network := range contactNetworks {
		cards = append(cards, network)
	}
	in := strings.TrimSuffix(strings.Repeat("?,", len(cards)), ",")
	rows, err = db.QueryContext(ctx, `
		SELECT i.id, i.network, i.native_id, i.display_name,
			(SELECT COUNT(*) FROM most_item it WHERE it.sender_identity_id = i.id) +
			(SELECT COUNT(*) FROM most_item_identity ii WHERE ii.identity_id = i.id)
		FROM most_identity_key ck
		JOIN most_identity c ON c.id = ck.identity_id AND c.network IN (`+in+`)
		JOIN most_person_identity cpi ON cpi.identity_id = c.id
		JOIN most_person cp ON cp.id = cpi.person_id AND cp.is_self = 1
		JOIN most_identity_key k ON k.type = ck.type AND k.value = ck.value AND k.identity_id <> ck.identity_id
		JOIN most_identity i ON i.id = k.identity_id AND i.network NOT IN (`+in+`)
		JOIN most_person_identity pi ON pi.identity_id = i.id
		JOIN most_person p ON p.id = pi.person_id AND p.is_self = 0
		WHERE ck.type IN ('phone', 'email') AND NOT EXISTS (
			SELECT 1 FROM most_person_identity x JOIN most_identity xi ON xi.id = x.identity_id
			WHERE x.person_id = p.id AND xi.network IN (`+in+`))
		GROUP BY i.id`, append(append(append([]any{}, cards...), cards...), cards...)...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r Ref
		var id int64
		var name string
		var n int
		if err = rows.Scan(&id, &r.Network, &r.NativeID, &name, &n); err != nil {
			rows.Close()
			return nil, err
		}
		add(r, id, name, n)
		if a := byRef[selfKey(r.Network, r.NativeID)]; a != nil && a.Reason == "" {
			a.Reason = "A number or address on your own contact card"
		}
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	out := make([]SelfAddress, 0, len(byRef))
	for _, a := range byRef {
		if a.IdentityID == 0 {
			_ = db.QueryRowContext(ctx, `SELECT id FROM most_identity WHERE network = ? AND native_id = ?`, a.Network, a.NativeID).Scan(&a.IdentityID)
		}
		out = append(out, *a)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Messages != out[j].Messages {
			return out[i].Messages > out[j].Messages
		}
		return out[i].NativeID < out[j].NativeID
	})
	return out, nil
}
