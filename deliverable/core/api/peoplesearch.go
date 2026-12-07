package api

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync/atomic"

	"most/core/people"
	"most/core/store"
)

// People search (directory.md "People search"): one request answers the local Chats, People and
// Messages sections; live network results follow as search.results events (livesearch.go).

// PeopleRow is a person in search results and the People directory.
type PeopleRow struct {
	*people.PersonSummary
	// Known is the strongest way the person is known, in plain words ("In your LinkedIn
	// connections").
	Known string `json:"known,omitempty"`
	// Reach lists the chat networks the person can be messaged on: an existing 1:1, or an identity on
	// a network with a logged-in account.
	Reach []string `json:"reach"`
}

// SearchResponse holds the local sections of a people search.
type SearchResponse struct {
	SearchID string           `json:"search_id"`
	Chats    []*store.Thread  `json:"chats"`
	People   []*PeopleRow     `json:"people"`
	Messages []*searchResult  `json:"messages"`
	Live     []*LiveSearching `json:"live"`
	// Results is hub search's one ranked list (views.md "Hub search"), for the hub scope only.
	Results []*RankedResult `json:"results"`
	// NextOffset is set while more local contacts are available for an empty rail search.
	NextOffset int `json:"next_offset,omitempty"`
}

// LiveSearching names an account whose live results will follow as an event.
type LiveSearching struct {
	Network   string `json:"network"`
	AccountID string `json:"account_id"`
	Name      string `json:"name"`
}

type searchQueryParams struct {
	Query string `json:"query"`
	// Scope is hub, new_conversation, merge or directory.
	Scope string `json:"scope"`
	// Live asks the networks too (directory.md "Live search").
	Live  bool `json:"live"`
	Limit int  `json:"limit"`
	// Offset pages an empty network or account search.
	Offset int `json:"offset"`
	// ProfileID scopes the search to a profile (views.md "Search and filters"): Chats, People and
	// Messages to its conversations, and live network search to its accounts. Empty or Everything
	// searches everywhere.
	ProfileID string `json:"profile_id"`
	// Types keeps only messages of these content types in the hub's ranked list (views.md "Search
	// and filters"); with types the query may be empty.
	Types []string `json:"types"`
	// Rail is the channel rail's filter (views.md "Search and filters"): search covers only that
	// channel, locally and live.
	Rail *store.HubFilter `json:"rail"`
}

var searchSeq atomic.Int64

