package graph

import (
	"context"
	"sort"
	"strings"
)

// Reads of the main store. Graph only reads most.db; it never writes there.

// Person is a person of the main store as Graph shows it.
type Person struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Avatar   string `json:"avatar,omitempty"`
	Archived bool   `json:"archived,omitempty"`
	self     bool
	tier     string
	// anchors are the person's identities, "<network>/<native_id>", sorted.
	anchors []string
}

// shown reports whether Today may show the person (graph.md "Today"). A directory person counts
// when it is a name the user gave in Google Photos (google-photos.md "Every Google Photos name is a
// person").
func (p *Person) shown(hidden map[string]bool) bool {
	return p != nil && !p.self && (p.tier != "directory" || p.fromPhotos()) && !p.hidden(hidden)
}

// fromPhotos reports whether one of the person's identities is a Google Photos name.
func (p *Person) fromPhotos() bool {
	for _, a := range p.anchors {
		if strings.HasPrefix(a, "gphotos/") {
			return true
		}
	}
	return false
}

// hidden reports whether any of the person's identities is hidden from Graph.
func (p *Person) hidden(hidden map[string]bool) bool {
	for _, a := range p.anchors {
		if hidden[a] {
			return true
		}
	}
	return false
}

// anchor is the person's first identity, the stable name Graph stores a person-level state under.
func (p *Person) anchor() string {
	if len(p.anchors) == 0 {
		return ""
	}
	return p.anchors[0]
}

// people is a lookup over the main store's persons.
type people struct {
	byID     map[int64]*Person
	byAnchor map[string]*Person
	// cardName is each identity's display name, for "Phone contact card 'Nadja'".
	name map[string]string
}

// loadPeople reads persons and their identities. Only identities of the given networks, plus every
// identity of those persons, are loaded when networks is set; otherwise every person.
func (g *Graph) loadPeople(ctx context.Context, personIDs []int64, networks []string) (*people, error) {
	ps := &people{byID: map[int64]*Person{}, byAnchor: map[string]*Person{}, name: map[string]string{}}
	q := `SELECT p.id, p.display_name, p.avatar, p.is_self, p.tier, i.network, i.native_id, i.display_name
		FROM most_person p JOIN most_person_identity pi ON pi.person_id = p.id JOIN most_identity i ON i.id = pi.identity_id`
	var args []any
	var where []string
	if len(networks) > 0 {
		where = append(where, `p.id IN (SELECT pi2.person_id FROM most_person_identity pi2 JOIN most_identity i2 ON i2.id = pi2.identity_id
			WHERE i2.network IN (`+placeholders(len(networks))+`))`)
		for _, n := range networks {
			args = append(args, n)
		}
	}
	if personIDs != nil {
		if len(personIDs) == 0 {
			return ps, nil
		}
		where = append(where, `p.id IN (`+placeholders(len(personIDs))+`)`)
		for _, id := range personIDs {
			args = append(args, id)
		}
	}
	if len(where) > 0 {
		q += ` WHERE ` + strings.Join(where, " AND ")
	}
	rows, err := g.main.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var name, avatar, tier, network, native, idName string
		var self bool
		if err = rows.Scan(&id, &name, &avatar, &self, &tier, &network, &native, &idName); err != nil {
			return nil, err
		}
		p := ps.byID[id]
		if p == nil {
			p = &Person{ID: id, Name: name, Avatar: avatar, self: self, tier: tier}
			ps.byID[id] = p
		}
		a := network + "/" + native
		p.anchors = append(p.anchors, a)
		ps.byAnchor[a] = p
		ps.name[a] = idName
	}
	for _, p := range ps.byID {
		sort.Strings(p.anchors)
	}
	return ps, rows.Err()
}

func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.Repeat("?,", n-1) + "?"
}
