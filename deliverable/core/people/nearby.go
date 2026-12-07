package people

import (
	"context"
	"errors"
	"slices"
)

// IsNearbyNetwork identifies endpoints whose chat activity does not establish contact trust.
func IsNearbyNetwork(network string) bool {
	switch network {
	case "localsend", "kdeconnect", "bitchat", "bonjour":
		return true
	}
	return false
}

type nearbyProfileKey struct{}

func WithNearbyProfile(ctx context.Context, profileID string) context.Context {
	return context.WithValue(ctx, nearbyProfileKey{}, profileID)
}

func (e *Engine) nearbyAlias(ctx context.Context, id int64, ref Ref) (string, bool, error) {
	if e.NearbyAlias == nil {
		return "", false, nil
	}
	profileID, _ := ctx.Value(nearbyProfileKey{}).(string)
	return e.NearbyAlias(ctx, id, ref, profileID)
}

func hasNearbyProfile(ctx context.Context) bool {
	_, ok := ctx.Value(nearbyProfileKey{}).(string)
	return ok
}

// NearbyContact projects only eligible nearby identities, without editing conversation participants
// or user-created links.
func (e *Engine) NearbyContact(ctx context.Context, p *PersonSummary) (*PersonSummary, error) {
	if p == nil {
		return nil, nil
	}
	filtered := *p
	filtered.Identities, filtered.Networks = nil, nil
	changed := false
	for _, id := range p.Identities {
		if IsNearbyNetwork(id.Network) {
			alias, trusted, err := e.nearbyAlias(ctx, id.ID, Ref{Network: id.Network, NativeID: id.NativeID})
			if err != nil {
				return nil, err
			}
			if !trusted {
				changed = true
				continue
			}
			if alias != id.DisplayName {
				changed = true
				if p.DisplayName == id.DisplayName {
					filtered.DisplayName = alias
				}
				copyID := *id
				copyID.DisplayName = alias
				id = &copyID
			}
		}
		filtered.Identities = append(filtered.Identities, id)
		if !containsString(filtered.Networks, id.Network) {
			filtered.Networks = append(filtered.Networks, id.Network)
		}
	}
	if !changed {
		return p, nil
	}
	if len(filtered.Identities) == 0 {
		return nil, nil
	}
	for _, id := range p.Identities {
		if IsNearbyNetwork(id.Network) && id.DisplayName == filtered.DisplayName {
			filtered.DisplayName = filtered.Identities[0].DisplayName
			filtered.Avatar = filtered.Identities[0].Avatar
			break
		}
	}
	return &filtered, nil
}

// CheckNearbyMerge rejects stale candidate actions while leaving explicit identity management alone.
func (e *Engine) CheckNearbyMerge(ctx context.Context, personIDs, identityIDs []int64) error {
	if len(personIDs) > 0 {
		summaries, err := e.loadSummaries(ctx, personIDs)
		if err != nil {
			return err
		}
		for _, summary := range summaries {
			contact, err := e.NearbyContact(ctx, summary)
			if err != nil {
				return err
			}
			if contact == nil {
				return errors.New("a nearby peer is no longer an eligible contact")
			}
		}
	}
	for _, id := range identityIDs {
		identity, err := e.s.GetIdentity(ctx, id)
		if err != nil {
			return err
		}
		if identity != nil && IsNearbyNetwork(identity.Network) {
			_, trusted, err := e.nearbyAlias(ctx, id, Ref{Network: identity.Network, NativeID: identity.NativeID})
			if err != nil {
				return err
			}
			if !trusted {
				return errors.New("a nearby peer is no longer an eligible contact")
			}
		}
	}
	return nil
}

// CheckNearbyCluster rechecks the suggestion when a chosen member contains a nearby identity.
// Others may still be accepted from a dismissed card or a card left over after a partial merge.
func (e *Engine) CheckNearbyCluster(ctx context.Context, chosen []int64, excluded map[int64]bool) error {
	if len(chosen) < 2 {
		return nil
	}
	summaries, err := e.loadSummaries(ctx, chosen)
	if err != nil {
		return err
	}
	hasNearby := false
	for _, summary := range summaries {
		for _, id := range summary.Identities {
			hasNearby = hasNearby || IsNearbyNetwork(id.Network)
		}
	}
	if !hasNearby {
		return nil
	}
	suggestions, err := e.viewSuggestions(ctx, excluded)
	if err != nil {
		return err
	}
	for _, cluster := range clusterSuggestions(suggestions) {
		if !slices.ContainsFunc(chosen, func(id int64) bool { return !slices.Contains(cluster.PersonIDs, id) }) {
			return nil
		}
	}
	return errors.New("the nearby contact suggestion has changed")
}
