package graph

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// The user's word (graph.md "The user's word"): an append-only log naming identities by
// (network, native_id), and the state of each card.

// User-op kinds.
const (
	OpHidePerson = "hide_person"
	OpShowPerson = "show_person"
)

type personOpArgs struct {
	Identities []string `json:"identities"`
}

func (g *Graph) appendOp(ctx context.Context, kind string, args any) error {
	db, err := g.conn(false)
	if err != nil {
		return err
	}
	b, err := json.Marshal(args)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `INSERT INTO g_user_op (ts, kind, args) VALUES (?, ?, ?)`, g.now().UnixMilli(), kind, string(b))
	g.dropMoments()
	return err
}

// HidePerson hides a person from Graph: no card about them shows and nothing new is learned.
func (g *Graph) HidePerson(ctx context.Context, personID int64) error {
	ps, err := g.loadPeople(ctx, []int64{personID}, nil)
	if err != nil {
		return err
	}
	p := ps.byID[personID]
	if p == nil {
		return errUnknown("person", "")
	}
	return g.appendOp(ctx, OpHidePerson, personOpArgs{Identities: p.anchors})
}

// ShowPerson undoes Hide from Graph for the identities of a hidden entry.
func (g *Graph) ShowPerson(ctx context.Context, identities []string) error {
	return g.appendOp(ctx, OpShowPerson, personOpArgs{Identities: identities})
}

// hiddenAnchors is every identity Graph leaves out: those hidden from Graph, and every identity of
// a person hidden or blocked in mux (graph.md "The user's word", people.md "Hide").
func (g *Graph) hiddenAnchors(ctx context.Context) (map[string]bool, error) {
	out, err := g.graphHiddenAnchors(ctx)
	if err != nil {
		return nil, err
	}
	marked, err := g.markedAnchors(ctx)
	if err != nil {
		return nil, err
	}
	for a := range marked {
		out[a] = true
	}
	return out, nil
}

// markedAnchors lists every identity of a person the user hid or blocked in mux, from the main
// store's person marks. A store without the table (an older schema) marks nobody.
func (g *Graph) markedAnchors(ctx context.Context) (map[string]bool, error) {
	out := map[string]bool{}
	if g.main == nil {
		return out, nil
	}
	rows, err := g.main.QueryContext(ctx, `SELECT DISTINCT i2.network, i2.native_id FROM most_person_mark m
		JOIN most_identity i ON i.network = m.network AND i.native_id = m.native_id
		JOIN most_person_identity pi ON pi.identity_id = i.id
		JOIN most_person_identity pi2 ON pi2.person_id = pi.person_id
		JOIN most_identity i2 ON i2.id = pi2.identity_id`)
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return out, nil
		}
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var network, native string
		if err = rows.Scan(&network, &native); err != nil {
			return nil, err
		}
		out[network+"/"+native] = true
	}
	return out, rows.Err()
}

// graphHiddenAnchors replays the log: the identities currently hidden from Graph.
func (g *Graph) graphHiddenAnchors(ctx context.Context) (map[string]bool, error) {
	db, err := g.conn(false)
	if err != nil {
		return map[string]bool{}, nil
	}
	rows, err := db.QueryContext(ctx, `SELECT kind, args FROM g_user_op WHERE kind IN (?, ?) ORDER BY op_id`, OpHidePerson, OpShowPerson)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var kind, raw string
		if err = rows.Scan(&kind, &raw); err != nil {
			return nil, err
		}
		var a personOpArgs
		_ = json.Unmarshal([]byte(raw), &a)
		for _, id := range a.Identities {
			if kind == OpHidePerson {
				out[id] = true
			} else {
				delete(out, id)
			}
		}
	}
	return out, rows.Err()
}

// HiddenPerson is one entry of the settings screen's hidden list.
type HiddenPerson struct {
	PersonID   int64    `json:"person_id,omitempty"`
	Name       string   `json:"name"`
	Avatar     string   `json:"avatar,omitempty"`
	Identities []string `json:"identities"`
}

// HiddenPeople lists the people hidden from Graph, grouped by their current person.
func (g *Graph) HiddenPeople(ctx context.Context) ([]HiddenPerson, error) {
	hidden, err := g.graphHiddenAnchors(ctx)
	if err != nil || len(hidden) == 0 {
		return []HiddenPerson{}, err
	}
	byPerson := map[int64]*HiddenPerson{}
	var out []*HiddenPerson
	for a := range hidden {
		network, native, _ := strings.Cut(a, "/")
		var pid int64
		var name, avatar string
		err := g.main.QueryRowContext(ctx, `SELECT p.id, p.display_name, p.avatar FROM most_identity i
			JOIN most_person_identity pi ON pi.identity_id = i.id JOIN most_person p ON p.id = pi.person_id
			WHERE i.network = ? AND i.native_id = ?`, network, native).Scan(&pid, &name, &avatar)
		if err != nil {
			// The identity is gone from the main store; it is still listed so it can be shown again.
			h := &HiddenPerson{Name: a, Identities: []string{a}}
			out = append(out, h)
			continue
		}
		h := byPerson[pid]
		if h == nil {
			h = &HiddenPerson{PersonID: pid, Name: name, Avatar: avatar}
			byPerson[pid] = h
			out = append(out, h)
		}
		h.Identities = append(h.Identities, a)
	}
	res := make([]HiddenPerson, 0, len(out))
	for _, h := range out {
		res = append(res, *h)
	}
	return res, nil
}

