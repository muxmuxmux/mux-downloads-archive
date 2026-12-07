package graph

import (
	"context"
	"slices"
)

// WithDirectoryPeople adds only previously absent, eligible directory nodes to the unlinked view.
// The source scope was selected by the account evidence reader. The cached network is never changed.
func (g *Graph) WithDirectoryPeople(ctx context.Context, base *NetworkResult, candidates []int64) (*NetworkResult, []int64, error) {
	if len(candidates) == 0 {
		return base, nil, nil
	}
	known := make(map[int64]bool, len(base.Nodes))
	for _, node := range base.Nodes {
		known[node.Person.ID] = true
	}
	excluded := g.DiscoveryHidden(ctx)
	var ids []int64
	for _, id := range candidates {
		if !known[id] && !excluded[id] {
			ids = append(ids, id)
			known[id] = true
		}
	}
	if len(ids) == 0 {
		return base, nil, nil
	}
	hidden, err := g.hiddenAnchors(ctx)
	if err != nil {
		return nil, nil, err
	}
	keeps, err := g.keeps(ctx)
	if err != nil {
		return nil, nil, err
	}
	var nodes []NetworkNode
	var added []int64
	for chunk := range slices.Chunk(ids, 500) {
		people, err := g.loadPeople(ctx, chunk, nil)
		if err != nil {
			return nil, nil, err
		}
		for _, id := range chunk {
			p := people.byID[id]
			if p == nil || p.self || p.tier != "directory" || p.hidden(hidden) {
				continue
			}
			node := networkNodeOf(p, UnlinkedCircle, 0)
			keep := keepOf(p, keeps)
			node.Starred, node.CadenceDays = keep.Starred, keep.CadenceDays
			nodes = append(nodes, node)
			added = append(added, id)
		}
	}
	if len(added) == 0 {
		return base, nil, nil
	}
	out := *base
	out.Nodes = append(slices.Clone(base.Nodes), nodes...)
	out.Circles = slices.Clone(base.Circles)
	index := slices.IndexFunc(out.Circles, func(c NetworkCircle) bool { return c.ID == UnlinkedCircle })
	if index < 0 {
		out.Circles = append(out.Circles, NetworkCircle{ID: UnlinkedCircle, Name: "No links", Count: len(added)})
	} else {
		out.Circles[index].Count += len(added)
	}
	sortNetworkCircles(out.Circles)
	out.Total += len(added)
	return &out, added, nil
}
