package graph

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"
)

// The terms hub search finds people by (graph.md "In search"): employers, places, group chats and
// circles, with the reason each person matches, and Keep in touch's stars and cadences for ranking.
// The index is kept in memory, rebuilt when Graph's data changes or after an hour.

// Search term kinds.
const (
	TermOrg    = "org"
	TermPlace  = "place"
	TermGroup  = "group"
	TermCircle = "circle"
)

// SearchPerson is one person a term finds, with the reason in words.
type SearchPerson struct {
	ID     int64
	Reason string
}

// SearchTerm is one name hub search can match: an employer, a city, region or country, a group
// chat's title or a circle's name.
type SearchTerm struct {
	Kind   string
	Term   string
	People []SearchPerson
}

// SearchIndex is everything hub search takes from Graph.
type SearchIndex struct {
	Terms   []SearchTerm
	Starred map[int64]bool
	Cadence map[int64]bool
}

const searchIndexTTL = time.Hour

type searchIndexCache struct {
	mu       sync.Mutex
	idx      *SearchIndex
	at       time.Time
	gen      int64
	building bool
}

// SearchIndex returns the search terms, or nil while Graph is off. The first index is built now;
// after a change or its hour, the last one is returned while a fresh one is built in the
// background, so a search never waits for circles to be recomputed.
func (g *Graph) SearchIndex(ctx context.Context) (*SearchIndex, error) {
	if g == nil || g.State() != StateOn {
		return nil, nil
	}
	c := &g.search
	c.mu.Lock()
	gen := g.gen.Load()
	now := g.now()
	if c.idx != nil {
		idx := c.idx
		stale := c.gen != gen || now.Sub(c.at) >= searchIndexTTL || now.Before(c.at)
		if stale && !c.building {
			c.building = true
			go func() {
				fresh, err := g.buildSearchIndex(context.Background())
				c.mu.Lock()
				defer c.mu.Unlock()
				c.building = false
				// SearchIndexNow may have kept a newer index while this one was built.
				if err == nil && fresh != nil && gen >= c.gen {
					c.idx, c.at, c.gen = fresh, now, gen
				}
			}()
		}
		c.mu.Unlock()
		return idx, nil
	}
	c.mu.Unlock()
	idx, err := g.buildSearchIndex(ctx)
	if err != nil || idx == nil {
		return nil, err
	}
	c.mu.Lock()
	if c.idx == nil || gen > c.gen {
		c.idx, c.at, c.gen = idx, now, gen
	}
	c.mu.Unlock()
	return idx, nil
}

// SearchIndexNow builds a fresh index and keeps it, for tests and for callers that just changed
// Graph's data and must see it.
func (g *Graph) SearchIndexNow(ctx context.Context) (*SearchIndex, error) {
	if g == nil || g.State() != StateOn {
		return nil, nil
	}
	gen, now := g.gen.Load(), g.now()
	idx, err := g.buildSearchIndex(ctx)
	if err != nil {
		return nil, err
	}
	g.search.mu.Lock()
	g.search.idx, g.search.at, g.search.gen = idx, now, gen
	g.search.mu.Unlock()
	return idx, nil
}

// WarmSearchIndex builds the index in the background, so the first search does not wait for it.
func (g *Graph) WarmSearchIndex() {
	if g == nil || g.State() != StateOn {
		return
	}
	go func() { _, _ = g.SearchIndex(context.Background()) }()
}

func (g *Graph) buildSearchIndex(ctx context.Context) (*SearchIndex, error) {
	n, err := g.networkOf(ctx)
	if err != nil {
		return nil, err
	}
	idx := &SearchIndex{Starred: map[int64]bool{}, Cadence: map[int64]bool{}}
	terms := map[string]*SearchTerm{}
	var order []string
	add := func(kind, term string, id int64, reason string) {
		term = strings.TrimSpace(term)
		if term == "" || id == 0 {
			return
		}
		key := kind + "|" + fold(term)
		t := terms[key]
		if t == nil {
			t = &SearchTerm{Kind: kind, Term: term}
			terms[key] = t
			order = append(order, key)
		}
		for _, p := range t.People {
			if p.ID == id {
				return
			}
		}
		t.People = append(t.People, SearchPerson{ID: id, Reason: reason})
	}
	var orgs []string
	for org := range n.orgs {
		orgs = append(orgs, org)
	}
	sort.Strings(orgs)
	for _, org := range orgs {
		for _, id := range n.orgs[org] {
			add(TermOrg, org, id, "Works at "+org)
		}
	}
	if places, err := g.Places(ctx, ""); err != nil {
		return nil, err
	} else {
		for _, pl := range places.Places {
			where := pl.City
			for _, pp := range pl.People {
				add(TermPlace, pl.City, pp.Person.ID, "Lives in "+where)
				if pl.Region != "" && pl.Region != pl.City {
					add(TermPlace, pl.Region, pp.Person.ID, "Lives in "+where+", "+pl.Region)
				}
				if pl.Country != "" && pl.Country != pl.City {
					add(TermPlace, pl.Country, pp.Person.ID, "Lives in "+where+", "+pl.Country)
				}
			}
		}
	}
	for _, gr := range n.groups {
		for _, id := range gr.members {
			if n.persons[id] != nil {
				add(TermGroup, gr.title, id, "In the group '"+gr.title+"'")
			}
		}
	}
	if cs, err := g.Circles(ctx); err != nil {
		return nil, err
	} else {
		for _, c := range cs.Circles {
			// A circle named only after its first member says nothing a name search does not.
			if strings.HasSuffix(c.Name, "'s circle") {
				continue
			}
			for _, m := range c.Members {
				add(TermCircle, c.Name, m.ID, "In the circle '"+c.Name+"'")
			}
		}
	}
	for _, k := range order {
		idx.Terms = append(idx.Terms, *terms[k])
	}
	keeps, err := g.keeps(ctx)
	if err != nil {
		return nil, err
	}
	for id, p := range n.persons {
		k := keepOf(p, keeps)
		if k.Starred {
			idx.Starred[id] = true
		}
		if k.CadenceDays > 0 {
			idx.Cadence[id] = true
		}
	}
	return idx, nil
}
