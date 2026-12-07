package people

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"most/core/store"
)

// Every manual change goes through the merge-op log and is followed by a recomputation, so manual
// grouping stays deterministic and replayable (people.md).

func newOpID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// appendOp writes one op with a timestamp later than every op before it.
func (e *Engine) appendOp(ctx context.Context, kind string, args OpArgs) error {
	return appendOpOn(ctx, e.s.DB, kind, args)
}

// appendOpID is appendOp returning the new op's ID, for an action that can be undone.
func (e *Engine) appendOpID(ctx context.Context, kind string, args OpArgs) (string, error) {
	return appendOpOnID(ctx, e.s.DB, kind, args)
}

type groupOpWriter interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func appendOpOn(ctx context.Context, db groupOpWriter, kind string, args OpArgs) error {
	_, err := appendOpOnID(ctx, db, kind, args)
	return err
}

func appendOpOnID(ctx context.Context, db groupOpWriter, kind string, args OpArgs) (string, error) {
	ts := time.Now().UnixMilli()
	var last int64
	if err := db.QueryRowContext(ctx, `SELECT COALESCE(MAX(ts), 0) FROM most_merge_op`).Scan(&last); err != nil {
		return "", err
	}
	if ts <= last {
		ts = last + 1
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return "", err
	}
	id := newOpID()
	_, err = db.ExecContext(ctx, `INSERT INTO most_merge_op (op_id, ts, kind, args) VALUES (?, ?, ?, ?)`, id, ts, kind, string(raw))
	return id, err
}

