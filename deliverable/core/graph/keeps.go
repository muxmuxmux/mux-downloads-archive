package graph

import (
	"context"
	"encoding/json"
	"strings"
)

// Star and cadence ops (graph.md "Starred and cadence").
const (
	OpStar    = "star"
	OpUnstar  = "unstar"
	OpCadence = "cadence"
)

type cadenceArgs struct {
	Identities []string `json:"identities"`
	Days       int      `json:"days"`
}

// Keep is a person's Reconnect settings.
type Keep struct {
	Starred bool `json:"starred"`
	// CadenceDays is the hand-set cadence: 0 automatic, -1 never.
	CadenceDays int `json:"cadence_days"`
}

// keeps replays the star and cadence ops per identity.
func (g *Graph) keeps(ctx context.Context) (map[string]Keep, error) {
	db, err := g.conn(false)
	if err != nil {
		return map[string]Keep{}, nil
	}
	rows, err := db.QueryContext(ctx, `SELECT kind, args FROM g_user_op WHERE kind IN (?, ?, ?) ORDER BY op_id`, OpStar, OpUnstar, OpCadence)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Keep{}
	for rows.Next() {
		var kind, raw string
		if err = rows.Scan(&kind, &raw); err != nil {
			return nil, err
		}
		var a cadenceArgs
		_ = json.Unmarshal([]byte(raw), &a)
		for _, id := range a.Identities {
			k := out[id]
			switch kind {
			case OpStar:
				k.Starred = true
			case OpUnstar:
				k.Starred = false
			case OpCadence:
				k.CadenceDays = a.Days
			}
			out[id] = k
		}
	}
	return out, rows.Err()
}

// keepOf is a person's settings: starred when any identity is, and a hand-set cadence when any
// identity has one.
func keepOf(p *Person, keeps map[string]Keep) Keep {
	var k Keep
	for _, a := range p.anchors {
		x := keeps[a]
		k.Starred = k.Starred || x.Starred
		if x.CadenceDays != 0 {
			k.CadenceDays = x.CadenceDays
		}
	}
	return k
}

// PersonKeep is a person's Reconnect settings, for the profile.
func (g *Graph) PersonKeep(ctx context.Context, personID int64) (Keep, error) {
	if _, err := g.conn(true); err != nil {
		return Keep{}, nil
	}
	ps, err := g.loadPeople(ctx, []int64{personID}, nil)
	if err != nil || ps.byID[personID] == nil {
		return Keep{}, err
	}
	keeps, err := g.keeps(ctx)
	if err != nil {
		return Keep{}, err
	}
	return keepOf(ps.byID[personID], keeps), nil
}

func (g *Graph) personOp(ctx context.Context, personID int64, kind string, days int) error {
	ps, err := g.loadPeople(ctx, []int64{personID}, nil)
	if err != nil {
		return err
	}
	p := ps.byID[personID]
	if p == nil {
		return errUnknown("person", "")
	}
	g.dropRhythm()
	g.dropMoments()
	if kind == OpCadence {
		return g.appendOp(ctx, kind, cadenceArgs{Identities: p.anchors, Days: days})
	}
	return g.appendOp(ctx, kind, personOpArgs{Identities: p.anchors})
}

// SetStar stars or unstars a person.
func (g *Graph) SetStar(ctx context.Context, personID int64, on bool) error {
	kind := OpUnstar
	if on {
		kind = OpStar
	}
	return g.personOp(ctx, personID, kind, 0)
}

// SetCadence sets a person's Keep in touch cadence in days: 0 automatic, -1 never.
func (g *Graph) SetCadence(ctx context.Context, personID int64, days int) error {
	if days < -1 {
		return errUnknown("cadence", "")
	}
	return g.personOp(ctx, personID, OpCadence, days)
}

// personsOfAnchors finds the current persons of identities.
func (g *Graph) personsOfAnchors(ctx context.Context, anchors []string) []int64 {
	seen := map[int64]bool{}
	var out []int64
	for _, a := range anchors {
		network, native, _ := strings.Cut(a, "/")
		var pid int64
		err := g.main.QueryRowContext(ctx, `SELECT pi.person_id FROM most_identity i JOIN most_person_identity pi ON pi.identity_id = i.id
			WHERE i.network = ? AND i.native_id = ?`, network, native).Scan(&pid)
		if err != nil {
			continue
		}
		if !seen[pid] {
			seen[pid] = true
			out = append(out, pid)
		}
	}
	return out
}