// Card states (data-model.md "Graph database").
const (
	SignalSeen      = "seen"
	SignalDismissed = "dismissed"
	SignalSnoozed   = "snoozed"
	SignalFine      = "fine"
)

type signalState struct {
	state   string
	untilTS int64
	refTS   int64
}

func (g *Graph) signalStates(ctx context.Context) (map[string]signalState, error) {
	db, err := g.conn(false)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT key, state, until_ts, ref_ts FROM g_signal`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]signalState{}
	for rows.Next() {
		var k string
		var s signalState
		if err = rows.Scan(&k, &s.state, &s.untilTS, &s.refTS); err != nil {
			return nil, err
		}
		out[k] = s
	}
	return out, rows.Err()
}

// hides reports whether a card's state keeps it out of Today now. lastTS is a Reconnect card's
// last conversation, so "fine as it is" lapses when the person and the user talk again.
func (s signalState) hides(nowMS, lastTS int64) bool {
	switch s.state {
	case SignalDismissed:
		return true
	case SignalSnoozed:
		return nowMS < s.untilTS
	case SignalFine:
		return s.refTS == lastTS && nowMS < s.untilTS
	}
	return false
}

// Card actions (graph.md "Today").
const (
	ActSeen    = "seen"
	ActDismiss = "dismiss"
	ActSnooze  = "snooze"
	ActFine    = "fine"
)

// SnoozeFor is Reconnect's Snooze a month.
const SnoozeFor = 30 * 24 * 3600 * 1000

// Act records the user's action on a card. refTS is a Reconnect card's last conversation (its
// last_ts); "fine as it is" hides it until the silence doubles from what it is now.
func (g *Graph) Act(ctx context.Context, key, action string, refTS int64) error {
	kind, subject, _ := strings.Cut(key, ":")
	if signalKind(kind) == nil {
		return errUnknown("card", key)
	}
	subject, _, _ = strings.Cut(subject, ":")
	db, err := g.conn(false)
	if err != nil {
		return err
	}
	nowMS := g.now().UnixMilli()
	g.dropMoments()
	if kind == KindFact && (action == "confirm" || action == "reject") {
		var id int64
		if _, err := fmt.Sscan(subject, &id); err != nil {
			return errUnknown("fact", key)
		}
		return g.actOnFact(ctx, id, action)
	}
	var state string
	var until int64
	switch action {
	case ActSeen:
		_, err = db.ExecContext(ctx, `INSERT OR IGNORE INTO g_signal (key, kind, subject, state, updated_ts) VALUES (?, ?, ?, ?, ?)`,
			key, kind, subject, SignalSeen, nowMS)
		return err
	case ActDismiss:
		state = SignalDismissed
	case ActSnooze:
		state, until = SignalSnoozed, nowMS+SnoozeFor
	case ActFine:
		if refTS <= 0 || refTS > nowMS {
			return errUnknown("last conversation time", "")
		}
		state, until = SignalFine, 2*nowMS-refTS
	default:
		return errUnknown("action", action)
	}
	_, err = db.ExecContext(ctx, `INSERT INTO g_signal (key, kind, subject, state, until_ts, ref_ts, updated_ts) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (key) DO UPDATE SET state = excluded.state, until_ts = excluded.until_ts, ref_ts = excluded.ref_ts,
			updated_ts = excluded.updated_ts`, key, kind, subject, state, until, refTS, nowMS)
	return err
}

// Seen marks cards seen (opening Today); a card the user acted on keeps its state.
func (g *Graph) Seen(ctx context.Context, keys []string) error {
	for _, k := range keys {
		if err := g.Act(ctx, k, ActSeen, 0); err != nil {
			return err
		}
	}
	return nil
}

// ForgetIdentities deletes what Graph learned about the given identities ("network/native_id"):
// every claim about them or naming them, and their entities (people.md "Forget").
func (g *Graph) ForgetIdentities(ctx context.Context, identities []string) error {
	if len(identities) == 0 {
		return nil
	}
	db, err := g.conn(false)
	if err != nil {
		// Graph is off or deleted: there is nothing to forget.
		return nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, a := range identities {
		var id int64
		if err = tx.QueryRowContext(ctx, `SELECT id FROM g_entity WHERE type = ? AND key = ?`, EntityIdentity, a).Scan(&id); err != nil {
			continue
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM g_claim WHERE subject = ? OR object = ?`, id, id); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM g_entity WHERE id = ?`, id); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	g.dropMoments()
	return nil
}
