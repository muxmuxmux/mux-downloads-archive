package api

import (
	"context"

	"most/core/graph"
	"most/core/knowledge"
)

func (c *Core) graphUnlinkedDirectory(ctx context.Context, reader knowledge.DirectoryReader, base *graph.NetworkResult, profileID string) (*graph.NetworkResult, map[string][]int64, error) {
	query := knowledge.DirectoryQuery{ProfileID: profileID}
	if !c.graph.SourceOn(ctx, graph.SourceGitHub) {
		query.ExcludedNetworks = []string{"github"}
	}
	people, err := reader.DirectoryPeople(ctx, query)
	if err != nil {
		return nil, nil, err
	}
	ids := make([]int64, 0, len(people))
	owners := make(map[int64][]string, len(people))
	for _, person := range people {
		ids = append(ids, person.PersonID)
		owners[person.PersonID] = person.AccountIDs
	}
	result, added, err := c.graph.WithDirectoryPeople(ctx, base, ids)
	if err != nil {
		return nil, nil, err
	}
	addedOwners := make(map[string][]int64)
	for _, id := range added {
		for _, account := range owners[id] {
			addedOwners[account] = append(addedOwners[account], id)
		}
	}
	return result, addedOwners, nil
}
