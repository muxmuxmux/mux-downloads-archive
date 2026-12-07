package api

import (
	"context"
	"maps"
	"slices"
	"strings"

	"most/core/graph"
	"most/core/people"
	"most/core/sources/gphotos"
	"most/core/store"
)

type compareScope struct {
	newChatScope
	known        map[int64]bool
	photoPeople  map[int64]bool
	photoChoices map[string]store.PhotoPref
}

func (c *Core) newCompareScope(ctx context.Context, profile string) (compareScope, error) {
	scope, err := c.newChatSelectionScope(profile)
	if err != nil {
		return compareScope{}, err
	}
	graphOn := c.graph != nil && c.graph.On()
	known, err := c.reads.GraphKnownPeople(ctx, profile, graphOn && c.graph.SourceOn(ctx, graph.SourceGitHub))
	if err != nil {
		return compareScope{}, err
	}
	names, err := c.hubPhotoNames(profile, nil)
	if err != nil {
		return compareScope{}, err
	}
	photoPeople := map[int64]bool{}
	for _, name := range names {
		known[name.PersonID] = true
		photoPeople[name.PersonID] = true
	}
	if c.graph != nil && c.graph.State() != graph.StateOff {
		excluded, err := c.graph.DiscoveryExclusions(ctx)
		if err != nil {
			return compareScope{}, err
		}
		for id := range excluded {
			delete(known, id)
		}
		hidden, err := c.graph.HiddenPeople(ctx)
		if err != nil {
			return compareScope{}, err
		}
		for _, person := range hidden {
			delete(known, person.PersonID)
		}
	} else {
		excluded, err := c.reads.DiscoveryCandidates(ctx, c.now())
		if err != nil {
			return compareScope{}, err
		}
		for id := range excluded {
			delete(known, id)
		}
	}
	choices, err := c.reads.PhotoChoices(ctx)
	return compareScope{scope, known, photoPeople, choices}, err
}

func (c *Core) checkCompareScope(ctx context.Context, profile string, scope compareScope) error {
	current, err := c.newChatSelectionScope(profile)
	if err != nil {
		return err
	}
	if !maps.Equal(scope.accounts, current.accounts) || !maps.Equal(scope.conversations, current.conversations) {
		return errCompareProfile
	}
	if len(scope.photoPeople) > 0 {
		account, err := c.reads.GetAccount(ctx, gphotos.AccountID)
		if err != nil {
			return err
		}
		if account == nil || account.Network != gphotos.Network || account.State == "LOGGED_OUT" {
			return errCompareProfile
		}
	}
	return c.checkCompareProfile(ctx, profile)
}

func (scope compareScope) identities(summary *people.PersonSummary) []*people.IdentityInfo {
	if summary == nil || summary.IsSelf || !scope.known[summary.ID] {
		return nil
	}
	identities := contactIdentitiesInAccounts(summary.Identities, scope.accounts, scope.all)
	return slices.DeleteFunc(identities, func(id *people.IdentityInfo) bool {
		return id.Network == gphotos.Network &&
			(!scope.photoPeople[summary.ID] || strings.TrimSpace(id.DisplayName) == "" || strings.HasPrefix(id.NativeID, "unnamed/"))
	})
}

// A globally cached identity header cannot say which account supplied a value.
func (scope compareScope) sharedIdentity(id *people.IdentityInfo) bool {
	return !scope.all && !people.IsContactNetwork(id.Network) &&
		slices.ContainsFunc(id.Sources, func(src *store.IdentitySource) bool {
			return !scope.account(strings.TrimPrefix(src.AccountID, "file-import/"))
		})
}

func (scope compareScope) safeIdentities(identities []*people.IdentityInfo) []*people.IdentityInfo {
	return slices.DeleteFunc(slices.Clone(identities), scope.sharedIdentity)
}

func (c *Core) compareSavedName(summary *people.PersonSummary, safe []*people.IdentityInfo) string {
	choice := c.people.SavedNameChoice(summary.ID)
	if choice.Custom != "" && len(safe) == len(summary.Identities) {
		return choice.Custom
	}
	for _, identity := range safe {
		if identity.ID == choice.IdentityID {
			return identity.DisplayName
		}
	}
	return ""
}

func (c *Core) compareHeader(scope compareScope, summary *people.PersonSummary, identities, safe []*people.IdentityInfo, label string) comparePerson {
	person := comparePerson{ID: summary.ID, Name: label}
	for _, identity := range identities {
		if !slices.Contains(person.Networks, identity.Network) {
			person.Networks = append(person.Networks, identity.Network)
		}
	}
	if c.blobs != nil {
		person.Photo = people.ScopedAvatar(safe, scope.photoChoices, c.blobs.HasLocalAvatar)
	}
	return person
}

