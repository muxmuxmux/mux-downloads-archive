package people

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"most/core/logos"
	"most/core/store"
)

// Contact-card networks (data-model.md). A card glues identities and names the person; it never
// takes part in a conversation.
var contactNetworks = map[string]int{"androidcontacts": 1, "maccontacts": 2, "qrcontacts": 5}

// nameOnlyNetworks hold identities that are only a name, such as a face the user named in Google
// Photos (google-photos.md "People"): they never link by rule 3's unique full name.
var nameOnlyNetworks = map[string]bool{"gphotos": true, store.LinkedInExportNetwork: true, store.FacebookExportNetwork: true, store.InstagramExportNetwork: true}

// IsContactNetwork reports whether network holds contact cards.
func IsContactNetwork(network string) bool {
	_, ok := contactNetworks[network]
	return ok
}

// Name and picture preference by network (people.md); networks not listed come after, by name.
var (
	nameOrder   = []string{"gmessages", "whatsapp", "telegram", "signal", "messenger"}
	avatarOrder = []string{"whatsapp", "telegram", "messenger", "gmessages"}
)

func rank(order []string, network string) int {
	if r, ok := contactNetworks[network]; ok {
		return -10 + r
	}
	for i, n := range order {
		if n == network {
			return i
		}
	}
	return len(order)
}

// Engine recomputes persons, thread classification and suggestions, and applies manual changes
// through the merge-op log. It is safe for concurrent use.
type Engine struct {
	// DiscoveryExcluded is supplied by the core after opening the store and Graph. It filters
	// automatic person suggestions without changing grouping or deliberate searches.
	DiscoveryExcluded func(context.Context) map[int64]bool
	AvatarIndex       *AvatarIndex
	// NearbyAlias returns the authenticated, reviewed alias for an exact nearby identity.
	NearbyAlias func(context.Context, int64, Ref, string) (string, bool, error)
	// AvatarAvailable checks whether the app can open a saved photo from its local blob store.
	AvatarAvailable func(string) bool
	s               *store.Store
	mu              sync.Mutex

	suggestions      []*Suggestion
	groupSuggestions []*GroupSuggestion
	// marketplaceOnly is swapped whole at each recomputation, so reading it never waits for one.
	marketplaceOnly atomic.Pointer[map[int64]bool]
	nameChoices     atomic.Pointer[map[int64]NameChoice]
	// logoTargets and domainPersons are the sender-logo lookups due and the persons per email
	// domain, as of the last recomputation (sender-logos.md).
	logoTargets    logos.Targets
	domainPersons  map[string]int
	domainPersonal map[string]int
	// personal holds the personal persons (sender-logos.md "The domain heuristic").
	personal map[int64]bool
}

// IsMarketplaceOnly reports whether every identity of a person is seen only in Marketplace chats,
// as of the last recomputation; such persons are kept out of the new-conversation contact list.
func (e *Engine) IsMarketplaceOnly(p *PersonSummary) bool {
	mp := e.marketplaceOnly.Load()
	if mp == nil || len(p.Identities) == 0 || len(*mp) == 0 {
		return false
	}
	for _, ii := range p.Identities {
		if !(*mp)[ii.ID] {
			return false
		}
	}
	return true
}

// NewEngine returns the people engine of a store.
func NewEngine(s *store.Store) *Engine {
	return &Engine{s: s}
}

// Change reports what a recomputation changed.
type Change struct {
	// Avatars contains existing people whose resolved picture changed in this recomputation.
	Avatars []int64
	// Persons is true when any person was created, removed, regrouped, renamed or re-pictured.
	Persons bool
	// Conversations lists the conversations whose thread changed.
	Conversations []int64
	// Activities is true when any activity's thread changed.
	Activities bool
	// SuggestionsChanged is true when the set of open suggestions changed.
	SuggestionsChanged bool
	// Identities and the phase durations, for the startup log.
	Identities                     int
	Load, Write, Classify, Suggest time.Duration
	// Threads and Groups split Classify: thread kinds, then merged groups and group suggestions.
	Threads, Groups time.Duration
}

// Empty reports whether nothing changed.
func (c *Change) Empty() bool {
	return c == nil || (!c.Persons && len(c.Conversations) == 0 && !c.Activities && !c.SuggestionsChanged)
}

type identRow struct {
	member
	Name, Avatar string
	// dirOnly is true for an identity known only from directories, searches or lookups: it has
	// provenance, none of it a chat, an email or a card, and it is in no conversation
	// (people.md "Tiers and directory identities").
	dirOnly bool
	// searchOnly is true for a dirOnly identity known only from live searches and lookups: a
	// search result the user tapped or looked up is still only a search result.
	searchOnly bool
	// relation is the strongest directory relation: 2 for friends, connections, contacts and
	// address-book entries, 1 for workspace members and correspondents, 0 for none. Search and
	// lookup provenance never counts.
	relation int
	// known is true when the user has a real relationship with the identity (people.md
	// "Suggestions"): a contact card, email provenance, a 1:1 or a group of at most
	// smallGroupMembers people with it, a chat from a network's chat list, or a directory friend,
	// connection or contact.
	known bool
	// handle is "<network>:<handle>" from the identity's extras, lowercased; social lists the
	// same keys for the social accounts of a GitHub profile (githubsocial.go).
	handle string
	// key is the canonical key the identity verifies about itself (people.md "Identifier
	// matching"), or "": a live handle or ID, or an imported record's own profile link or username.
	key    string
	social []socialRef
	// sharedCard lists the shared phone and email keys a contact card holds, and sharedLoose those
	// an identity holds that matched none of their cards by name (people.md "Shared numbers and
	// addresses"); both only ever suggest.
	sharedCard, sharedLoose []string
}

