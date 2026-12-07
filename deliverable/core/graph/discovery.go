package graph

import (
	"context"

	"most/core/store"
)

// DiscoveryHidden applies the shared automatic discovery rule. An unavailable source or an
// unreadable decision leaves the people visible. It is separate from the user's Graph hide log.
func (g *Graph) DiscoveryHidden(ctx context.Context) map[int64]bool {
	hidden, _ := g.DiscoveryExclusions(ctx)
	return hidden
}

// DiscoveryExclusions returns the discovery rule with its errors. A scoped
// comparison fails closed when it cannot establish everyone's visibility.
func (g *Graph) DiscoveryExclusions(ctx context.Context) (map[int64]bool, error) {
	candidates, err := store.New(g.main).DiscoveryCandidates(ctx, g.now())
	if err != nil || len(candidates) == 0 {
		return nil, err
	}
	keeps, err := g.keeps(ctx)
	if err != nil {
		return nil, err
	}
	hidden := make(map[int64]bool, len(candidates))
	for id, anchors := range candidates {
		starred := false
		for _, anchor := range anchors {
			starred = starred || keeps[anchor].Starred
		}
		if !starred {
			hidden[id] = true
		}
	}
	return hidden, nil
}

// discoveryView leaves the source network available to explicit search and makes the filtered
// adjacency and edges agree before ranking, limiting and finding circles on the Graph page.
func (n *network) discoveryView(hidden map[int64]bool) *network {
	if len(hidden) == 0 {
		return n
	}
	view := *n
	view.persons = make(map[int64]*Person, len(n.persons))
	view.edges = make(map[pair]*edge, len(n.edges))
	view.adj = make(map[int64][]*edge, len(n.adj))
	for id, p := range n.persons {
		if !hidden[id] {
			view.persons[id] = p
		}
	}
	for key, e := range n.edges {
		if hidden[e.a] || hidden[e.b] {
			continue
		}
		view.edges[key] = e
	}
	for id, edges := range n.adj {
		if !hidden[id] {
			for _, e := range edges {
				if !hidden[e.a] && !hidden[e.b] {
					view.adj[id] = append(view.adj[id], e)
				}
			}
		}
	}
	return &view
}