type compareCandidateParams struct {
	ProfileID  string  `json:"profile_id"`
	Query      string  `json:"query"`
	IncludeIDs []int64 `json:"include_ids"`
}

const compareCandidateLimit = 60

func (c *Core) compareCandidates(ctx context.Context, p compareCandidateParams) ([]comparePerson, error) {
	if err := c.checkCompareProfile(ctx, p.ProfileID); err != nil {
		return nil, err
	}
	scope, err := c.newCompareScope(ctx, p.ProfileID)
	if err != nil {
		return nil, err
	}
	out := []comparePerson{}
	type candidate struct {
		summary          *people.PersonSummary
		label            string
		identities, safe []*people.IdentityInfo
		match            people.NameMatch
	}
	var found []candidate
	query := people.Fold(p.Query)
	terms := strings.Fields(query)
	requested := make([]int64, 0, min(len(p.IncludeIDs), compareCandidateLimit))
	for _, id := range p.IncludeIDs[:min(len(p.IncludeIDs), compareCandidateLimit)] {
		if id > 0 && !slices.Contains(requested, id) {
			requested = append(requested, id)
		}
	}
	ids := requested
	if len(p.IncludeIDs) == 0 {
		ids = slices.Sorted(maps.Keys(scope.known))
	}
	for ids := range slices.Chunk(ids, 256) {
		summaries, err := c.peopleReads.Summaries(ctx, ids)
		if err != nil {
			return nil, err
		}
		var sharedIDs []int64
		scoped := map[int64][]*people.IdentityInfo{}
		for _, id := range ids {
			projected, err := c.peopleReads.NearbyContact(nearbyProfile(ctx, p.ProfileID), summaries[id])
			if err != nil {
				return nil, err
			}
			summaries[id] = projected
			scoped[id] = scope.identities(projected)
			for _, identity := range scoped[id] {
				if scope.sharedIdentity(identity) {
					sharedIDs = append(sharedIDs, identity.ID)
				}
			}
		}
		providerNames, err := c.reads.ScopedContactNames(ctx, sharedIDs, scope.accounts)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			identities := scoped[id]
			if len(identities) == 0 {
				continue
			}
			summary := summaries[id]
			safe := scope.safeIdentities(identities)
			label := c.compareSavedName(summary, safe)
			var names []string
			if len(safe) == len(summary.Identities) {
				label = summary.DisplayName
			}
			names = append(names, label)
			for _, identity := range identities {
				names = append(names, providerNames[identity.ID]...)
			}
			for _, identity := range safe {
				names = append(names, identity.DisplayName)
			}
			if label == "" {
				for _, name := range names {
					if name != "" {
						label = name
						break
					}
				}
			}
			match := people.NameNoMatch
			if query != "" && len(requested) == 0 {
				for _, name := range names {
					folded := people.Fold(name)
					match = max(match, people.MatchFoldedName(folded, query), compareLiteralMatch(folded, query, terms))
					if match == people.NameExact {
						break
					}
				}
				for _, identity := range safe {
					if match == people.NameExact {
						break
					}
					for _, value := range slices.Concat([]string{identity.Username}, identity.Emails, identity.Phones) {
						match = max(match, compareLiteralMatch(people.Fold(value), query, terms))
					}
				}
			}
			if query == "" || len(requested) > 0 || match != people.NameNoMatch {
				found = append(found, candidate{summary, label, identities, safe, match})
			}
		}
	}
	slices.SortFunc(found, func(a, b candidate) int {
		ai, bi := slices.Index(requested, a.summary.ID), slices.Index(requested, b.summary.ID)
		if ai < 0 {
			ai = len(requested)
		}
		if bi < 0 {
			bi = len(requested)
		}
		if ai != bi {
			return ai - bi
		}
		if a.match != b.match {
			return int(b.match) - int(a.match)
		}
		if cmp := strings.Compare(strings.ToLower(a.label), strings.ToLower(b.label)); cmp != 0 {
			return cmp
		}
		return compareID(a.summary.ID, b.summary.ID)
	})
	for _, match := range found[:min(len(found), compareCandidateLimit)] {
		label := match.label
		if label == "" {
			label = "Unnamed contact"
		}
		out = append(out, c.compareHeader(scope, match.summary, match.identities, match.safe, label))
	}
	if err := c.checkCompareScope(ctx, p.ProfileID, scope); err != nil {
		return nil, err
	}
	return out, nil
}

func compareLiteralMatch(value, query string, terms []string) people.NameMatch {
	switch {
	case value == query:
		return people.NameExact
	case strings.HasPrefix(value, query):
		return people.NamePrefix
	case !slices.ContainsFunc(terms, func(word string) bool { return !strings.Contains(value, word) }):
		return people.NameSubstring
	default:
		return people.NameNoMatch
	}
}