// socialRef is a canonical key an identity's text names (people.md "Identifier matching"): a
// GitHub profile's social links, or a contact card's websites and IM addresses.
type socialRef struct {
	key string
	// from is where the text came from: "github" or "card".
	from string
}

// smallGroupMembers is the largest group (counting the user) whose members count as people the
// user chats with (people.md "Suggestions").
const smallGroupMembers = 50

type snapshot struct {
	idents   []identRow
	members  []member
	byID     map[int64]int
	ops      []Op
	selfRefs map[Ref]bool
	// markedRefs are the identities the user marked as their own (people.md "Marking yourself");
	// Account login refs are tracked separately.
	markedRefs map[Ref]bool
	// marketplaceOnly holds the identities that take part only in Marketplace chats (people.md).
	marketplaceOnly map[int64]bool
	// photos are the chosen photos by preference scope (data-model.md "Chosen photo").
	photos map[string]store.PhotoPref
	// logos is the sender-logo state (sender-logos.md); its DomainPersons is filled by the plan.
	logos *logos.State
	// logoTargets are the lookups the plan found due.
	logoTargets logos.Targets
	// emailed holds the identities the user has sent an email to (to or cc).
	emailed map[int64]bool
	// personal holds the planned persons that are personal, by person ID.
	personal map[int64]bool
}

// onlyInMarketplace reports whether every identity of a person (member indexes) is seen only in
// Facebook Marketplace chats: a buyer or seller, not a contact.
func (s *snapshot) onlyInMarketplace(members []int) bool {
	if len(members) == 0 || len(s.marketplaceOnly) == 0 {
		return false
	}
	for _, i := range members {
		if !s.marketplaceOnly[s.idents[i].ID] {
			return false
		}
	}
	return true
}

