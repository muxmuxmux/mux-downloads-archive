package api

import (
	"errors"

	"most/core/graph"
	"most/core/store"
)

type manualConnectionParams struct {
	ProfileID string `json:"profile_id"`
	PersonID  int64  `json:"person_id"`
	OtherID   int64  `json:"other_id"`
	ID        int64  `json:"id"`
	Label     string `json:"label"`
}

func (c *Core) graphConnectionScope(profileID string) (newChatScope, error) {
	if profileID != store.EverythingProfile && profileID != store.GlobalProfile {
		profile, err := c.reads.GetProfile(c.ctx, profileID)
		if err != nil {
			return newChatScope{}, err
		}
		if profile == nil {
			return newChatScope{}, errors.New("this profile is unavailable")
		}
	}
	return c.newChatSelectionScope(profileID)
}

func (c *Core) graphConnectionVisible(scope newChatScope, ids []int64) (func(int64) bool, error) {
	var check []int64
	for _, id := range ids {
		if !scope.person(id) {
			check = append(check, id)
		}
	}
	if len(check) == 0 {
		return scope.person, nil
	}
	summaries, err := c.peopleReads.Summaries(c.ctx, check)
	if err != nil {
		return nil, err
	}
	return func(id int64) bool {
		if scope.person(id) {
			return true
		}
		p := summaries[id]
		return p != nil && !p.IsSelf && visibleDirectPerson(p, scope.people, scope.accounts)
	}, nil
}

func (c *Core) setGraphConnection(p manualConnectionParams, remove bool) error {
	scope, err := c.graphConnectionScope(p.ProfileID)
	if err != nil {
		return err
	}
	inScope, err := c.graphConnectionVisible(scope, []int64{p.PersonID, p.OtherID})
	if err != nil {
		return err
	}
	if !inScope(p.PersonID) || !inScope(p.OtherID) {
		return errors.New("this connection is unavailable in the active profile")
	}
	if err = c.graph.SetManualConnection(c.ctx, p.ProfileID, p.PersonID, p.OtherID, p.ID, p.Label, remove); err != nil {
		return err
	}
	c.graphChanged()
	return nil
}

func (c *Core) graphProfileConnections(profileID string, personID int64, limit int) ([]graph.Connection, error) {
	out := []graph.Connection{}
	if !c.graph.On() {
		return out, nil
	}
	scope, err := c.graphConnectionScope(profileID)
	if err != nil {
		return nil, err
	}
	inferred, err := c.graph.Connections(c.ctx, personID, -1)
	if err != nil {
		return nil, err
	}
	manual, err := c.graph.ManualConnections(c.ctx, profileID)
	if err != nil {
		return nil, err
	}
	ids := []int64{personID}
	for _, link := range inferred {
		ids = append(ids, link.Person.ID)
	}
	type connected struct {
		person *graph.Person
		graph.ManualRelationship
	}
	var manualNeighbors []connected
	for _, link := range manual {
		var other *graph.Person
		if link.A.ID == personID {
			other = link.B
		} else if link.B.ID == personID {
			other = link.A
		}
		if other != nil {
			ids = append(ids, other.ID)
			manualNeighbors = append(manualNeighbors, connected{person: other, ManualRelationship: link.ManualRelationship})
		}
	}
	inScope, err := c.graphConnectionVisible(scope, ids)
	if err != nil || !inScope(personID) {
		return out, err
	}

	byPerson := make(map[int64]graph.Connection, len(inferred))
	for _, link := range inferred {
		if inScope(link.Person.ID) {
			byPerson[link.Person.ID] = link
		}
	}
	var manualOrder []int64
	for _, link := range manualNeighbors {
		id := link.person.ID
		if !inScope(id) {
			continue
		}
		row := byPerson[id]
		if len(row.Manual) == 0 {
			manualOrder = append(manualOrder, id)
		}
		if row.Person.ID == 0 {
			row = graph.Connection{Person: *link.person, Weight: 1, Line: link.Label, Kinds: []graph.EdgeKind{}}
		}
		row.Manual = append(row.Manual, link.ManualRelationship)
		row.Why = append(row.Why, graph.Evidence{Source: graph.SourceManualConnection, Label: link.Label})
		byPerson[id] = row
	}
	for _, id := range manualOrder {
		out = append(out, byPerson[id])
		delete(byPerson, id)
	}
	if limit == 0 {
		limit = 12
	}
	for _, link := range inferred {
		if limit > 0 && len(out) >= limit {
			break
		}
		if row, ok := byPerson[link.Person.ID]; ok {
			out = append(out, row)
		}
	}
	return out, nil
}

// graphNetworkManual joins only this profile's verified relationships to the display graph.
func (c *Core) graphNetworkManual(base *graph.NetworkResult, profileID string, limit int) (*graph.NetworkResult, error) {
	edges, err := c.graph.ManualConnections(c.ctx, profileID)
	if err != nil {
		return nil, err
	}
	if len(edges) == 0 {
		return base, nil
	}
	scope, err := c.graphConnectionScope(profileID)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for _, edge := range edges {
		ids = append(ids, edge.A.ID, edge.B.ID)
	}
	inScope, err := c.graphConnectionVisible(scope, ids)
	if err != nil {
		return nil, err
	}
	allowed := edges[:0]
	for _, edge := range edges {
		if inScope(edge.A.ID) && inScope(edge.B.ID) {
			allowed = append(allowed, edge)
		}
	}
	return c.graph.WithManualConnections(c.ctx, base, allowed, limit)
}
