package people

import (
	"context"
	"encoding/json"
	"slices"
	"sort"
	"strings"
	"sync"
	"unicode"

	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"

	"most/core/store"
)

// IdentityInfo describes one identity for the person header and the merge screens.
type IdentityInfo struct {
	ID          int64    `json:"id"`
	Network     string   `json:"network"`
	NativeID    string   `json:"native_id"`
	DisplayName string   `json:"display_name"`
	Avatar      string   `json:"avatar,omitempty"`
	Phones      []string `json:"phones"`
	Emails      []string `json:"emails"`
	Source      string   `json:"source"`
	// Username is the handle the directory learned for the identity (a Telegram username), or "".
	Username string `json:"username,omitempty"`
	// Sources says how each account knows the identity (directory.md "Provenance").
	Sources []*store.IdentitySource `json:"sources,omitempty"`
}

// PersonSummary is a person with its identities.
type PersonSummary struct {
	ID             int64           `json:"id"`
	DisplayName    string          `json:"display_name"`
	Avatar         string          `json:"avatar,omitempty"`
	IsSelf         bool            `json:"is_self"`
	Networks       []string        `json:"networks"`
	Identities     []*IdentityInfo `json:"identities"`
	LastActivityTS int64           `json:"last_activity_ts"`
	// Tier is engaged, card or directory (people.md "Tiers and directory identities").
	Tier string `json:"tier"`
}