// loadMarketplaceOnly finds the identities whose every conversation is a Marketplace thread.
func (e *Engine) loadMarketplaceOnly(ctx context.Context) (map[int64]bool, error) {
	rows, err := e.s.DB.QueryContext(ctx, `
		SELECT ci.identity_id FROM most_conversation_identity ci JOIN most_conversation c ON c.id = ci.conversation_id
		GROUP BY ci.identity_id HAVING SUM(c.thread_kind <> 'marketplace') = 0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

func (e *Engine) load(ctx context.Context) (*snapshot, error) {
	snap, err := e.loadSuggestionInputs(ctx)
	if err != nil {
		return nil, err
	}
	if snap.photos, err = e.s.PhotoChoices(ctx); err != nil {
		return nil, err
	}
	if snap.logos, err = loadLogoState(ctx, e.s); err != nil {
		return nil, err
	}
	if snap.emailed, err = loadEmailed(ctx, e.s.DB); err != nil {
		return nil, err
	}
	return snap, nil
}

func (e *Engine) loadSuggestionInputs(ctx context.Context) (*snapshot, error) {
	db := e.s.DB
	snap := &snapshot{byID: map[int64]int{}, selfRefs: map[Ref]bool{}}
	rows, err := db.QueryContext(ctx, `SELECT id, network, native_id, display_name, avatar FROM most_identity WHERE network<>'mux_archive' ORDER BY network, native_id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r identRow
		if err = rows.Scan(&r.ID, &r.Ref.Network, &r.Ref.NativeID, &r.Name, &r.Avatar); err != nil {
			rows.Close()
			return nil, err
		}
		snap.byID[r.ID] = len(snap.idents)
		snap.idents = append(snap.idents, r)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	rows, err = db.QueryContext(ctx, `SELECT identity_id, type, value FROM most_identity_key ORDER BY identity_id, type, value`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		var typ, value string
		if err = rows.Scan(&id, &typ, &value); err != nil {
			rows.Close()
			return nil, err
		}
		if typ == "kdeconnect" {
			// Certificate pins verify nearby devices and supply no person-matching evidence.
			continue
		}
		if typ == "email" && IsGitHubNoreply(value) {
			// GitHub no-reply addresses never link anyone (github.md "Matching").
			continue
		}
		if i, ok := snap.byID[id]; ok {
			snap.idents[i].Keys = append(snap.idents[i].Keys, matchKey(typ, value))
		}
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if err = loadProvenance(ctx, db, snap); err != nil {
		return nil, err
	}
	if err = loadSocial(ctx, db, snap); err != nil {
		return nil, err
	}
	splitSharedKeys(snap.idents)
	addNameKeys(snap.idents)
	addCardLinkKeys(snap.idents)
	addFacebookNameKeys(snap.idents)
	addInstagramHandleKeys(snap.idents)
	if err = addLinkedInArchiveKeys(ctx, db, snap); err != nil {
		return nil, err
	}
	if err = addLinkedInProfileLinks(ctx, db, snap); err != nil {
		return nil, err
	}
	if snap.ops, err = loadOps(ctx, db); err != nil {
		return nil, err
	}
	rows, err = db.QueryContext(ctx, `SELECT network, COALESCE(login_id, '') FROM most_account WHERE COALESCE(login_id, '') <> ''`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r Ref
		if err = rows.Scan(&r.Network, &r.NativeID); err != nil {
			rows.Close()
			return nil, err
		}
		snap.selfRefs[r] = true
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if snap.markedRefs, err = loadSelfMarks(ctx, db); err != nil {
		return nil, err
	}
	stripSelfCardKeys(snap)
	snap.members = make([]member, len(snap.idents))
	for i, identity := range snap.idents {
		snap.members[i] = identity.member
		ref := identity.Ref
		marked := snap.markedRefs[selfKey(ref.Network, ref.NativeID)]
		snap.members[i].Self = snap.selfRefs[ref] || marked
		snap.members[i].Marked = marked && !snap.selfRefs[ref]
	}
	return snap, nil
}

// loadProvenance marks directory-only and search-only identities and their relation strength.
func loadProvenance(ctx context.Context, db *sql.DB, snap *snapshot) error {
	// Identities the user shares a 1:1 or a small group with: conversations of at most
	// smallGroupMembers participants, counting the user, and groups of that size on an account's
	// roster (directory.md "Rosters").
	small := map[int64]bool{}
	crows, err := db.QueryContext(ctx, `
		SELECT DISTINCT ci.identity_id FROM most_conversation_identity ci
		WHERE ci.conversation_id IN (
			SELECT conversation_id FROM most_conversation_identity
			WHERE conversation_id NOT IN (`+store.RosterUnboundedConversations+`)
			GROUP BY conversation_id HAVING COUNT(*) <= ?)
		UNION SELECT identity_id FROM most_roster_member WHERE group_id IN (`+store.RosterSmallGroups+`)`,
		smallGroupMembers, smallGroupMembers, smallGroupMembers)
	if err != nil {
		return err
	}
	for crows.Next() {
		var id int64
		if err = crows.Scan(&id); err != nil {
			crows.Close()
			return err
		}
		small[id] = true
	}
	crows.Close()
	if err = crows.Err(); err != nil {
		return err
	}
	for i := range snap.idents {
		r := &snap.idents[i]
		r.known = small[r.ID] || IsContactNetwork(r.Ref.Network)
		if r.Ref.Network == store.GitHubNetwork {
			// An observed author can label historical items without qualifying as a contact.
			r.known, r.dirOnly = false, true
		}
	}

	// A first-degree connection the provider reported for a chat participant counts as a
	// connection (people.md "Tiers and directory identities").
	drows, err := db.QueryContext(ctx, `SELECT id FROM most_identity
		WHERE json_valid(extra) AND json_extract(extra, '$.`+store.ConnectionDegreeField+`') = 1`)
	if err != nil {
		return err
	}
	firstDegree := map[int64]bool{}
	for drows.Next() {
		var id int64
		if err = drows.Scan(&id); err != nil {
			drows.Close()
			return err
		}
		firstDegree[id] = true
	}
	drows.Close()
	if err = drows.Err(); err != nil {
		return err
	}
	defer func() {
		for i := range snap.idents {
			if r := &snap.idents[i]; firstDegree[r.ID] {
				r.relation, r.known = max(r.relation, 2), true
			}
		}
	}()

	rows, err := db.QueryContext(ctx, `
		SELECT src.identity_id,
			SUM(src.origin IN ('chat', 'email', 'card')),
			SUM(src.origin IN ('email', 'card')),
			SUM(src.origin NOT IN ('search', 'lookup')),
			SUM(src.origin='directory' AND src.relation='discussion'),
			MAX(CASE WHEN src.origin IN ('search', 'lookup') THEN 0
				WHEN src.relation IN ('friend', 'connection', 'contact', 'address_book', 'photo', 'collaborator', 'team') THEN 2
				WHEN src.relation IN ('member', 'correspondent', 'org_member') THEN 1 ELSE 0 END),
			EXISTS (SELECT 1 FROM most_conversation_identity ci WHERE ci.identity_id = src.identity_id),
			EXISTS (SELECT 1 FROM most_item_identity ii WHERE ii.identity_id = src.identity_id)
		FROM most_identity_source src GROUP BY src.identity_id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var strong, mailOrCard, nonLive, discussion, relation int
		var inConv, inItem bool
		if err = rows.Scan(&id, &strong, &mailOrCard, &nonLive, &discussion, &relation, &inConv, &inItem); err != nil {
			return err
		}
		i, ok := snap.byID[id]
		if !ok {
			continue
		}
		r := &snap.idents[i]
		if r.Ref.Network == store.GitHubNetwork {
			r.known = mailOrCard > 0 || discussion > 0
			r.dirOnly = !r.known
			r.searchOnly = nonLive == 0
			continue
		}
		r.relation = relation
		// Every conversation member gets chat provenance, so a chat only counts through the 1:1 or
		// small group above, or when it came from a network's own chat list (no conversation here).
		if mailOrCard > 0 || relation == 2 || (strong > 0 && !inConv) {
			r.known = true
		}
		// An identity that wrote or was addressed in an item (a GitHub thread author the people
		// pass also found) is engaged, not directory-only.
		if strong == 0 && !inConv && !inItem && !small[id] && !IsContactNetwork(r.Ref.Network) {
			r.dirOnly = true
			r.searchOnly = nonLive == 0
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	rows.Close()
	// An identity with no provenance at all, in no conversation and no item, is only an incidental
	// observation (a WhatsApp push name synced from a big group): a directory identity, never an
	// engaged person (people.md "Tiers and directory identities").
	orows, err := db.QueryContext(ctx, `SELECT i.id FROM most_identity i
		WHERE NOT EXISTS (SELECT 1 FROM most_identity_source src WHERE src.identity_id = i.id)
			AND NOT EXISTS (SELECT 1 FROM most_conversation_identity ci WHERE ci.identity_id = i.id)
			AND NOT EXISTS (SELECT 1 FROM most_item_identity ii WHERE ii.identity_id = i.id)
			AND NOT EXISTS (SELECT 1 FROM most_item it WHERE it.sender_identity_id = i.id)`)
	if err != nil {
		return err
	}
	defer orows.Close()
	for orows.Next() {
		var id int64
		if err = orows.Scan(&id); err != nil {
			return err
		}
		if i, ok := snap.byID[id]; ok && !IsContactNetwork(snap.idents[i].Ref.Network) && !snap.idents[i].known {
			snap.idents[i].dirOnly = true
		}
	}
	return orows.Err()
}

// nameKeyPrefix marks the match key of a unique full name shared with a contact card.
const nameKeyPrefix = "name:"

// fullName is a display name's comparable full name: at least two words, never a phone number.
func fullName(name string) string {
	if looksLikePhone(name) {
		return ""
	}
	words := strings.Fields(strings.Join(nameWordsAll(name), " "))
	if len(words) < 2 {
		return ""
	}
	return strings.Join(words, " ")
}

// addNameKeys gives a contact card and the chat or email identities whose full name equals the
// card's a shared name key, when the match is unique (people.md rule 3): the cards with the name are
// one person by their phone and email keys, and each network has one identity with the name outside
// that person. A network that already has an identity of the name in that person links only a
// keyless one (a WhatsApp privacy ID without its phone number), never a namesake with a number.
func addNameKeys(idents []identRow) {
	parent := make([]int, len(idents))
	for i := range parent {
		parent[i] = i
	}
	find := func(i int) int {
		for parent[i] != i {
			parent[i] = parent[parent[i]]
			i = parent[i]
		}
		return i
	}
	strong := func(i int) bool {
		for _, k := range idents[i].Keys {
			if strings.HasPrefix(k, "phone:") || strings.HasPrefix(k, "email:") {
				return true
			}
		}
		return false
	}
	holder := map[string]int{}
	for i := range idents {
		for _, k := range idents[i].Keys {
			if !strings.HasPrefix(k, "phone:") && !strings.HasPrefix(k, "email:") {
				continue
			}
			if j, ok := holder[k]; ok {
				if ri, rj := find(i), find(j); ri != rj {
					parent[ri] = rj
				}
			} else {
				holder[k] = i
			}
		}
	}
	cards := map[string][]int{}
	others := map[string]map[string][]int{} // name → network → identities
	for i := range idents {
		n := fullName(idents[i].Name)
		if n == "" {
			continue
		}
		if IsContactNetwork(idents[i].Ref.Network) {
			cards[n] = append(cards[n], i)
			continue
		}
		// A name-only network (Google Photos) is a name and nothing else: only ever suggested. So is
		// a GitHub identity known only from the people pass: GitHub names are free text
		// (github.md "Matching").
		ref := idents[i].Ref
		if nameOnlyNetworks[ref.Network] || store.IsLinkedInArchiveIdentity(ref.Network, ref.NativeID) ||
			ref.Network == store.GitHubNetwork || IsNearbyNetwork(ref.Network) {
			continue
		}
		if others[n] == nil {
			others[n] = map[string][]int{}
		}
		net := idents[i].Ref.Network
		others[n][net] = append(others[n][net], i)
	}
	for n, cs := range cards {
		if len(others[n]) == 0 {
			continue
		}
		// Duplicate cards (a SIM and a Google copy) that share a phone or email are one card here.
		root := find(cs[0])
		one := true
		for _, c := range cs[1:] {
			if find(c) != root {
				one = false
				break
			}
		}
		if !one {
			continue
		}
		// A network with two identities of the name outside the card's person links neither; other
		// networks still link.
		var linked []int
		for _, ids := range others[n] {
			var outside []int
			inside := false
			for _, i := range ids {
				if find(i) == root {
					inside = true
				} else {
					outside = append(outside, i)
				}
			}
			if len(outside) != 1 || (inside && strong(outside[0])) {
				continue
			}
			linked = append(linked, outside[0])
		}
		if len(linked) == 0 {
			continue
		}
		key := nameKeyPrefix + n
		idents[cs[0]].Keys = append(idents[cs[0]].Keys, key)
		for _, i := range linked {
			idents[i].Keys = append(idents[i].Keys, key)
		}
	}
}

// addFacebookNameKeys links a unique exact full name on Facebook and Messenger alone.
func addFacebookNameKeys(idents []identRow) {
	friends := map[string][]int{}
	messenger := map[string][]int{}
	for i, id := range idents {
		if id.Ref.Network != store.FacebookExportNetwork && id.Ref.Network != "messenger" {
			continue
		}
		n := strings.TrimSpace(id.Name)
		if fullName(n) == "" {
			continue
		}
		if id.Ref.Network == store.FacebookExportNetwork {
			if id.relation == 2 {
				friends[n] = append(friends[n], i)
			}
		} else {
			messenger[n] = append(messenger[n], i)
		}
	}
	for name, ids := range friends {
		matches := messenger[name]
		if len(ids) != 1 || len(matches) != 1 {
			continue
		}
		key := nameKeyPrefix + "facebook/" + name
		idents[ids[0]].Keys = append(idents[ids[0]].Keys, key)
		idents[matches[0]].Keys = append(idents[matches[0]].Keys, key)
	}
}

// addInstagramHandleKeys attaches export rows to a unique local Instagram identity.
// The provider's archive does not include the bridge's numeric identity IDs.
func addInstagramHandleKeys(idents []identRow) {
	live := map[string][]int{}
	imported := map[string][]int{}
	for i, id := range idents {
		_, username, hasHandle := strings.Cut(id.handle, ":")
		if !hasHandle || username == "" {
			continue
		}
		switch id.Ref.Network {
		case "instagram":
			live[username] = append(live[username], i)
		case store.InstagramExportNetwork:
			imported[username] = append(imported[username], i)
		}
	}
	for username, rows := range imported {
		matches := live[username]
		if len(matches) != 1 {
			continue
		}
		key := "instagram-export:" + username
		idents[matches[0]].Keys = append(idents[matches[0]].Keys, key)
		for _, i := range rows {
			idents[i].Keys = append(idents[i].Keys, key)
		}
	}
}

func loadOps(ctx context.Context, db *sql.DB) ([]Op, error) {
	rows, err := db.QueryContext(ctx, `SELECT op_id, ts, kind, args FROM most_merge_op ORDER BY ts, op_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ops []Op
	for rows.Next() {
		var op Op
		var args string
		if err = rows.Scan(&op.ID, &op.TS, &op.Kind, &args); err != nil {
			return nil, err
		}
		if json.Unmarshal([]byte(args), &op.Args) != nil {
			continue
		}
		for _, refs := range [][]Ref{op.Args.Identities, op.Args.Off, op.Args.From} {
			for i := range refs {
				refs[i] = normalizeArchiveRef(refs[i])
			}
		}
		if source := op.Args.NameSource; source != nil {
			*source = normalizeArchiveRef(*source)
		}
		ops = append(ops, op)
	}
	return ops, rows.Err()
}

// personPlan is the desired state of one person after grouping.
type personPlan struct {
	members    []int
	id         int64
	name       string
	avatar     string
	self       bool
	tier       string
	nameChoice NameChoice
}

// Person tiers (people.md "Tiers and directory identities").
const (
	TierEngaged   = "engaged"
	TierCard      = "card"
	TierDirectory = "directory"
)

// planTier is a person's tier from its members.
func planTier(snap *snapshot, members []int) string {
	card := false
	for _, i := range members {
		id := snap.idents[i]
		if IsContactNetwork(id.Ref.Network) {
			card = true
		} else if !id.dirOnly {
			return TierEngaged
		}
	}
	if card {
		return TierCard
	}
	return TierDirectory
}

// Recompute regroups every identity into persons, refreshes names and pictures, reclassifies every
// conversation's and activity's thread, and recomputes suggestions. It writes only what changed.
func (e *Engine) Recompute(ctx context.Context) (*Change, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.recomputeLocked(ctx)
}

func (e *Engine) recomputeLocked(ctx context.Context) (*Change, error) {
	t0 := time.Now()
	settings, err := e.s.SuggestionSettings(ctx)
	if err != nil {
		return nil, fmt.Errorf("suggestion settings: %w", err)
	}
	snap, err := e.load(ctx)
	if err != nil {
		return nil, fmt.Errorf("load people: %w", err)
	}
	tLoad := time.Since(t0)
	g := group(snap.members, snap.ops)
	plans, err := e.plan(ctx, snap, g)
	if err != nil {
		return nil, err
	}
	e.logoTargets, e.domainPersons, e.domainPersonal = snap.logoTargets, snap.logos.DomainPersons, snap.logos.DomainPersonal
	e.personal = snap.personal
	change := &Change{Identities: len(snap.idents)}
	t1 := time.Now()
	if change.Persons, err = e.writePersons(ctx, snap, g, plans, change); err != nil {
		return nil, fmt.Errorf("write persons: %w", err)
	}
	personOf := map[int64]int64{} // identity ID → person ID
	selfPersons := map[int64]bool{}
	nameChoices := map[int64]NameChoice{}
	for _, p := range plans {
		if p.nameChoice != (NameChoice{}) {
			nameChoices[p.id] = p.nameChoice
		}
		for _, i := range p.members {
			personOf[snap.idents[i].ID] = p.id
		}
		if p.self {
			selfPersons[p.id] = true
		}
	}
	if previous := e.nameChoices.Swap(&nameChoices); previous != nil && !maps.Equal(*previous, nameChoices) {
		change.Persons = true
	}
	mailChanged, err := e.syncMarkedMail(ctx, snap)
	if err != nil {
		return nil, fmt.Errorf("marked mail: %w", err)
	}
	change.Write = time.Since(t1)
	t1 = time.Now()
	tc := time.Now()
	if change.Conversations, change.Activities, err = e.classify(ctx, snap, plans, personOf, selfPersons); err != nil {
		return nil, fmt.Errorf("classify threads: %w", err)
	}
	tThreads := time.Since(tc)
	tc = time.Now()
	groupChanged, groupSugg, err := e.groupThreads(ctx, snap, personOf, selfPersons)
	tGroups := time.Since(tc)
	if err != nil {
		return nil, fmt.Errorf("merge groups: %w", err)
	}
	change.Conversations = append(change.Conversations, groupChanged...)
	change.Activities = change.Activities || mailChanged
	if snap.marketplaceOnly, err = e.loadMarketplaceOnly(ctx); err != nil {
		return nil, fmt.Errorf("marketplace identities: %w", err)
	}
	mp := snap.marketplaceOnly
	e.marketplaceOnly.Store(&mp)
	change.Classify = time.Since(t1)
	change.Threads = tThreads
	change.Groups = tGroups
	t1 = time.Now()
	var excluded map[int64]bool
	if e.DiscoveryExcluded != nil {
		excluded = e.DiscoveryExcluded(ctx)
	}
	sugg := e.suggest(ctx, snap, g, plans, excluded, settings.PeopleMode == store.PeopleSuggestionsStrict)
	change.Suggest = time.Since(t1)
	change.Load = tLoad
	change.SuggestionsChanged = !sameSuggestions(e.suggestions, sugg) || !sameGroupSuggestions(e.groupSuggestions, groupSugg)
	e.suggestions = sugg
	e.groupSuggestions = groupSugg
	return change, nil
}

// plan assigns each group a person ID (keeping the old ID of the person that held most of its
// identities), a name, a picture and the self flag.
func (e *Engine) plan(ctx context.Context, snap *snapshot, g *grouping) ([]*personPlan, error) {
	old := map[int64]int64{} // identity → old person
	oldSelf := map[int64]bool{}
	rows, err := e.s.DB.QueryContext(ctx, `SELECT pi.identity_id, pi.person_id, p.is_self
		FROM most_person_identity pi JOIN most_person p ON p.id = pi.person_id ORDER BY pi.identity_id, pi.person_id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var ident, person int64
		var self bool
		if err = rows.Scan(&ident, &person, &self); err != nil {
			rows.Close()
			return nil, err
		}
		oldSelf[person] = self
		if _, ok := old[ident]; !ok {
			old[ident] = person
		}
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}

	plans := make([]*personPlan, len(g.groups))
	type vote struct {
		group  int
		person int64
		count  int
		oldest int64 // the lowest identity row ID of the group that the old person held
	}
	var votes []vote
	for gi, ids := range g.groups {
		plans[gi] = &personPlan{members: ids}
		counts := map[int64]int{}
		oldest := map[int64]int64{}
		for _, i := range ids {
			ident := snap.idents[i].ID
			if p, ok := old[ident]; ok {
				counts[p]++
				if o, seen := oldest[p]; !seen || ident < o {
					oldest[p] = ident
				}
			}
		}
		for p, c := range counts {
			votes = append(votes, vote{gi, p, c, oldest[p]})
		}
	}
	sort.Slice(votes, func(i, j int) bool {
		a, b := votes[i], votes[j]
		if a.count != b.count {
			return a.count > b.count
		}
		// On a tie the person stays with its oldest identity, so a split-off identity that was
		// added later becomes the new person.
		if a.oldest != b.oldest {
			return a.oldest < b.oldest
		}
		if a.group != b.group {
			return a.group < b.group
		}
		return a.person < b.person
	})
	used := map[int64]bool{}
	for _, p := range plans {
		p.self = slices.ContainsFunc(p.members, func(i int) bool { return snap.members[i].Self })
		if p.self {
			var fallback int64
			for _, i := range p.members {
				id := old[snap.idents[i].ID]
				if id > 0 && (fallback == 0 || id < fallback) {
					fallback = id
				}
				if oldSelf[id] && (p.id == 0 || id < p.id) {
					p.id = id
				}
			}
			if p.id == 0 {
				p.id = fallback
			}
			used[p.id] = true
		}
	}
	for _, v := range votes {
		if plans[v.group].id == 0 && !used[v.person] {
			plans[v.group].id = v.person
			used[v.person] = true
		}
	}

	// The domain heuristic counts persons per email domain over the whole grouping
	// (sender-logos.md "The domain heuristic").
	addrs := make([][]string, len(plans))
	personal := make([]bool, len(plans))
	var personalAddrs [][]string
	snap.personal = map[int64]bool{}
	for gi, p := range plans {
		addrs[gi] = emailAddrs(snap, p.members)
		if personal[gi] = snap.isPersonal(p.members); personal[gi] {
			personalAddrs = append(personalAddrs, addrs[gi])
			snap.personal[p.id] = true
		}
	}
	snap.logos.DomainPersons = logos.CountDomainPersons(addrs)
	snap.logos.DomainPersonal = logos.CountDomainPersons(personalAddrs)
	snap.logoTargets = bimiTargets(snap.logos)
	checkedAvatars := map[string]bool{}
	available := func(uri string) bool {
		if uri == "" {
			return false
		}
		if e.AvatarAvailable == nil {
			return true
		}
		if ok, checked := checkedAvatars[uri]; checked {
			return ok
		}
		ok := e.AvatarAvailable(uri)
		checkedAvatars[uri] = ok
		return ok
	}
	for gi, p := range plans {
		p.name = pickName(snap, p.members)
		selection := g.renames[gi]
		if selection.source != nil {
			for _, i := range p.members {
				id := snap.idents[i]
				if id.Ref == *selection.source {
					if name := strings.TrimSpace(id.Name); name != "" {
						p.name = name
						p.nameChoice.IdentityID = id.ID
					}
					break
				}
			}
		} else if selection.custom != "" {
			p.name = selection.custom
			p.nameChoice.Custom = selection.custom
		}
		pl := snap.logos.ForPerson(addrs[gi], personal[gi])
		if pl.FaviconStatus == logos.FaviconEligible && !pl.FaviconRecipientOnly {
			snap.logoTargets.Favicon = append(snap.logoTargets.Favicon, pl.Domain)
		}
		pinned, pinnedAvatar := chosenAvatar(snap, p.members)
		if !available(pinnedAvatar) {
			pinnedAvatar = ""
		}
		p.avatar = logos.Pick(pinned, pinnedAvatar, pickAvatar(snap, p.members, available), pl, snap.logos.Settings)
		p.tier = planTier(snap, p.members)
	}
	return plans, nil
}

func pickName(snap *snapshot, ids []int) string {
	// people.md "Person name and picture": a card's name first, then the most complete name (most
	// words), then network order, then the longest; a name that is only a phone number comes last.
	type cand struct {
		name                string
		card, phone, device bool
		words, runes        int
		rank                int
	}
	better := func(a, b cand) bool {
		if a.device != b.device {
			return !a.device
		}
		if a.phone != b.phone {
			return !a.phone
		}
		if a.card != b.card {
			return a.card
		}
		if a.words != b.words {
			return a.words > b.words
		}
		if a.rank != b.rank {
			return a.rank < b.rank
		}
		return a.runes > b.runes
	}
	best, found := cand{}, false
	for _, i := range ids {
		id := snap.idents[i]
		name := strings.TrimSpace(id.Name)
		if name == "" {
			continue
		}
		c := cand{name: name, card: IsContactNetwork(id.Ref.Network), phone: looksLikePhone(name),
			device: snap.members[i].Marked && (id.Ref.Network == "kdeconnect" || id.Ref.Network == "localsend"),
			words:  len(strings.Fields(name)), runes: len([]rune(name)), rank: rank(nameOrder, id.Ref.Network)}
		if !found || better(c, best) {
			best, found = c, true
		}
	}
	if found {
		return best.name
	}
	for _, i := range ids {
		for _, k := range snap.idents[i].Keys {
			if v, ok := strings.CutPrefix(k, "phone:"); ok {
				return v
			}
		}
	}
	for _, i := range ids {
		for _, k := range snap.idents[i].Keys {
			if v, ok := strings.CutPrefix(k, "email:"); ok {
				return v
			}
		}
	}
	return ""
}

func pickAvatar(snap *snapshot, ids []int, available func(string) bool) string {
	best, bestRank := "", 1<<30
	for _, i := range ids {
		id := snap.idents[i]
		if id.Avatar == "" {
			continue
		}
		r := avatarRank(id.Ref.Network)
		if r < bestRank && available(id.Avatar) {
			best, bestRank = id.Avatar, r
		}
	}
	return best
}

func avatarRank(network string) int {
	switch network {
	// GitHub and Steam often use a logo or cartoon. Prefer other pictures.
	case "github":
		return len(avatarOrder) + 1
	case "steam":
		return len(avatarOrder) + 2
	default:
		return rank(avatarOrder, network)
	}
}

// ScopedAvatar picks a locally available photo from identities already filtered by the caller.
// Source-avatar references and the identity carrying a choice must both be eligible.
func ScopedAvatar(ids []*IdentityInfo, choices map[string]store.PhotoPref, available func(string) bool) string {
	var pinned *store.PhotoPref
	best, bestRank := "", 1<<30
	for _, id := range ids {
		if photo, ok := choices[store.PersonPinKey(id.Network, id.NativeID)]; ok && (pinned == nil || photo.UpdatedTS > pinned.UpdatedTS) {
			pinned = &photo
		}
		r := avatarRank(id.Network)
		if r < bestRank && id.Avatar != "" && available(id.Avatar) {
			best, bestRank = id.Avatar, r
		}
	}
	if pinned == nil {
		return best
	}
	if pinned.Choice.Logo == "initials" {
		return ""
	}
	if pinned.Choice.Blob != "" && available(pinned.Choice.Blob) {
		return pinned.Choice.Blob
	}
	if network, native, ok := store.PhotoIdentity(pinned.Choice.Identity); ok {
		for _, id := range ids {
			if id.Network == network && id.NativeID == native && id.Avatar != "" && available(id.Avatar) {
				return id.Avatar
			}
		}
	}
	return best
}

// chosenAvatar reads the person's chosen photo (people.md "Person name and picture"): the most
// recent choice on any member wins. It returns the pinned kind for logos.Pick: "" for Automatic,
// "photo" with the chosen identity's current picture or the user's own photo ("" when the identity
// has none or left the person), or a pinned logo kind.
func chosenAvatar(snap *snapshot, ids []int) (string, string) {
	var best *store.PhotoPref
	for _, i := range ids {
		r := snap.idents[i].Ref
		if pp, ok := snap.photos[store.PersonPinKey(r.Network, r.NativeID)]; ok && (best == nil || pp.UpdatedTS > best.UpdatedTS) {
			best = &pp
		}
	}
	if best == nil {
		return "", ""
	}
	if best.Choice.Logo != "" {
		return best.Choice.Logo, ""
	}
	if best.Choice.Blob != "" {
		return "photo", best.Choice.Blob
	}
	if network, native, ok := store.PhotoIdentity(best.Choice.Identity); ok {
		for _, i := range ids {
			id := snap.idents[i]
			if id.Ref.Network == network && id.Ref.NativeID == native && id.Avatar != "" {
				return "photo", id.Avatar
			}
		}
	}
	return "photo", ""
}

// looksLikePhone reports whether a display name is only a phone number.
func looksLikePhone(name string) bool {
	digits := 0
	for _, r := range name {
		switch {
		case r >= '0' && r <= '9':
			digits++
		case r == '+' || r == ' ' || r == '-' || r == '(' || r == ')' || r == '.':
		default:
			return false
		}
	}
	return digits >= 5
}

// writePersons applies the plan: new persons are inserted, changed ones updated, memberships moved
// and persons that no longer hold any identity deleted.
func (e *Engine) writePersons(ctx context.Context, snap *snapshot, g *grouping, plans []*personPlan, change *Change) (bool, error) {
	type personRow struct {
		name, avatar, tier string
		self               bool
	}
	existing := map[int64]personRow{}
	rows, err := e.s.DB.QueryContext(ctx, `SELECT id, display_name, avatar, is_self, tier FROM most_person p
		WHERE NOT EXISTS(SELECT 1 FROM most_archive_person a WHERE a.person_id=p.id AND a.synthetic=1)`)
	if err != nil {
		return false, err
	}
	for rows.Next() {
		var id int64
		var r personRow
		if err = rows.Scan(&id, &r.name, &r.avatar, &r.self, &r.tier); err != nil {
			rows.Close()
			return false, err
		}
		existing[id] = r
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return false, err
	}
	type link struct {
		person int64
		source string
	}
	links := map[int64][]link{}
	rows, err = e.s.DB.QueryContext(ctx, `SELECT identity_id, person_id, source FROM most_person_identity`)
	if err != nil {
		return false, err
	}
	for rows.Next() {
		var ident int64
		var l link
		if err = rows.Scan(&ident, &l.person, &l.source); err != nil {
			rows.Close()
			return false, err
		}
		links[ident] = append(links[ident], l)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return false, err
	}

	tx, err := e.s.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	changed := false
	keep := map[int64]bool{}
	for _, p := range plans {
		if p.id == 0 {
			res, err := tx.ExecContext(ctx, `INSERT INTO most_person (display_name, avatar, is_self, tier) VALUES (?, ?, ?, ?)`, p.name, p.avatar, p.self, p.tier)
			if err != nil {
				return false, err
			}
			p.id, _ = res.LastInsertId()
			changed = true
		} else if old := existing[p.id]; old.name != p.name || old.avatar != p.avatar || old.self != p.self || old.tier != p.tier {
			if old.avatar != p.avatar {
				change.Avatars = append(change.Avatars, p.id)
			}
			if old.name != p.name {
				if _, err = tx.ExecContext(ctx, `UPDATE most_person SET display_name = ? WHERE id = ?`, p.name, p.id); err != nil {
					return false, err
				}
			}
			if _, err = tx.ExecContext(ctx, `UPDATE most_person SET avatar = ?, is_self = ?, tier = ? WHERE id = ?`, p.avatar, p.self, p.tier, p.id); err != nil {
				return false, err
			}
			changed = true
		}
		keep[p.id] = true
		for _, i := range p.members {
			ident := snap.idents[i].ID
			source := "auto"
			if g.manual[i] {
				source = "manual"
			} else if g.contactLinked[i] {
				source = "contacts"
			}
			cur := links[ident]
			if len(cur) == 1 && cur[0].person == p.id && cur[0].source == source {
				continue
			}
			if _, err = tx.ExecContext(ctx, `DELETE FROM most_person_identity WHERE identity_id = ?`, ident); err != nil {
				return false, err
			}
			if _, err = tx.ExecContext(ctx, `INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, ?)`, p.id, ident, source); err != nil {
				return false, err
			}
			if len(cur) != 1 || cur[0].person != p.id {
				changed = true
			}
		}
	}
	for id := range existing {
		if !keep[id] {
			if _, err = tx.ExecContext(ctx, `DELETE FROM most_person WHERE id = ?`, id); err != nil {
				return false, err
			}
			changed = true
		}
	}
	return changed, tx.Commit()
}

// strongKey reports whether a match key is a phone or an email.
func strongKey(k string) bool {
	return strings.HasPrefix(k, "phone:") || strings.HasPrefix(k, "email:")
}

// sharedKeyPrefix marks the replacement keys of a shared phone or email.
const sharedKeyPrefix = "shared:"

// splitSharedKeys handles phones and emails on two or more contact cards whose names differ
// (people.md "Shared numbers and addresses"): the key joins nobody. An identity that carries it
// joins the one card of those with its full name; the rest stay together as one person of their
// own and are suggested with each card.
func splitSharedKeys(idents []identRow) {
	holders := map[string][]int{}
	for i := range idents {
		for _, k := range idents[i].Keys {
			if strongKey(k) {
				holders[k] = append(holders[k], i)
			}
		}
	}
	for k, ids := range holders {
		var cards []int
		names := map[string]bool{}
		for _, i := range ids {
			if IsContactNetwork(idents[i].Ref.Network) {
				cards = append(cards, i)
				if n := strings.Join(nameWordsAll(idents[i].Name), " "); n != "" {
					names[n] = true
				}
			}
		}
		if len(names) < 2 {
			continue
		}
		for _, i := range ids {
			idents[i].Keys = slices.DeleteFunc(idents[i].Keys, func(x string) bool { return x == k })
		}
		for _, c := range cards {
			idents[c].sharedCard = append(idents[c].sharedCard, k)
			if n := strings.Join(nameWordsAll(idents[c].Name), " "); n != "" {
				// Cards of one person under the same name still join through the key.
				idents[c].Keys = append(idents[c].Keys, sharedKeyPrefix+k+"#"+n)
			}
		}
		for _, i := range ids {
			if IsContactNetwork(idents[i].Ref.Network) {
				continue
			}
			if full := fullName(idents[i].Name); full != "" && names[full] {
				idents[i].Keys = append(idents[i].Keys, sharedKeyPrefix+k+"#"+full)
				continue
			}
			idents[i].Keys = append(idents[i].Keys, sharedKeyPrefix+k)
			idents[i].sharedLoose = append(idents[i].sharedLoose, k)
		}
	}
}

// stripSelfCardKeys keeps the user's own contact card from pulling others into the self person
// (people.md "Your own card"): a card that carries one of the user's own phones or emails keeps
// only those, so its home landline or family email joins nobody to the user.
func stripSelfCardKeys(snap *snapshot) {
	own := map[string]bool{}
	for _, id := range snap.idents {
		if snap.selfRefs[id.Ref] || snap.markedRefs[selfKey(id.Ref.Network, id.Ref.NativeID)] {
			for _, k := range id.Keys {
				if strongKey(k) {
					own[k] = true
				}
			}
		}
	}
	if len(own) == 0 {
		return
	}
	for i := range snap.idents {
		id := &snap.idents[i]
		if !IsContactNetwork(id.Ref.Network) || snap.markedRefs[selfKey(id.Ref.Network, id.Ref.NativeID)] {
			continue
		}
		mine := false
		for _, k := range id.Keys {
			if own[k] {
				mine = true
				break
			}
		}
		if mine {
			id.Keys = slices.DeleteFunc(id.Keys, func(k string) bool {
				return (strongKey(k) || strings.HasPrefix(k, sharedKeyPrefix)) && !own[k]
			})
		}
	}
}
