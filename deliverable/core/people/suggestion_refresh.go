package people

import (
	"context"
	"slices"
	"sort"

	"most/core/store"
)

// RefreshSuggestions rebuilds the in-memory proposals from committed people and native
// conversation groups. It shares the engine lock with classification and manual decisions.
func (e *Engine) RefreshSuggestions(ctx context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	settings, err := e.s.SuggestionSettings(ctx)
	if err != nil {
		return err
	}
	snap, err := e.loadSuggestionInputs(ctx)
	if err != nil {
		return err
	}
	snap.marketplaceOnly, err = e.loadMarketplaceOnly(ctx)
	if err != nil {
		return err
	}
	plans, err := e.committedSuggestionPeople(ctx, snap)
	if err != nil {
		return err
	}
	all, eligible, err := e.loadGroupConversations(ctx)
	if err != nil {
		return err
	}
	membership, err := pairsQuery(ctx, e.s.DB, `SELECT conversation_id, identity_id FROM most_conversation_identity`)
	if err != nil {
		return err
	}

	personOf, selfPeople := map[int64]int64{}, map[int64]bool{}
	for _, p := range plans {
		selfPeople[p.id] = p.self
		for _, index := range p.members {
			personOf[snap.idents[index].ID] = p.id
		}
	}
	anchors := map[int64]int64{}
	for _, conv := range all {
		anchors[conv.id] = conv.curGroup
	}
	_, apart, dismissed := mergedGroups(snap.ops)
	var excluded map[int64]bool
	if e.DiscoveryExcluded != nil {
		excluded = e.DiscoveryExcluded(ctx)
	}
	decisions := group(snap.members, snap.ops)
	e.suggestions = e.suggest(ctx, snap, decisions, plans, excluded, settings.PeopleMode == store.PeopleSuggestionsStrict)
	e.groupSuggestions = possibleGroupSuggestions(all, eligible, membership, personOf, selfPeople, anchors, apart, dismissed)
	return nil
}

func (e *Engine) committedSuggestionPeople(ctx context.Context, snap *snapshot) ([]*personPlan, error) {
	rows, err := e.s.DB.QueryContext(ctx, `
		SELECT p.id, p.display_name, p.is_self, pi.identity_id
		FROM most_person p JOIN most_person_identity pi ON pi.person_id = p.id
		ORDER BY p.id, pi.identity_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var plans []*personPlan
	var current *personPlan
	for rows.Next() {
		var personID, identityID int64
		var name string
		var self bool
		if err := rows.Scan(&personID, &name, &self, &identityID); err != nil {
			return nil, err
		}
		index, known := snap.byID[identityID]
		if !known {
			continue
		}
		if current == nil || current.id != personID {
			current = &personPlan{id: personID, name: name, self: self}
			plans = append(plans, current)
		}
		current.members = append(current.members, index)
		current.self = current.self || snap.members[index].Self
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, p := range plans {
		slices.Sort(p.members)
		p.tier = planTier(snap, p.members)
	}
	sort.Slice(plans, func(i, j int) bool { return plans[i].members[0] < plans[j].members[0] })
	return plans, nil
}

// viewSuggestions applies the requesting profile to nearby evidence without changing the global
// cache used to notify listeners. Recheck current trust even before the dirty pass runs.
func (e *Engine) viewSuggestions(ctx context.Context, excluded ...map[int64]bool) ([]*Suggestion, error) {
	if !hasNearbyProfile(ctx) {
		return e.Suggestions(excluded...), nil
	}
	settings, err := e.s.SuggestionSettings(ctx)
	if err != nil {
		return nil, err
	}
	snap, err := e.loadSuggestionInputs(ctx)
	if err != nil {
		return nil, err
	}
	snap.marketplaceOnly, err = e.loadMarketplaceOnly(ctx)
	if err != nil {
		return nil, err
	}
	plans, err := e.committedSuggestionPeople(ctx, snap)
	if err != nil {
		return nil, err
	}
	var hidden map[int64]bool
	if len(excluded) > 0 {
		hidden = excluded[0]
	}
	return e.suggest(ctx, snap, group(snap.members, snap.ops), plans, hidden, settings.PeopleMode == store.PeopleSuggestionsStrict), nil
}