// UndoOps removes the ops a card's merge or dismiss wrote, so grouping and suggestions are as they
// were before it (people.md "Suggestions"). Only merge and dismiss ops can be removed this way.
func (e *Engine) UndoOps(ctx context.Context, ids []string) (*Change, error) {
	if len(ids) == 0 {
		return nil, errors.New("nothing to undo")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	tx, err := e.s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	for _, id := range ids {
		var kind string
		if err = tx.QueryRowContext(ctx, `SELECT kind FROM most_merge_op WHERE op_id = ?`, id).Scan(&kind); err != nil {
			return nil, errors.New("this change can no longer be undone")
		}
		if kind != OpMerge && kind != OpDismiss {
			return nil, errors.New("this change can no longer be undone")
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM most_merge_op WHERE op_id = ?`, id); err != nil {
			return nil, err
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return e.recomputeLocked(ctx)
}

// Ops returns the whole merge-op log, oldest first.
func (e *Engine) Ops(ctx context.Context) ([]Op, error) {
	return loadOps(ctx, e.s.DB)
}

func (e *Engine) refsOfIdentities(ctx context.Context, ids []int64) ([]Ref, error) {
	seen := map[int64]bool{}
	var out []Ref
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		ident, err := e.s.GetIdentity(ctx, id)
		if err != nil {
			return nil, err
		}
		if ident == nil {
			return nil, fmt.Errorf("no identity %d", id)
		}
		out = append(out, Ref{ident.Network, ident.NativeID})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].less(out[j]) })
	return out, nil
}

func (e *Engine) personIdentityIDs(ctx context.Context, personID int64) ([]int64, error) {
	rows, err := e.s.DB.QueryContext(ctx, `SELECT identity_id FROM most_person_identity WHERE person_id = ? ORDER BY identity_id`, personID)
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

func (e *Engine) personOfIdentity(ctx context.Context, identityID int64) (int64, error) {
	var p int64
	err := e.s.DB.QueryRowContext(ctx, `SELECT person_id FROM most_person_identity WHERE identity_id = ? LIMIT 1`, identityID).Scan(&p)
	return p, err
}

// expand collects every identity of the given persons plus the given identities.
func (e *Engine) expand(ctx context.Context, personIDs, identityIDs []int64) ([]int64, error) {
	all := append([]int64(nil), identityIDs...)
	for _, p := range personIDs {
		ids, err := e.personIdentityIDs(ctx, p)
		if err != nil {
			return nil, err
		}
		if len(ids) == 0 {
			return nil, fmt.Errorf("no person %d", p)
		}
		all = append(all, ids...)
	}
	return all, nil
}

// Merge merges the given persons and identities into one person. It returns the resulting person.
func (e *Engine) Merge(ctx context.Context, personIDs, identityIDs []int64) (int64, *Change, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	p, change, _, err := e.mergeLocked(ctx, personIDs, identityIDs)
	return p, change, err
}

// mergeLocked writes the merge op and returns the merged person and the op's ID.
func (e *Engine) mergeLocked(ctx context.Context, personIDs, identityIDs []int64) (int64, *Change, string, error) {
	all, err := e.expand(ctx, personIDs, identityIDs)
	if err != nil {
		return 0, nil, "", err
	}
	refs, err := e.refsOfIdentities(ctx, all)
	if err != nil {
		return 0, nil, "", err
	}
	if len(refs) < 2 {
		return 0, nil, "", errors.New("select at least two contacts to merge")
	}
	id, err := e.appendOpID(ctx, OpMerge, OpArgs{Identities: refs})
	if err != nil {
		return 0, nil, "", err
	}
	change, err := e.recomputeLocked(ctx)
	if err != nil {
		return 0, nil, id, err
	}
	p, err := e.personOfIdentity(ctx, all[0])
	return p, change, id, err
}

// Split splits the given identities off a person; they stay together as a new person. Hub pins
// anchored at a split-off identity move to an identity that stayed (data-model.md).
func (e *Engine) Split(ctx context.Context, personID int64, identityIDs []int64) (int64, *Change, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	members, err := e.personIdentityIDs(ctx, personID)
	if err != nil {
		return 0, nil, err
	}
	in := map[int64]bool{}
	for _, id := range members {
		in[id] = true
	}
	offSet := map[int64]bool{}
	var off, from []int64
	for _, id := range identityIDs {
		if !in[id] {
			return 0, nil, fmt.Errorf("identity %d is not part of person %d", id, personID)
		}
		if !offSet[id] {
			offSet[id] = true
			off = append(off, id)
		}
	}
	for _, id := range members {
		if !offSet[id] {
			from = append(from, id)
		}
	}
	if len(off) == 0 || len(from) == 0 {
		return 0, nil, errors.New("split needs at least one identity to split off and one to keep")
	}
	offRefs, err := e.refsOfIdentities(ctx, off)
	if err != nil {
		return 0, nil, err
	}
	fromRefs, err := e.refsOfIdentities(ctx, from)
	if err != nil {
		return 0, nil, err
	}
	if err = e.reanchorPins(ctx, offRefs, fromRefs); err != nil {
		return 0, nil, err
	}
	if err = e.appendOp(ctx, OpSplit, OpArgs{Off: offRefs, From: fromRefs}); err != nil {
		return 0, nil, err
	}
	change, err := e.recomputeLocked(ctx)
	if err != nil {
		return 0, nil, err
	}
	p, err := e.personOfIdentity(ctx, off[0])
	return p, change, err
}

func (e *Engine) reanchorPins(ctx context.Context, off, from []Ref) error {
	pins, err := e.s.ListPins(ctx)
	if err != nil {
		return err
	}
	offKeys := map[string]bool{}
	for _, r := range off {
		offKeys[store.PersonPinKey(r.Network, r.NativeID)] = true
	}
	for _, p := range pins {
		if !p.Pinned || !offKeys[p.Key] {
			continue
		}
		if err = e.s.SetPin(ctx, p.Key, false, p.Position); err != nil {
			return err
		}
		if err = e.s.SetPin(ctx, store.PersonPinKey(from[0].Network, from[0].NativeID), true, p.Position); err != nil {
			return err
		}
	}
	// Profile members, assignments and exclusions stay with the person too (people.md "Profiles").
	if len(from) > 0 {
		return e.s.ReanchorProfileKeys(ctx, offKeys, store.PersonPinKey(from[0].Network, from[0].NativeID))
	}
	return nil
}

// Rename names a person; an empty name returns to the automatic name.
func (e *Engine) Rename(ctx context.Context, personID int64, name string) (*Change, error) {
	return e.SetPersonName(ctx, personID, name, 0)
}

// SetPersonName chooses a linked identity's name, a custom name, or the automatic name.
func (e *Engine) SetPersonName(ctx context.Context, personID int64, name string, identityID int64) (*Change, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	ids, err := e.personIdentityIDs(ctx, personID)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, fmt.Errorf("no person %d", personID)
	}
	refs, err := e.refsOfIdentities(ctx, ids)
	if err != nil {
		return nil, err
	}
	args := OpArgs{Identities: refs, Name: strings.TrimSpace(name)}
	if identityID != 0 {
		if args.Name != "" {
			return nil, fmt.Errorf("choose a linked identity or enter a custom name")
		}
		var source Ref
		var displayName string
		err = e.s.DB.QueryRowContext(ctx, `
			SELECT i.network, i.native_id, i.display_name
			FROM most_person_identity pi JOIN most_identity i ON i.id = pi.identity_id
			WHERE pi.person_id = ? AND i.id = ?`, personID, identityID).
			Scan(&source.Network, &source.NativeID, &displayName)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if strings.TrimSpace(displayName) == "" {
			return nil, errors.New("this contact name is no longer available")
		}
		args.NameSource = &source
	}
	if err = e.appendOp(ctx, OpRename, args); err != nil {
		return nil, err
	}
	return e.recomputeLocked(ctx)
}

func (e *Engine) findSuggestion(id string) *Suggestion {
	for _, s := range e.suggestions {
		if s.ID == id {
			return s
		}
	}
	return nil
}

// Dismiss hides a suggestion for good.
func (e *Engine) Dismiss(ctx context.Context, suggestionID string) (*Change, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.findSuggestion(suggestionID)
	if s == nil {
		return nil, errors.New("no such suggestion")
	}
	if err := e.appendOp(ctx, OpDismiss, OpArgs{A: s.refsA, B: s.refsB}); err != nil {
		return nil, err
	}
	return e.recomputeLocked(ctx)
}

// Accept merges a suggestion. With no persons or identities given it merges the two suggested
// persons; otherwise it merges the edited group, and the original pair is dismissed so a member the
// user removed is not suggested again.
func (e *Engine) Accept(ctx context.Context, suggestionID string, personIDs, identityIDs []int64) (int64, *Change, error) {
	e.mu.Lock()
	s := e.findSuggestion(suggestionID)
	if hasNearbyProfile(ctx) {
		var excluded map[int64]bool
		if e.DiscoveryExcluded != nil {
			excluded = e.DiscoveryExcluded(ctx)
		}
		proposals, err := e.viewSuggestions(ctx, excluded)
		if err != nil {
			e.mu.Unlock()
			return 0, nil, err
		}
		s = nil
		for _, proposal := range proposals {
			if proposal.ID == suggestionID {
				s = proposal
				break
			}
		}
	}
	if s == nil {
		e.mu.Unlock()
		return 0, nil, errors.New("no such suggestion")
	}
	if err := e.CheckNearbyMerge(ctx, s.PersonIDs[:], nil); err != nil {
		e.mu.Unlock()
		return 0, nil, err
	}
	if err := e.CheckNearbyMerge(ctx, personIDs, identityIDs); err != nil {
		e.mu.Unlock()
		return 0, nil, err
	}
	edited := len(personIDs) > 0 || len(identityIDs) > 0
	if !edited {
		personIDs = s.PersonIDs[:]
	} else if err := e.appendOp(ctx, OpDismiss, OpArgs{A: s.refsA, B: s.refsB}); err != nil {
		e.mu.Unlock()
		return 0, nil, err
	}
	e.mu.Unlock()
	return e.Merge(ctx, personIDs, identityIDs)
}

// Suggestions returns the open suggestions of the last recomputation.
func (e *Engine) Suggestions(exclusions ...map[int64]bool) []*Suggestion {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(exclusions) == 0 || len(exclusions[0]) == 0 {
		return append([]*Suggestion(nil), e.suggestions...)
	}
	excluded := exclusions[0]
	out := make([]*Suggestion, 0, len(e.suggestions))
	for _, suggestion := range e.suggestions {
		if !excluded[suggestion.PersonIDs[0]] && !excluded[suggestion.PersonIDs[1]] {
			out = append(out, suggestion)
		}
	}
	return out
}
