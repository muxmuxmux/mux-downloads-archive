package graph

import (
	"context"
	"encoding/json"
	"sort"
	"strings"

	"most/core/graph/geo"
	"most/core/store"
)

// Family and household links from the user's address book (graph.md "Connections").
const (
	EdgeFamily    = "family"
	EdgeHousehold = "household"
	EdgeLabel     = "label"

	familyWeight    = 3
	householdWeight = 2
	// maxHousehold is the most people one address may link; more is an office or a block.
	maxHousehold = 8
)

// cardRow is one contact card: its person, name and relations.
type cardRow struct {
	person    int64
	name      string
	relations []store.ContactDetailValue
}

// loadCards reads every contact card with its person, the user's own cards included.
func (g *Graph) loadCards(ctx context.Context) ([]cardRow, error) {
	rows, err := g.main.QueryContext(ctx, `SELECT pi.person_id, i.display_name,
		COALESCE(json_extract(i.extra, '$.`+store.DeviceContactDetailsField+`'), '')
		FROM most_identity i JOIN most_person_identity pi ON pi.identity_id = i.id
		WHERE i.network IN ('androidcontacts', 'maccontacts', 'qrcontacts')
		ORDER BY pi.person_id, i.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []cardRow
	for rows.Next() {
		var c cardRow
		var details string
		if err = rows.Scan(&c.person, &c.name, &details); err != nil {
			return nil, err
		}
		if details != "" {
			var all []store.ContactDetailValue
			if json.Unmarshal([]byte(details), &all) == nil {
				for _, d := range all {
					if d.Kind == "relationship" && strings.TrimSpace(d.Value) != "" {
						c.relations = append(c.relations, d)
					}
				}
			}
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// linkFamily adds family links from card relations and household links from shared card
// addresses. [link] links two of the user's people; the user's own card links through linkMe.
func (g *Graph) linkFamily(ctx context.Context, n *network, ps *people, link func(x, y int64, kind string, w, max float64, ev string)) error {
	cards, err := g.loadCards(ctx)
	if err != nil {
		return err
	}
	// The persons each folded card name belongs to, and each known person's folded name.
	byCardName := map[string]map[int64]bool{}
	for _, c := range cards {
		if k := geo.Fold(c.name); k != "" {
			if byCardName[k] == nil {
				byCardName[k] = map[int64]bool{}
			}
			byCardName[k][c.person] = true
		}
	}
	byName := map[string][]int64{}
	for id, p := range n.persons {
		if k := geo.Fold(p.Name); k != "" {
			byName[k] = append(byName[k], id)
		}
	}
	// resolve finds the one person a relation names, or 0.
	resolve := func(value string) int64 {
		k := geo.Fold(value)
		if k == "" {
			return 0
		}
		if ids := byCardName[k]; len(ids) > 0 {
			// Several cards of one person count once; the user's cards count as the user.
			var only int64
			self := false
			for id := range ids {
				if n.isSelf[id] {
					self = true
					continue
				}
				if only != 0 && only != id {
					return 0
				}
				only = id
			}
			if self && only != 0 {
				return 0
			}
			if self {
				return -1
			}
			return only
		}
		if ids := byName[k]; len(ids) == 1 {
			return ids[0]
		}
		return 0
	}
	cardOwner := func(person int64, name string) string {
		if n.isSelf[person] {
			return "your contact card"
		}
		if p := n.persons[person]; p != nil && p.Name != "" {
			name = p.Name
		}
		return name + "'s contact card"
	}
	for _, c := range cards {
		for _, r := range c.relations {
			target := resolve(r.Value)
			if target == 0 || target == c.person {
				continue
			}
			label := strings.TrimSpace(r.Label)
			if label == "" {
				label = "Family"
			}
			ev := label + " on " + cardOwner(c.person, c.name)
			switch {
			case n.isSelf[c.person] && target > 0:
				n.linkMe(target, EdgeFamily, familyWeight, familyWeight, ev)
			case target == -1:
				n.linkMe(c.person, EdgeFamily, familyWeight, familyWeight, ev)
			case !n.isSelf[c.person]:
				link(c.person, target, EdgeFamily, familyWeight, familyWeight, ev)
			}
		}
	}
	if err = g.linkHouseholds(ctx, n, ps, link); err != nil {
		return err
	}
	return g.linkLabels(ctx, n, ps, link)
}

// linkLabels links people whose contact cards share a label the user made, on at most 50 people.
func (g *Graph) linkLabels(ctx context.Context, n *network, ps *people, link func(x, y int64, kind string, w, max float64, ev string)) error {
	claims, err := g.activeClaims(ctx, []string{PredLabelled}, nil)
	if err != nil {
		return err
	}
	byLabel := map[string]map[int64]bool{}
	display := map[string]string{}
	for _, c := range claims {
		l := strings.TrimSpace(c.str("label"))
		key := geo.Fold(l)
		p := ps.byAnchor[c.subject]
		if key == "" || p == nil || n.persons[p.ID] == nil {
			continue
		}
		if byLabel[key] == nil {
			byLabel[key] = map[int64]bool{}
			display[key] = l
		}
		byLabel[key][p.ID] = true
	}
	for key, members := range byLabel {
		if len(members) < 2 || len(members) > maxGroupSize {
			continue
		}
		ids := make([]int64, 0, len(members))
		for id := range members {
			ids = append(ids, id)
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		for i := range ids {
			for j := i + 1; j < len(ids); j++ {
				link(ids[i], ids[j], EdgeLabel, 1, 1.5, display[key])
			}
		}
	}
	return nil
}

// linkHouseholds links people whose contact cards carry the same street address.
func (g *Graph) linkHouseholds(ctx context.Context, n *network, ps *people, link func(x, y int64, kind string, w, max float64, ev string)) error {
	claims, err := g.activeClaims(ctx, []string{PredLivesAt}, nil)
	if err != nil {
		return err
	}
	selfAnchors, err := g.selfAnchors(ctx)
	if err != nil {
		return err
	}
	type household struct {
		display string
		members map[int64]bool
		me      bool
	}
	homes := map[string]*household{}
	for _, c := range claims {
		if geocodeQuery(c) == "" {
			continue // a city alone is not a household
		}
		key := NormalizeAddress(c.str("formatted"))
		h := homes[key]
		if h == nil {
			h = &household{display: firstAddressLine(c.str("formatted")), members: map[int64]bool{}}
			homes[key] = h
		}
		if selfAnchors[c.subject] {
			h.me = true
		} else if p := ps.byAnchor[c.subject]; p != nil && n.persons[p.ID] != nil {
			h.members[p.ID] = true
		}
	}
	for _, h := range homes {
		count := len(h.members)
		if h.me {
			count++
		}
		if count < 2 || count > maxHousehold {
			continue
		}
		ids := make([]int64, 0, len(h.members))
		for id := range h.members {
			ids = append(ids, id)
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		ev := "Same address on their contact cards: " + h.display
		for i := range ids {
			if h.me {
				n.linkMe(ids[i], EdgeHousehold, householdWeight, householdWeight, ev)
			}
			for j := i + 1; j < len(ids); j++ {
				link(ids[i], ids[j], EdgeHousehold, householdWeight, householdWeight, ev)
			}
		}
	}
	return nil
}

// selfAnchors are the user's own identities, "<network>/<native_id>".
func (g *Graph) selfAnchors(ctx context.Context) (map[string]bool, error) {
	rows, err := g.main.QueryContext(ctx, `SELECT i.network, i.native_id FROM most_identity i
		JOIN most_person_identity pi ON pi.identity_id = i.id JOIN most_person p ON p.id = pi.person_id
		WHERE p.is_self = 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var network, native string
		if err = rows.Scan(&network, &native); err != nil {
			return nil, err
		}
		out[network+"/"+native] = true
	}
	return out, rows.Err()
}

// firstAddressLine is the first line or comma-separated part of an address, as written.
func firstAddressLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, ",\n\r;"); i > 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}