// loadSummaries returns every person (or only the given ones) with identities and keys.
func (e *Engine) loadSummaries(ctx context.Context, only []int64) (map[int64]*PersonSummary, error) {
	db := e.s.DB
	filter, args := " WHERE NOT ("+store.ArchivePersonSupersededSQL+")", []any{}
	if len(only) > 0 {
		filter += ` AND p.id IN (` + strings.TrimSuffix(strings.Repeat("?,", len(only)), ",") + `)`
		for _, id := range only {
			args = append(args, id)
		}
	}
	rows, err := db.QueryContext(ctx, `
		SELECT p.id, p.display_name, p.avatar, p.is_self, p.tier,
			COALESCE((SELECT MAX(c.last_activity_ts) FROM most_conversation c WHERE c.thread_person_id = p.id), 0)
		FROM most_person p`+filter, args...)
	if err != nil {
		return nil, err
	}
	out := map[int64]*PersonSummary{}
	for rows.Next() {
		p := &PersonSummary{Networks: []string{}, Identities: []*IdentityInfo{}}
		if err = rows.Scan(&p.ID, &p.DisplayName, &p.Avatar, &p.IsSelf, &p.Tier, &p.LastActivityTS); err != nil {
			rows.Close()
			return nil, err
		}
		out[p.ID] = p
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	rows, err = db.QueryContext(ctx, `
		SELECT pi.person_id, pi.source, i.id, i.network, i.native_id, i.display_name, i.avatar,
			COALESCE(json_extract(i.extra, '$.handle'), ''), COALESCE(json_extract(i.extra, '$.raw_phones'), '')
		FROM most_person_identity pi JOIN most_identity i ON i.id = pi.identity_id
		JOIN most_person p ON p.id = pi.person_id`+filter+`
		ORDER BY i.network, i.native_id`, args...)
	if err != nil {
		return nil, err
	}
	byIdent := map[int64]*IdentityInfo{}
	rawPhones := map[int64][]string{}
	for rows.Next() {
		var pid int64
		var raw string
		ii := &IdentityInfo{Phones: []string{}, Emails: []string{}}
		if err = rows.Scan(&pid, &ii.Source, &ii.ID, &ii.Network, &ii.NativeID, &ii.DisplayName, &ii.Avatar, &ii.Username, &raw); err != nil {
			rows.Close()
			return nil, err
		}
		if raw != "" {
			var list []string
			if json.Unmarshal([]byte(raw), &list) == nil && len(list) > 0 {
				rawPhones[ii.ID] = list
			}
		}
		p := out[pid]
		if p == nil {
			continue
		}
		p.Identities = append(p.Identities, ii)
		byIdent[ii.ID] = ii
		if !containsString(p.Networks, ii.Network) {
			p.Networks = append(p.Networks, ii.Network)
		}
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	keyFilter, keyArgs := "", []any{}
	identIDs := make([]int64, 0, len(byIdent))
	for id := range byIdent {
		identIDs = append(identIDs, id)
	}
	if len(only) > 0 {
		keyFilter = ` WHERE identity_id IN (` + strings.TrimSuffix(strings.Repeat("?,", len(identIDs)), ",") + `)`
		for _, id := range identIDs {
			keyArgs = append(keyArgs, id)
		}
		if len(identIDs) == 0 {
			return out, nil
		}
		srcs, err := e.s.IdentitySources(ctx, identIDs)
		if err != nil {
			return nil, err
		}
		for id, s := range srcs {
			byIdent[id].Sources = s
		}
	}
	rows, err = db.QueryContext(ctx, `SELECT identity_id, type, value FROM most_identity_key`+keyFilter+` ORDER BY type, value`, keyArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var typ, value string
		if err = rows.Scan(&id, &typ, &value); err != nil {
			return nil, err
		}
		ii := byIdent[id]
		if ii == nil {
			continue
		}
		switch typ {
		case "phone":
			ii.Phones = append(ii.Phones, value)
		case "email":
			ii.Emails = append(ii.Emails, value)
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	// A card's numbers that are not E.164 are shown as written after its keys (contacts.md).
	for id, list := range rawPhones {
		ii := byIdent[id]
		for _, ph := range list {
			if !containsString(ii.Phones, ph) {
				ii.Phones = append(ii.Phones, ph)
			}
		}
	}
	return out, nil
}

// Summaries returns the given persons with their identities.
func (e *Engine) Summaries(ctx context.Context, ids []int64) (map[int64]*PersonSummary, error) {
	if len(ids) == 0 {
		return map[int64]*PersonSummary{}, nil
	}
	return e.loadSummaries(ctx, ids)
}

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// fold lowercases and strips accents, for search.
// Fold makes a string comparable case- and accent-insensitively.
func Fold(s string) string { return fold(s) }

func fold(s string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(stripAccents(s)), func(r rune) bool {
		return unicode.IsSpace(r)
	}), " ")
}

// accentStrippers reuses the accent-stripping transformer: building one allocates several
// kilobytes of buffers, which made grouping allocate megabytes per run.
var accentStrippers = sync.Pool{New: func() any {
	return transform.Chain(norm.NFD, runes.Remove(runes.In(unicode.Mn)), norm.NFC)
}}

// stripAccents removes combining marks ("Nádjá" → "Nadja"). ASCII text, most names, is returned as is.
func stripAccents(s string) string {
	ascii := true
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			ascii = false
			break
		}
	}
	if ascii {
		return s
	}
	t := accentStrippers.Get().(transform.Transformer)
	defer accentStrippers.Put(t)
	t.Reset()
	if out, _, err := transform.String(t, s); err == nil {
		return out
	}
	return s
}