func (c *Core) handlePeopleSearch(method string, params json.RawMessage) (result any, ok bool, err error) {
	ok = true
	switch method {
	case "search.query":
		p, err := parse[searchQueryParams](params)
		if err != nil {
			return nil, ok, err
		}
		res, err := c.searchQuery(p)
		return res, ok, err
	case "search.types":
		// The tracking chips the user has items for (views.md "Search and filters").
		ts, err := c.searchTypesAvailable()
		return map[string]any{"tracking": ts}, ok, err
	case "search.cancel":
		p, err := parse[struct {
			SearchID string `json:"search_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		c.live().Cancel(p.SearchID)
		return map[string]bool{"ok": true}, ok, nil
	case "search.network":
		p, err := parse[struct {
			SearchID  string `json:"search_id"`
			Query     string `json:"query"`
			AccountID string `json:"account_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		return c.searchNetworkNow(p.SearchID, p.AccountID, p.Query)
	case "people.directory":
		p, err := parse[directoryQuery](params)
		if err != nil {
			return nil, ok, err
		}
		res, err := c.peopleDirectory(p)
		return res, ok, err
	case "search.add_identity":
		p, err := parse[struct {
			AccountID string `json:"account_id"`
			UserID    string `json:"user_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		res, err := c.addLiveIdentity(p.AccountID, p.UserID)
		return res, ok, err
	}
	return nil, false, nil
}

func (c *Core) searchQuery(p searchQueryParams) (res *SearchResponse, err error) {
	ctx := c.ctx
	q := strings.TrimSpace(p.Query)
	limit := p.Limit
	if limit <= 0 {
		limit = 30
	}
	res = &SearchResponse{SearchID: fmt.Sprint("s", searchSeq.Add(1)), Chats: []*store.Thread{}, People: []*PeopleRow{},
		Messages: []*searchResult{}, Live: []*LiveSearching{}, Results: []*RankedResult{}}
	var types []string
	for _, t := range p.Types {
		if (containsStr(store.ContentTypes, t) || t == store.TypeMedia || containsStr(TrackingTypes, t)) && !containsStr(types, t) {
			types = append(types, t)
		}
	}
	hub := p.Scope == "hub"
	browseContacts := hub && len(types) == 0 && railContactScope(p.Rail)
	if q == "" && browseContacts {
		res.Results, res.NextOffset, err = c.railContacts(*p.Rail, p.ProfileID, max(0, p.Offset), min(limit, 200))
		return res, err
	}
	if q == "" && (!hub || len(types) == 0) {
		return res, nil
	}
	folded := people.Fold(q)
	var inConvs, inPersons map[int64]bool
	scoped := p.ProfileID != "" && p.ProfileID != store.EverythingProfile
	if scoped {
		if inConvs, inPersons, err = c.reads.ProfileScope(ctx, p.ProfileID); err != nil {
			return nil, err
		}
	}
	var rail *railScope
	var liveAccounts map[string]bool
	if railActive(p.Rail) {
		if rail, err = c.railScopeOf(*p.Rail, p.ProfileID); err != nil {
			return nil, err
		}
		inConvs, inPersons = intersect(inConvs, rail.convs), intersect(inPersons, rail.persons)
		scoped = true
		liveAccounts = rail.accounts
		if liveAccounts == nil {
			liveAccounts = map[string]bool{} // a channel that is not a network asks no network
		}
	}
	if browseContacts && p.ProfileID != "" && p.ProfileID != store.EverythingProfile {
		// The profile's conversation scope omits friends who have no chat in that profile yet.
		where, args, err := c.railContactWhere(*p.Rail, p.ProfileID)
		if err != nil {
			return nil, err
		}
		if err := c.collectPersons(inPersons, `SELECT p.id FROM most_person p WHERE `+where, args...); err != nil {
			return nil, err
		}
	}
	if q == "" || len(types) > 0 {
		// The type chips: only messages of those types, in the ranked list.
		res.Results, err = c.hubSearch(hubSearchIn{query: q, types: types, scoped: scoped, inConvs: inConvs, inPersons: inPersons})
		return res, err
	}
	var exactEmail string
	var exactPeople map[int64][]int64
	if hub && (rail == nil || browseContacts) {
		exactEmail = exactSearchAddress(q)
		if exactEmail != "" {
			exactPeople, err = c.exactEmailPeople(exactEmail, p.ProfileID, p.Rail)
			if err != nil {
				return nil, err
			}
		}
	}
	var threads []*store.Thread
	var chatMatches []threadTitleHit
	if p.Scope != "merge" && p.Scope != "directory" {
		if rail != nil {
			threads = rail.threads
		} else {
			filter := store.HubFilter{Limit: 2000, ProfileID: p.ProfileID}
			if hub {
				// Match titles on the scoped threads before capping the ranked results.
				filter.Limit = 0
				filter.SearchTitles = true
			}
			if threads, err = c.reads.ListThreads(ctx, filter); err != nil {
				return nil, err
			}
		}
		chatMatches = matchThreadTitles(threads, folded)
		for _, hit := range chatMatches[:min(10, len(chatMatches))] {
			res.Chats = append(res.Chats, hit.thread)
		}
	}
	want := limit + 1
	if hub {
		want = max(want, 200) // candidates for the ranked list's handle matches
	}
	peopleCtx := ctx
	if p.Scope == "merge" || p.Scope == "directory" || p.Scope == "new_conversation" || hub {
		peopleCtx = nearbyProfile(ctx, p.ProfileID)
	}
	persons, err := c.peopleReads.SearchFiltered(peopleCtx, q, want, p.Scope == "merge", nil)
	if err != nil {
		return nil, err
	}
	rows, err := c.peopleRows(persons)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if r.IsSelf {
			continue
		}
		if p.Scope == "new_conversation" && c.people.IsMarketplaceOnly(r.PersonSummary) {
			continue
		}
		if scoped && !inPersons[r.ID] {
			continue
		}
		res.People = append(res.People, r)
		if len(res.People) >= limit {
			break
		}
	}
	if p.Scope != "merge" && p.Scope != "directory" {
		msgs, err := c.searchIn(c.reads, q, 30)
		if err != nil {
			return nil, err
		}
		for _, m := range msgs {
			if m.Kind == "item" && (!scoped || m.Item != nil && inConvs[m.Item.ConversationID]) {
				res.Messages = append(res.Messages, m)
			}
		}
	}
	if hub {
		photoNames, err := c.hubPhotoNames(p.ProfileID, p.Rail)
		if err != nil {
			return nil, err
		}
		if res.Results, err = c.hubSearch(hubSearchIn{query: q, scoped: scoped, inConvs: inConvs, inPersons: inPersons,
			threads: threads, chats: chatMatches, found: persons, photoNames: photoNames, includeSelf: rail == nil,
			exactEmail: exactEmail, exactPeople: exactPeople}); err != nil {
			return nil, err
		}
	}
	if p.Live {
		// The live part leaves out everyone the local results already show.
		local := append([]*PeopleRow(nil), res.People...)
		for _, r := range res.Results {
			if r.Person != nil {
				local = append(local, r.Person)
			}
		}
		res.Live, err = c.startLive(res.SearchID, q, local, p.ProfileID, liveAccounts)
		if err != nil {
			return nil, err
		}
	}
	return res, nil
}

// peopleRows adds to persons how they are known and where they can be reached.
func (c *Core) peopleRows(persons []*people.PersonSummary) ([]*PeopleRow, error) {
	loggedIn := map[string]bool{}
	accounts, err := c.reads.ListAccounts(c.ctx)
	if err != nil {
		return nil, err
	}
	accountNetwork := map[string]string{}
	for _, a := range accounts {
		accountNetwork[a.ID] = a.Network
		if a.Kind == "chat" && a.State != "LOGGED_OUT" && a.State != "BAD_CREDENTIALS" {
			loggedIn[a.Network] = true
		}
	}
	out := make([]*PeopleRow, 0, len(persons))
	for _, p := range persons {
		r := &PeopleRow{PersonSummary: p, Reach: []string{}, Known: knownLine(p, accountNetwork)}
		for _, ii := range p.Identities {
			if isChatNetwork(ii.Network) && loggedIn[ii.Network] && !containsStr(r.Reach, ii.Network) &&
				!store.IsInstagramStoryAuthor(ii.Network, ii.NativeID) && !store.IsLinkedInArchiveIdentity(ii.Network, ii.NativeID) {
				r.Reach = append(r.Reach, ii.Network)
			}
		}
		sort.Strings(r.Reach)
		out = append(out, r)
	}
	return out, nil
}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// originRank orders provenance for the person's "known" line: chats first, then cards, directories,
// email, lookups and searches.
var originRank = map[string]int{store.OriginChat: 0, store.OriginCard: 1, store.OriginDirectory: 2, store.OriginEmail: 3, store.OriginLookup: 4, store.OriginSearch: 5}

// knownLine is the strongest provenance of a person's identities in plain words (directory.md
// "Provenance").
func knownLine(p *people.PersonSummary, accountNetwork map[string]string) string {
	best, bestRank := "", 99
	for _, ii := range p.Identities {
		if people.IsContactNetwork(ii.Network) {
			if r := originRank[store.OriginCard]; r < bestRank {
				best, bestRank = "In your contacts", r
			}
			continue
		}
		for _, s := range ii.Sources {
			r, ok := originRank[s.Origin]
			if !ok || r >= bestRank {
				continue
			}
			network := accountNetwork[s.AccountID]
			if network == "" {
				network = ii.Network
			}
			best, bestRank = SourceText(s, network), r
		}
	}
	return best
}

// SourceText says how an account knows an identity, in plain words.
func SourceText(s *store.IdentitySource, network string) string {
	name := networkDisplayName(network)
	switch network {
	case store.LinkedInExportNetwork:
		name = "LinkedIn"
	case store.FacebookExportNetwork:
		name = "Facebook"
	case store.InstagramExportNetwork:
		name = "Instagram"
	}
	switch s.Origin {
	case store.OriginChat:
		return "Chatted on " + name
	case store.OriginCard:
		return "In your contacts"
	case store.OriginEmail:
		if s.Uses > 1 {
			return fmt.Sprintf("You emailed them %d times", s.Uses)
		}
		return "You emailed them"
	case store.OriginLookup:
		return "Looked up by you"
	case store.OriginSearch:
		return "Found by search"
	case store.OriginDirectory:
		switch s.Relation {
		case "connection":
			return "In your " + name + " connections"
		case "friend":
			return name + " friend"
		case "follower":
			return "Follows you on Instagram"
		case "following":
			return "You follow on Instagram"
		case "mutual_follow":
			return "You follow each other on Instagram"
		case "member":
			return "Member of your " + name + " workspace"
		case "address_book":
			return "In your " + name + " contacts"
		case "contact":
			return "In your " + name + " contacts"
		case "photo":
			return "Named in your Google Photos"
		case store.GitHubDiscussionRelation:
			return "Shared an issue or pull request on GitHub"
		case "observed":
			return "Previously discovered on GitHub"
		case "collaborator":
			return "Co-contributor on GitHub"
		case "team":
			return "In your team on GitHub"
		case "org_member":
			return "Member of an organization on GitHub"
		}
		return "In your " + name + " directory"
	}
	return ""
}

// directoryQuery filters the People directory (views.md "People directory").
type directoryQuery struct {
	ProfileID  string   `json:"profile_id"`
	Query      string   `json:"query"`
	Networks   []string `json:"networks"`
	AccountIDs []string `json:"account_ids"`
	// Origins keeps people known in these ways: chat, card, address_book, connections (friends,
	// connections and contacts), workspace, email, search.
	Origins []string `json:"origins"`
	// Everyone includes directory-only people; otherwise only people the user talks to or has a
	// card for.
	Everyone bool `json:"everyone"`
	Offset   int  `json:"offset"`
	Limit    int  `json:"limit"`
}

// DirectoryRow is a People directory row with its open suggestion count.
type DirectoryRow struct {
	*PeopleRow
	Suggestions int `json:"suggestions,omitempty"`
}

// originFilters turns the directory's "how they are known" chips into SQL over identity_source.
var originFilters = map[string]string{
	"chat":         `s.origin = 'chat'`,
	"address_book": `s.origin = 'directory' AND s.relation = 'address_book'`,
	"connections":  `s.origin = 'directory' AND s.relation IN ('friend', 'connection', 'contact')`,
	"workspace":    `s.origin = 'directory' AND s.relation = 'member'`,
	"email":        `s.origin = 'email'`,
	"search":       `s.origin IN ('search', 'lookup')`,
}

func (c *Core) peopleDirectory(q directoryQuery) ([]*DirectoryRow, error) {
	if q.Limit <= 0 || q.Limit > 500 {
		q.Limit = 100
	}
	ctx := nearbyProfile(c.ctx, q.ProfileID)
	where := []string{`p.is_self = 0`, `EXISTS (SELECT 1 FROM most_person_identity x WHERE x.person_id = p.id)`}
	profile := q.ProfileID
	if profile == "" {
		profile = c.archiveReadProfile(ctx, "")
	}
	where = append(where, `NOT EXISTS(SELECT 1 FROM most_archive_person ap WHERE ap.person_id=p.id AND ap.synthetic=1
		AND NOT (? OR ap.profile_id=?))`)
	where = append(where, "NOT ("+store.ArchivePersonSupersededSQL+")")
	args := []any{profile == store.EverythingProfile, profile}
	if !q.Everyone {
		where = append(where, `p.tier <> 'directory'`)
	}
	if strings.TrimSpace(q.Query) != "" {
		found, err := c.peopleReads.Search(ctx, q.Query, 2000)
		if err != nil {
			return nil, err
		}
		if len(found) == 0 {
			return []*DirectoryRow{}, nil
		}
		ph := make([]string, len(found))
		for i, f := range found {
			ph[i] = "?"
			args = append(args, f.ID)
		}
		where = append(where, `p.id IN (`+strings.Join(ph, ",")+`)`)
	}
	if len(q.Networks) > 0 {
		ph := make([]string, len(q.Networks))
		for i, n := range q.Networks {
			ph[i] = "?"
			args = append(args, n)
		}
		where = append(where, `EXISTS (SELECT 1 FROM most_person_identity pi JOIN most_identity i ON i.id = pi.identity_id
			WHERE pi.person_id = p.id AND i.network IN (`+strings.Join(ph, ",")+`))`)
	}
	if len(q.AccountIDs) > 0 {
		for _, a := range q.AccountIDs {
			args = append(args, a, store.FileImportAccountID(a))
		}
		where = append(where, `EXISTS (SELECT 1 FROM most_person_identity pi JOIN most_identity_source s ON s.identity_id = pi.identity_id
			WHERE pi.person_id = p.id AND s.account_id IN (`+placeholders(2*len(q.AccountIDs))+`))`)
	}
	if len(q.Origins) > 0 {
		var ors []string
		for _, o := range q.Origins {
			if o == "card" {
				ors = append(ors, `EXISTS (SELECT 1 FROM most_person_identity pi JOIN most_identity i ON i.id = pi.identity_id
					WHERE pi.person_id = p.id AND i.network IN ('androidcontacts', 'maccontacts', 'qrcontacts'))`)
			} else if f, ok := originFilters[o]; ok {
				ors = append(ors, `EXISTS (SELECT 1 FROM most_person_identity pi JOIN most_identity_source s ON s.identity_id = pi.identity_id
					WHERE pi.person_id = p.id AND `+f+`)`)
			}
		}
		if len(ors) > 0 {
			where = append(where, `(`+strings.Join(ors, " OR ")+`)`)
		}
	}
	query := `SELECT p.id FROM most_person p WHERE ` + strings.Join(where, " AND ") + `
		ORDER BY CASE p.tier WHEN 'engaged' THEN 0 WHEN 'card' THEN 1 ELSE 2 END,
			COALESCE((SELECT MAX(c.last_activity_ts) FROM most_conversation c WHERE c.thread_person_id = p.id), 0) DESC,
			p.display_name COLLATE NOCASE, p.id LIMIT ? OFFSET ?`
	ordered := make([]*people.PersonSummary, 0, q.Limit)
	skip := max(q.Offset, 0)
	batch := max(128, q.Limit)
	for cursor := 0; len(ordered) < q.Limit; cursor += batch {
		ids, err := c.contactPageIDs(query, args, cursor, batch)
		if err != nil {
			return nil, err
		}
		if len(ids) == 0 {
			break
		}
		sums, err := c.peopleReads.Summaries(ctx, ids)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			projected, err := c.peopleReads.NearbyContact(ctx, sums[id])
			if err != nil {
				return nil, err
			}
			if projected == nil || (projected != sums[id] && !contactInDirectory(projected, q)) {
				continue
			}
			if skip > 0 {
				skip--
				continue
			}
			ordered = append(ordered, projected)
			if len(ordered) == q.Limit {
				break
			}
		}
		if len(ids) < batch {
			break
		}
	}
	if len(ordered) == 0 {
		return []*DirectoryRow{}, nil
	}
	prs, err := c.peopleRows(ordered)
	if err != nil {
		return nil, err
	}
	open := map[int64]int{}
	suggestions, err := c.people.SuggestionViews(ctx, c.discoveryHidden(ctx))
	if err != nil {
		return nil, err
	}
	for _, s := range suggestions {
		open[s.Persons[0].ID]++
		open[s.Persons[1].ID]++
	}
	out := make([]*DirectoryRow, len(prs))
	for i, r := range prs {
		out[i] = &DirectoryRow{PeopleRow: r, Suggestions: open[r.ID]}
	}
	return out, nil
}

// For a mixed person, removed nearby identities cannot satisfy a directory filter.
func contactInDirectory(p *people.PersonSummary, q directoryQuery) bool {
	if !contactInRail(p, store.HubFilter{Networks: q.Networks, AccountIDs: q.AccountIDs}) {
		return false
	}
	if len(q.Origins) == 0 {
		return true
	}
	for _, identity := range p.Identities {
		if people.IsContactNetwork(identity.Network) && containsStr(q.Origins, "card") {
			return true
		}
		for _, source := range identity.Sources {
			switch source.Origin {
			case store.OriginChat, store.OriginEmail:
				if containsStr(q.Origins, source.Origin) {
					return true
				}
			case store.OriginLookup, store.OriginSearch:
				if containsStr(q.Origins, "search") {
					return true
				}
			case store.OriginDirectory:
				switch source.Relation {
				case "friend", "connection", "contact":
					if containsStr(q.Origins, "connections") {
						return true
					}
				case "member":
					if containsStr(q.Origins, "workspace") {
						return true
					}
				case "address_book":
					if containsStr(q.Origins, "address_book") {
						return true
					}
				}
			}
		}
	}
	return false
}
