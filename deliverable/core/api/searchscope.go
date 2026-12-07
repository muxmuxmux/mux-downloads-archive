package api

import (
	"strings"
	"time"

	"most/core/directory"
	"most/core/people"
	"most/core/sources/gphotos"
	"most/core/store"
)

// railActive reports whether the channel rail narrows the hub (views.md "Search and filters").
func railActive(f *store.HubFilter) bool {
	return f != nil && (len(f.Networks) > 0 || len(f.AccountIDs) > 0 || len(f.LabelIDs) > 0 || len(f.Repos) > 0 ||
		len(f.Spaces) > 0 || len(f.Kinds) > 0 || len(f.TrackingTypes) > 0 || f.HasDraft || f.MutedOnly || f.MentionsOnly || f.ArchivedOnly || f.SnoozedOnly)
}

// An empty query can browse contacts on a provider or account rail, with no narrower thread filter.
func railContactScope(f *store.HubFilter) bool {
	if f == nil || (len(f.Networks) == 0 && len(f.AccountIDs) == 0) {
		return false
	}
	other := *f
	other.Networks, other.AccountIDs = nil, nil
	return !railActive(&other)
}

// Match source provenance for an account in both the rail and the active profile. An identity
// linked to a person through another account in the same network is not proof of membership.
func (c *Core) railContactWhere(rail store.HubFilter, profileID string) (string, []any, error) {
	profile, all, err := c.reads.ProfileAccounts(c.ctx, profileID)
	if err != nil {
		return "", nil, err
	}
	accounts, err := c.reads.ListAccounts(c.ctx)
	if err != nil {
		return "", nil, err
	}
	var args []any
	for _, a := range accounts {
		if (all || profile[a.ID]) && (len(rail.Networks) == 0 || containsStr(rail.Networks, a.Network)) &&
			(len(rail.AccountIDs) == 0 || containsStr(rail.AccountIDs, a.ID)) {
			args = append(args, a.ID, store.FileImportAccountID(a.ID))
		}
	}
	if len(args) == 0 {
		return "0", nil, nil
	}
	return `p.is_self = 0 AND EXISTS (
		SELECT 1 FROM most_person_identity pi JOIN most_identity_source s ON s.identity_id = pi.identity_id
		WHERE pi.person_id = p.id AND s.origin IN ('chat','directory','card','email')
		AND s.account_id IN (` + placeholders(len(args)) + `))`, args, nil
}

func (c *Core) railContacts(rail store.HubFilter, profileID string, offset, limit int) ([]*RankedResult, int, error) {
	where, args, err := c.railContactWhere(rail, profileID)
	if err != nil {
		return nil, 0, err
	}
	query := `SELECT p.id FROM most_person p WHERE ` + where +
		` ORDER BY p.display_name COLLATE NOCASE, p.id LIMIT ? OFFSET ?`
	ctx := nearbyProfile(c.ctx, profileID)
	ordered := make([]*people.PersonSummary, 0, limit)
	next := 0
	cursor := offset
	for {
		ids, err := c.contactPageIDs(query, args, cursor, limit+1)
		if err != nil {
			return nil, 0, err
		}
		if len(ids) == 0 {
			break
		}
		summaries, err := c.peopleReads.Summaries(ctx, ids)
		if err != nil {
			return nil, 0, err
		}
		for _, id := range ids {
			person, err := c.peopleReads.NearbyContact(ctx, summaries[id])
			if err != nil {
				return nil, 0, err
			}
			if person != nil && (person == summaries[id] || contactInRail(person, rail)) {
				if len(ordered) == limit {
					next = cursor
					break
				}
				ordered = append(ordered, person)
			}
			cursor++
		}
		if next != 0 || len(ids) <= limit {
			break
		}
	}
	results := make([]*RankedResult, 0, len(ordered))
	if len(ordered) == 0 {
		return results, 0, nil
	}
	peopleRows, err := c.peopleRows(ordered)
	if err != nil {
		return nil, 0, err
	}
	scoped, err := c.railScopeOf(rail, profileID)
	if err != nil {
		return nil, 0, err
	}
	personThreads := map[int64]*store.Thread{}
	for _, thread := range scoped.threads {
		if thread.Kind == "person" && thread.PersonID != nil {
			personThreads[*thread.PersonID] = thread
		}
	}
	for _, person := range peopleRows {
		results = append(results, &RankedResult{Kind: "person", Person: person, PersonThread: personThreads[person.ID]})
	}
	return results, next, nil
}

