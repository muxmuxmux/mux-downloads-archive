package graph

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const manualConnectionOpKind = "manual_connection"

const SourceManualConnection = "added_by_you"

// ManualRelationship is the live user-stated evidence on a connection.
type ManualRelationship struct {
	ID    int64  `json:"id"`
	Label string `json:"label"`
}

// ManualEdge has two currently resolved people. Its stored identity anchors stay inside Graph.
type ManualEdge struct {
	A, B *Person
	ManualRelationship
}

type manualConnectionOp struct {
	ProfileID string   `json:"profile_id"`
	ID        int64    `json:"id,omitempty"`
	A         []string `json:"a,omitempty"`
	B         []string `json:"b,omitempty"`
	Label     string   `json:"label,omitempty"`
	Removed   bool     `json:"removed,omitempty"`
}

func manualConnectionOps(ctx context.Context, db execer, profileID string) (map[int64]manualConnectionOp, error) {
	rows, err := db.QueryContext(ctx, `SELECT op_id, args FROM g_user_op WHERE kind = ?
		AND json_extract(args, '$.profile_id') = ? ORDER BY op_id`, manualConnectionOpKind, profileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	live := map[int64]manualConnectionOp{}
	for rows.Next() {
		var rowID int64
		var raw string
		if err := rows.Scan(&rowID, &raw); err != nil {
			return nil, err
		}
		var op manualConnectionOp
		if err := json.Unmarshal([]byte(raw), &op); err != nil {
			return nil, err
		}
		if op.ID == 0 {
			op.ID = rowID
		}
		if op.Removed {
			delete(live, op.ID)
		} else {
			live[op.ID] = op
		}
	}
	return live, rows.Err()
}

// resolveManualEndpoint requires every identity chosen by the user to still name one person.
func resolveManualEndpoint(ps *people, anchors []string, hidden map[string]bool) *Person {
	if len(anchors) == 0 {
		return nil
	}
	p := ps.byAnchor[anchors[0]]
	if p == nil || p.self || p.hidden(hidden) {
		return nil
	}
	for _, anchor := range anchors[1:] {
		if ps.byAnchor[anchor] != p {
			return nil
		}
	}
	return p
}

// ManualConnections replays the live local relationships for this exact profile.
func (g *Graph) ManualConnections(ctx context.Context, profileID string) ([]ManualEdge, error) {
	db, err := g.conn(true)
	if err != nil {
		return nil, err
	}
	live, err := manualConnectionOps(ctx, db, profileID)
	if err != nil || len(live) == 0 {
		return nil, err
	}
	ps, err := g.loadPeople(ctx, nil, nil)
	if err != nil {
		return nil, err
	}
	hidden, err := g.hiddenAnchors(ctx)
	if err != nil {
		return nil, err
	}
	var edges []ManualEdge
	for id, op := range live {
		a, b := resolveManualEndpoint(ps, op.A, hidden), resolveManualEndpoint(ps, op.B, hidden)
		if a != nil && b != nil && a != b {
			edges = append(edges, ManualEdge{A: a, B: b, ManualRelationship: ManualRelationship{ID: id, Label: op.Label}})
		}
	}
	slices.SortFunc(edges, func(a, b ManualEdge) int {
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		return 0
	})
	return edges, nil
}

// SetManualConnection applies one explicit local add, edit or removal. The enclosing API checks
// active-profile membership before entering Graph.
func (g *Graph) SetManualConnection(ctx context.Context, profileID string, personID, otherID, id int64, label string, remove bool) error {
	const unavailable = "this connection is unavailable"
	db, err := g.conn(true)
	if err != nil {
		return err
	}
	label = strings.TrimSpace(label)
	if !remove && (label == "" || utf8.RuneCountInString(label) > 80 || strings.ContainsFunc(label, unicode.IsControl)) {
		return errors.New("enter a relationship of up to 80 characters")
	}
	if personID <= 0 || otherID <= 0 || personID == otherID || id < 0 || remove && id == 0 {
		return errors.New(unavailable)
	}
	ps, err := g.loadPeople(ctx, []int64{personID, otherID}, nil)
	if err != nil {
		return err
	}
	hidden, err := g.hiddenAnchors(ctx)
	if err != nil {
		return err
	}
	a, b := ps.byID[personID], ps.byID[otherID]
	if a == nil || b == nil || a.self || b.self || a.hidden(hidden) || b.hidden(hidden) {
		return errors.New(unavailable)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	live, err := manualConnectionOps(ctx, tx, profileID)
	if err != nil {
		return err
	}
	matches := func(op manualConnectionOp) bool {
		x, y := resolveManualEndpoint(ps, op.A, hidden), resolveManualEndpoint(ps, op.B, hidden)
		return x == a && y == b || x == b && y == a
	}
	op := manualConnectionOp{ProfileID: profileID, A: a.anchors, B: b.anchors, Label: label}
	if id == 0 {
		for _, existing := range live {
			if matches(existing) {
				return errors.New("these contacts already have a connection you added")
			}
		}
	} else {
		existing, found := live[id]
		if !found || !matches(existing) {
			return errors.New(unavailable)
		}
		if remove {
			op = manualConnectionOp{ProfileID: profileID, ID: id, Removed: true}
		} else {
			op = existing
			op.Label = label
		}
	}
	raw, err := json.Marshal(op)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO g_user_op (ts, kind, args) VALUES (?, ?, ?)`,
		g.now().UnixMilli(), manualConnectionOpKind, string(raw)); err != nil {
		return err
	}
	return tx.Commit()
}

// WithManualConnections projects user links onto a copy of the computed network. The inferred
// weights and inferred circles stay intact, including on a pair already connected by evidence.
func (g *Graph) WithManualConnections(ctx context.Context, base *NetworkResult, edges []ManualEdge, limit int) (*NetworkResult, error) {
	if len(edges) == 0 {
		return base, nil
	}
	out := *base
	out.Nodes = slices.Clone(base.Nodes)
	out.Links = slices.Clone(base.Links)
	out.Circles = slices.Clone(base.Circles)
	nodes := map[int64]int{}
	links := map[pair]int{}
	linked := map[int64]bool{}
	for i, n := range out.Nodes {
		nodes[n.Person.ID] = i
		linked[n.Person.ID] = n.Circle != UnlinkedCircle
	}
	for i, l := range out.Links {
		links[pairOf(l.A, l.B)] = i
	}
	keeps, err := g.keeps(ctx)
	if err != nil {
		return nil, err
	}
	lonePromoted := 0
	for _, e := range edges {
		_, aShown := nodes[e.A.ID]
		_, bShown := nodes[e.B.ID]
		if limit > 0 {
			want := len(out.Nodes)
			if !aShown {
				want++
			}
			if !bShown {
				want++
			}
			if want > limit && (!aShown || !bShown) {
				continue
			}
		}
		for _, endpoint := range []*Person{e.A, e.B} {
			id := endpoint.ID
			if i, ok := nodes[id]; ok {
				if out.Nodes[i].Circle == UnlinkedCircle {
					out.Nodes[i].Circle = 0
					out.Nodes[i].Strength = 1
					lonePromoted++
				}
			} else {
				node := networkNodeOf(endpoint, 0, 1)
				keep := keepOf(endpoint, keeps)
				node.Starred, node.CadenceDays = keep.Starred, keep.CadenceDays
				nodes[id] = len(out.Nodes)
				out.Nodes = append(out.Nodes, node)
			}
			if !linked[id] {
				out.Total++
				linked[id] = true
			}
		}
		p := pairOf(e.A.ID, e.B.ID)
		if i, exists := links[p]; exists {
			out.Links[i].Manual = true
			out.Links[i].Archived = false
		} else {
			links[p] = len(out.Links)
			out.Links = append(out.Links, NetworkLink{A: p.a, B: p.b, Weight: 1, Manual: true})
		}
	}
	if lonePromoted != 0 {
		i := slices.IndexFunc(out.Circles, func(c NetworkCircle) bool { return c.ID == UnlinkedCircle })
		if i != -1 {
			out.Circles[i].Count -= lonePromoted
			if out.Circles[i].Count <= 0 {
				out.Circles = slices.Delete(out.Circles, i, i+1)
			}
		}
	}
	return &out, nil
}