func digitsOf(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Search finds persons by name, phone, email or network handle across all networks (people.md),
// most recently active first.
func (e *Engine) Search(ctx context.Context, query string, limit int) ([]*PersonSummary, error) {
	return e.SearchFiltered(ctx, query, limit, false, nil)
}

// SearchForMerge searches contacts and synced identities without including cached live results.
func (e *Engine) SearchForMerge(ctx context.Context, query string, limit int) ([]*PersonSummary, error) {
	return e.SearchFiltered(ctx, query, limit, true, nil)
}

// SearchFiltered applies caller eligibility before capping results.
func (e *Engine) SearchFiltered(ctx context.Context, query string, limit int, forMerge bool, include func(*PersonSummary) (bool, error)) ([]*PersonSummary, error) {
	if limit <= 0 {
		limit = 50
	}
	q := fold(query)
	qDigits := digitsOf(query)
	// Hidden and blocked people never appear in a search (people.md "Hide").
	concealed, err := e.s.ConcealedPersonIDs(ctx)
	if err != nil {
		return nil, err
	}
	if q == "" && include != nil {
		inner := include
		include = func(p *PersonSummary) (bool, error) {
			if concealed[p.ID] {
				return false, nil
			}
			return inner(p)
		}
		return e.browseFiltered(ctx, limit, forMerge, include)
	}
	nameQuery := newFoldedNameQuery(q)
	ids, err := e.searchCandidates(ctx, query, nameQuery, limit, forMerge || hasNearbyProfile(ctx))
	if err != nil {
		return nil, err
	}
	var out []*PersonSummary
	ranks := make(map[int64]NameMatch)
	for chunk := range slices.Chunk(ids, 256) {
		all, err := e.loadSummaries(ctx, chunk)
		if err != nil {
			return nil, err
		}
		for _, p := range all {
			p, err = e.searchSummary(ctx, p, forMerge)
			if err != nil {
				return nil, err
			}
			if p == nil || concealed[p.ID] {
				continue
			}
			rank := matchPersonSearch(p, nameQuery, qDigits)
			if q != "" && rank == NameNoMatch {
				continue
			}
			out = append(out, p)
			ranks[p.ID] = rank
		}
	}
	SortPeople(out, q)
	if q != "" {
		sort.SliceStable(out, func(i, j int) bool { return ranks[out[i].ID] > ranks[out[j].ID] })
	}
	if include != nil {
		return eligibleSearchRows(out, limit, include)
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (e *Engine) searchSummary(ctx context.Context, p *PersonSummary, forMerge bool) (*PersonSummary, error) {
	if forMerge || hasNearbyProfile(ctx) {
		var err error
		p, err = e.NearbyContact(ctx, p)
		if err != nil {
			return nil, err
		}
	}
	if p != nil && forMerge {
		p = mergeSearchSummary(p)
	}
	if p == nil || len(p.Identities) == 0 {
		return nil, nil
	}
	return p, nil
}

func eligibleSearchRows(rows []*PersonSummary, limit int, include func(*PersonSummary) (bool, error)) ([]*PersonSummary, error) {
	kept := rows[:0]
	for _, person := range rows {
		allowed, err := include(person)
		if err != nil {
			return nil, err
		}
		if allowed {
			kept = append(kept, person)
			if len(kept) == limit {
				break
			}
		}
	}
	return kept, nil
}

func (e *Engine) browseFiltered(ctx context.Context, limit int, forMerge bool, include func(*PersonSummary) (bool, error)) ([]*PersonSummary, error) {
	// Match SortPeople for engaged people and cards with an empty query, then hydrate in batches.
	rows, err := e.s.DB.QueryContext(ctx, `SELECT p.id FROM most_person p WHERE p.tier <> 'directory'
		ORDER BY (p.tier = 'card'),
			COALESCE((SELECT MAX(c.last_activity_ts) FROM most_conversation c WHERE c.thread_person_id = p.id), 0) DESC,
			p.display_name COLLATE BINARY, p.id`)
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
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []*PersonSummary
	for chunk := range slices.Chunk(ids, 128) {
		people, err := e.loadSummaries(ctx, chunk)
		if err != nil {
			return nil, err
		}
		candidates := make([]*PersonSummary, 0, len(chunk))
		for _, id := range chunk {
			person, err := e.searchSummary(ctx, people[id], forMerge)
			if err != nil {
				return nil, err
			}
			if person != nil {
				candidates = append(candidates, person)
			}
		}
		kept, err := eligibleSearchRows(candidates, limit-len(out), include)
		if err != nil {
			return nil, err
		}
		out = append(out, kept...)
		if len(out) == limit {
			break
		}
	}
	return out, nil
}

func mergeSearchSummary(p *PersonSummary) *PersonSummary {
	local := *p
	local.Identities = []*IdentityInfo{}
	local.Networks = []string{}
	for _, identity := range p.Identities {
		if !mergeSearchIdentity(identity) {
			continue
		}
		local.Identities = append(local.Identities, identity)
		if !containsString(local.Networks, identity.Network) {
			local.Networks = append(local.Networks, identity.Network)
		}
	}
	return &local
}

func mergeSearchIdentity(identity *IdentityInfo) bool {
	// Some existing local identities predate provenance. A manual link also confirms the identity.
	if len(identity.Sources) == 0 || identity.Source == "manual" {
		return true
	}
	for _, source := range identity.Sources {
		if source.Origin != store.OriginSearch && source.Origin != store.OriginLookup {
			return true
		}
	}
	return false
}

// searchCandidates reads from the full-text indexes and literal keys. Typo candidates come from a
// name-only scan, so keys, provenance and identities are only hydrated for matching persons.
func (e *Engine) searchCandidates(ctx context.Context, query string, nameQuery foldedNameQuery, limit int, nearbyContacts bool) ([]int64, error) {
	db := e.s.DB
	var ids []int64
	seen := map[int64]bool{}
	collect := func(q string, args ...any) error {
		rows, err := db.QueryContext(ctx, q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			if err = rows.Scan(&id); err != nil {
				return err
			}
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
		return rows.Err()
	}
	query = strings.TrimSpace(query)
	if query == "" {
		err := collect(`SELECT p.id FROM most_person p WHERE p.tier <> 'directory'
			ORDER BY COALESCE((SELECT MAX(c.last_activity_ts) FROM most_conversation c WHERE c.thread_person_id = p.id), 0) DESC, p.id
			LIMIT ?`, limit*4)
		return nonEmpty(ids), err
	}
	const cap = 2000
	if hits, err := e.s.Search(ctx, query, cap); err != nil {
		return nil, err
	} else {
		for _, h := range hits {
			if h.Kind == "person" && !seen[h.Ref] {
				seen[h.Ref] = true
				ids = append(ids, h.Ref)
			}
		}
	}
	identIDs, err := e.s.SearchIdentityIDs(ctx, query, cap)
	if err != nil {
		return nil, err
	}
	if lower := strings.ToLower(query); len([]rune(lower)) >= 3 {
		// Handles and native IDs: usernames, numbers, email addresses.
		rows, err := db.QueryContext(ctx, `SELECT id FROM most_identity WHERE native_id LIKE ? LIMIT ?`, "%"+lower+"%", cap)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id int64
			if err = rows.Scan(&id); err == nil {
				identIDs = append(identIDs, id)
			}
		}
		rows.Close()
		if strings.ContainsAny(lower, "@.") {
			rows, err = db.QueryContext(ctx, `SELECT identity_id FROM most_identity_key WHERE type = 'email' AND value LIKE ? LIMIT ?`, "%"+lower+"%", cap)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var id int64
				if err = rows.Scan(&id); err == nil {
					identIDs = append(identIDs, id)
				}
			}
			rows.Close()
		}
	}
	for start := 0; start < len(identIDs); start += 500 {
		chunk := identIDs[start:min(start+500, len(identIDs))]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		if err = collect(`SELECT DISTINCT person_id FROM most_person_identity WHERE identity_id IN (`+strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")+`)`, args...); err != nil {
			return nil, err
		}
	}
	if nameQuery.allowTypo {
		rows, err := db.QueryContext(ctx, `SELECT p.id, p.display_name FROM most_person p WHERE p.display_name <> ''
			UNION ALL
			SELECT p.id, i.display_name FROM most_person p
			JOIN most_person_identity pi ON pi.person_id = p.id JOIN most_identity i ON i.id = pi.identity_id
			WHERE i.display_name <> '' AND i.display_name <> p.display_name`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			var name string
			if err := rows.Scan(&id, &name); err != nil {
				return nil, err
			}
			if !seen[id] && nameQuery.match(fold(name)) == NameTypo {
				seen[id] = true
				ids = append(ids, id)
			}
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	if nearbyContacts {
		// Reviewed aliases can differ from the latest discovery name in the search index.
		if err := collect(`SELECT DISTINCT pi.person_id FROM most_person_identity pi
			JOIN most_identity i ON i.id = pi.identity_id
			WHERE i.network IN ('localsend', 'kdeconnect')`); err != nil {
			return nil, err
		}
	}
	return nonEmpty(ids), nil
}

// nonEmpty keeps loadSummaries from reading every person when nothing matched.
func nonEmpty(ids []int64) []int64 {
	if len(ids) == 0 {
		return []int64{-1}
	}
	return ids
}

// tierRank orders persons for search (directory.md "Results"): persons the user talks to, then
// persons with a card, then directory friends and connections, then other directory persons, then
// persons known only from a search.
func tierRank(p *PersonSummary) int {
	switch p.Tier {
	case TierEngaged, "":
		return 0
	case TierCard:
		return 1
	}
	best := 4
	for _, ii := range p.Identities {
		for _, s := range ii.Sources {
			switch {
			case s.Origin == store.OriginDirectory && relationStrength(s.Relation) == 2:
				best = min(best, 2)
			case s.Origin != store.OriginSearch:
				best = min(best, 3)
			}
		}
	}
	return best
}

// TierRank is tierRank for hub search's closeness (views.md "Ranking").
func TierRank(p *PersonSummary) int { return tierRank(p) }

func relationStrength(relation string) int {
	switch relation {
	case "friend", "connection", "contact", "address_book", store.GitHubDiscussionRelation:
		return 2
	case "member", "correspondent", "org_member":
		return 1
	}
	return 0
}

// wordPrefix reports whether a word of the person's name starts with the folded query.
func wordPrefix(p *PersonSummary, q string) bool {
	if q == "" {
		return false
	}
	for _, w := range strings.Fields(fold(p.DisplayName)) {
		if strings.HasPrefix(w, q) {
			return true
		}
	}
	return strings.HasPrefix(fold(p.DisplayName), q)
}

// SortPeople orders search results: by tier, then a match at the start of a word, then recent
// activity, then name.
func SortPeople(out []*PersonSummary, foldedQuery string) {
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if ra, rb := tierRank(a), tierRank(b); ra != rb {
			return ra < rb
		}
		if pa, pb := wordPrefix(a, foldedQuery), wordPrefix(b, foldedQuery); pa != pb {
			return pa
		}
		if a.LastActivityTS != b.LastActivityTS {
			return a.LastActivityTS > b.LastActivityTS
		}
		if a.DisplayName != b.DisplayName {
			return a.DisplayName < b.DisplayName
		}
		return a.ID < b.ID
	})
}

func matchPersonSearch(p *PersonSummary, query foldedNameQuery, qDigits string) NameMatch {
	q := query.text
	rank := query.match(fold(p.DisplayName))
	for _, ii := range p.Identities {
		rank = max(rank, query.match(fold(ii.DisplayName)), literalPersonMatch(strings.ToLower(ii.NativeID), q),
			literalPersonMatch(fold(ii.Username), q))
		for _, e := range ii.Emails {
			rank = max(rank, literalPersonMatch(e, q))
		}
		if len(qDigits) >= 3 {
			for _, ph := range ii.Phones {
				rank = max(rank, literalPersonMatch(digitsOf(ph), qDigits))
			}
		}
		if rank == NameExact {
			return rank
		}
	}
	return rank
}

func literalPersonMatch(value, query string) NameMatch {
	switch {
	case query == "":
		return NameNoMatch
	case value == query:
		return NameExact
	case strings.HasPrefix(value, query):
		return NamePrefix
	case strings.Contains(value, query):
		return NameSubstring
	default:
		return NameNoMatch
	}
}

// Channel is one of a person's 1:1 conversations, for the person view's reply picker.
type Channel struct {
	*store.Conversation
	LastSentTS int64 `json:"last_sent_ts"`
}

// NameChoice describes the saved name currently used on a contact.
type NameChoice struct {
	IdentityID int64  `json:"identity_id,omitempty"`
	Custom     string `json:"custom,omitempty"`
}

// SavedNameChoice returns the existing local name choice for a person.
func (e *Engine) SavedNameChoice(personID int64) NameChoice {
	if choices := e.nameChoices.Load(); choices != nil {
		return (*choices)[personID]
	}
	return NameChoice{}
}

// PersonDetail is everything the person view's header needs.
type PersonDetail struct {
	*PersonSummary
	ThreadID string     `json:"thread_id"`
	Pinned   bool       `json:"pinned"`
	Channels []*Channel `json:"channels"`
	// ReplyConversationID is the channel last used 1:1 with the person (views.md).
	ReplyConversationID int64 `json:"reply_conversation_id,omitempty"`
	// SelfMarked are the identities of a self person that the user marked as their own: This isn't
	// me removes these marks (people.md "Marking yourself"); the others come from accounts.
	SelfMarked []int64     `json:"self_marked,omitempty"`
	NameChoice *NameChoice `json:"name_choice,omitempty"`
}

// Person returns one person with identities, channels and view settings, or nil.
func (e *Engine) Person(ctx context.Context, personID int64) (*PersonDetail, error) {
	ps, err := e.loadSummaries(ctx, []int64{personID})
	if err != nil {
		return nil, err
	}
	p := ps[personID]
	if p == nil {
		return nil, nil
	}
	d := &PersonDetail{PersonSummary: p, ThreadID: store.PersonThreadID(personID), Channels: []*Channel{}}
	if choice := e.SavedNameChoice(personID); choice != (NameChoice{}) {
		d.NameChoice = &choice
	}
	pins, err := e.s.PinnedThreads(ctx)
	if err != nil {
		return nil, err
	}
	_, d.Pinned = pins[d.ThreadID]
	convs, lastSent, err := e.s.PersonConversations(ctx, personID)
	if err != nil {
		return nil, err
	}
	var bestSent int64
	for _, c := range convs {
		d.Channels = append(d.Channels, &Channel{Conversation: c, LastSentTS: lastSent[c.ID]})
		if lastSent[c.ID] > bestSent {
			bestSent, d.ReplyConversationID = lastSent[c.ID], c.ID
		}
	}
	if d.ReplyConversationID == 0 && len(convs) > 0 {
		d.ReplyConversationID = convs[0].ID
	}
	if d.IsSelf {
		marks, err := loadSelfMarks(ctx, e.s.DB)
		if err != nil {
			return nil, err
		}
		for _, ii := range d.Identities {
			if marks[selfKey(ii.Network, ii.NativeID)] {
				d.SelfMarked = append(d.SelfMarked, ii.ID)
			}
		}
	}
	return d, nil
}

// SuggestionView is a suggestion with its two persons, for the Suggestions screen.
type SuggestionView struct {
	ID      string           `json:"id"`
	Reason  string           `json:"reason"`
	Persons []*PersonSummary `json:"persons"`
}

// SuggestionViews returns the open suggestions with their persons.
func (e *Engine) SuggestionViews(ctx context.Context, excluded ...map[int64]bool) ([]*SuggestionView, error) {
	sugg, err := e.viewSuggestions(ctx, excluded...)
	if err != nil {
		return nil, err
	}
	if len(sugg) == 0 {
		return []*SuggestionView{}, nil
	}
	ids := map[int64]bool{}
	for _, s := range sugg {
		ids[s.PersonIDs[0]], ids[s.PersonIDs[1]] = true, true
	}
	var only []int64
	for id := range ids {
		only = append(only, id)
	}
	ps, err := e.loadSummaries(ctx, only)
	if err != nil {
		return nil, err
	}
	out := make([]*SuggestionView, 0, len(sugg))
	for _, s := range sugg {
		a, err := e.NearbyContact(ctx, ps[s.PersonIDs[0]])
		if err != nil {
			return nil, err
		}
		b, err := e.NearbyContact(ctx, ps[s.PersonIDs[1]])
		if err != nil {
			return nil, err
		}
		if a == nil || b == nil {
			continue
		}
		reason := s.Reason
		if s.pictureEvidence {
			reason += " · " + similarPictureReason
		}
		out = append(out, &SuggestionView{ID: s.ID, Reason: reason, Persons: []*PersonSummary{a, b}})
	}
	score := map[string]int{}
	for _, s := range sugg {
		score[s.ID] = s.Score
	}
	sort.SliceStable(out, func(i, j int) bool {
		if score[out[i].ID] != score[out[j].ID] {
			return score[out[i].ID] > score[out[j].ID]
		}
		li := max(out[i].Persons[0].LastActivityTS, out[i].Persons[1].LastActivityTS)
		lj := max(out[j].Persons[0].LastActivityTS, out[j].Persons[1].LastActivityTS)
		return li > lj
	})
	return out, nil
}