// contactInRail checks whether the projected person still has the identity selected by the rail.
func contactInRail(person *people.PersonSummary, rail store.HubFilter) bool {
	for _, identity := range person.Identities {
		if len(rail.Networks) > 0 && !containsStr(rail.Networks, identity.Network) {
			continue
		}
		if len(rail.AccountIDs) == 0 {
			return true
		}
		for _, source := range identity.Sources {
			for _, account := range rail.AccountIDs {
				if source.AccountID == account || source.AccountID == store.FileImportAccountID(account) {
					return true
				}
			}
		}
	}
	return false
}

func (c *Core) contactPageIDs(query string, args []any, offset, limit int) ([]int64, error) {
	rows, err := c.reads.DB.QueryContext(c.ctx, query, append(args, limit, offset)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// railScope is what the rail's channel lets search see: its threads, their conversations, the
// people in them (and, for a network or account, everyone with an identity there), and the
// accounts live search may ask (nil for none).
type railScope struct {
	threads  []*store.Thread
	convs    map[int64]bool
	persons  map[int64]bool
	accounts map[string]bool
}

func (c *Core) railScopeOf(rail store.HubFilter, profileID string) (*railScope, error) {
	ctx := c.ctx
	f := store.HubFilter{Networks: rail.Networks, AccountIDs: rail.AccountIDs, LabelIDs: rail.LabelIDs, Repos: rail.Repos,
		Spaces: rail.Spaces, Kinds: rail.Kinds, HasDraft: rail.HasDraft, MutedOnly: rail.MutedOnly,
		ArchivedOnly: rail.ArchivedOnly, SnoozedOnly: rail.SnoozedOnly, TrackingTypes: rail.TrackingTypes,
		ProfileID: profileID, IncludeArchived: true, SearchTitles: true, Limit: 1 << 30}
	if err := c.fillHubMutes(&f); err != nil {
		return nil, err
	}
	threads, err := c.reads.ListThreads(ctx, f)
	if err != nil {
		return nil, err
	}
	sc := &railScope{threads: threads, convs: map[int64]bool{}, persons: map[int64]bool{}, accounts: map[string]bool{}}
	for _, t := range threads {
		for _, id := range t.ConversationIDs {
			sc.convs[id] = true
		}
		if t.PersonID != nil {
			sc.persons[*t.PersonID] = true
		}
	}
	if len(sc.convs) > 0 {
		var ids []any
		for id := range sc.convs {
			ids = append(ids, id)
		}
		// The members of the channel's group chats count as its people too.
		for start := 0; start < len(ids); start += 500 {
			chunk := ids[start:min(start+500, len(ids))]
			if err = c.collectPersons(sc.persons, `SELECT DISTINCT pi.person_id FROM most_conversation_identity ci
				JOIN most_person_identity pi ON pi.identity_id = ci.identity_id
				WHERE ci.conversation_id IN (`+placeholders(len(chunk))+`)`, chunk...); err != nil {
				return nil, err
			}
		}
	}
	if len(rail.Networks) > 0 || len(rail.AccountIDs) > 0 {
		accounts, err := c.reads.ListAccounts(ctx)
		if err != nil {
			return nil, err
		}
		for _, a := range accounts {
			if containsStr(rail.Networks, a.Network) || containsStr(rail.AccountIDs, a.ID) {
				sc.accounts[a.ID] = true
			}
		}
		if len(rail.Networks) > 0 {
			args := make([]any, len(rail.Networks))
			for i, n := range rail.Networks {
				args[i] = n
			}
			if err = c.collectPersons(sc.persons, `SELECT DISTINCT pi.person_id FROM most_person_identity pi
				JOIN most_identity i ON i.id = pi.identity_id WHERE i.network IN (`+placeholders(len(args))+`)`, args...); err != nil {
				return nil, err
			}
		}
		if len(sc.accounts) > 0 {
			args := make([]any, 0, 2*len(sc.accounts))
			for a := range sc.accounts {
				if containsStr(rail.AccountIDs, a) {
					args = append(args, a)
				}
				args = append(args, store.FileImportAccountID(a))
			}
			if err = c.collectPersons(sc.persons, `SELECT DISTINCT pi.person_id FROM most_person_identity pi
				JOIN most_identity_source s ON s.identity_id = pi.identity_id WHERE s.account_id IN (`+placeholders(len(args))+`)`, args...); err != nil {
				return nil, err
			}
		}
	} else {
		sc.accounts = nil
	}
	return sc, nil
}

// hubPhotoNames returns the local Photos identities allowed by the active profile and rail.
func (c *Core) hubPhotoNames(profileID string, rail *store.HubFilter) ([]gphotos.SearchName, error) {
	if railActive(rail) {
		remaining := *rail
		remaining.Networks, remaining.AccountIDs = nil, nil
		if railActive(&remaining) ||
			(len(rail.Networks) > 0 && !containsStr(rail.Networks, gphotos.Network)) ||
			(len(rail.AccountIDs) > 0 && !containsStr(rail.AccountIDs, gphotos.AccountID)) {
			return nil, nil
		}
	}
	accounts, all, err := c.reads.ProfileAccounts(c.ctx, profileID)
	if err != nil || (!all && !accounts[gphotos.AccountID]) {
		return nil, err
	}
	return gphotos.SearchNames(c.ctx, c.reads)
}

func (c *Core) collectPersons(into map[int64]bool, q string, args ...any) error {
	rows, err := c.reads.DB.QueryContext(c.ctx, q, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return err
		}
		into[id] = true
	}
	return rows.Err()
}

func placeholders(n int) string { return strings.TrimSuffix(strings.Repeat("?,", n), ",") }

// intersect keeps what both scopes allow; a nil scope allows everything.
func intersect(a, b map[int64]bool) map[int64]bool {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	out := map[int64]bool{}
	for k := range a {
		if b[k] {
			out[k] = true
		}
	}
	return out
}

// scoreLive ranks live network results on the local scale (views.md "Ranking"): the name or handle
// match and the person's closeness, scaled down and capped below good local matches.
func (c *Core) scoreLive(r *directory.Result) {
	if len(r.Hits) == 0 {
		return
	}
	fq := people.Fold(r.Query)
	var ids []int64
	for _, h := range r.Hits {
		if h.PersonID != 0 {
			ids = append(ids, h.PersonID)
		}
	}
	sums, err := c.peopleReads.Summaries(c.ctx, ids)
	if err != nil {
		sums = nil
	}
	counts, _ := c.reads.PersonMessageCounts(c.ctx, ids)
	var starred, cadence map[int64]bool
	if c.graph != nil {
		if idx, err := c.graph.SearchIndex(c.ctx); err == nil && idx != nil {
			starred, cadence = idx.Starred, idx.Cadence
		}
	}
	now := time.Now().UnixMilli()
	for _, h := range r.Hits {
		m, field := nameMatch(people.Fold(h.Name), fq), fieldName
		if m == 0 {
			m, field = literalHandleMatch(strings.ToLower(strings.TrimPrefix(h.Handle, "@")), strings.TrimPrefix(fq, "@")), fieldHandle
		}
		if m == 0 {
			// The network matched it on something it does not return, such as a phone number.
			m, field = matchSubstring, fieldHandle
		}
		cl := closeness(closenessIn{tierRank: 4}, now)
		if s := sums[h.PersonID]; s != nil {
			cl = closeness(closenessIn{tierRank: people.TierRank(s), messages: counts[s.ID], lastTS: s.LastActivityTS,
				starred: starred[s.ID], hasCadence: cadence[s.ID]}, now)
		}
		h.Score = liveScore(m, field, cl)
	}
}
