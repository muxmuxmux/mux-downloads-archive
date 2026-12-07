package graph

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"most/core/graph/geo"
	"most/core/store"
)

// Connections (graph.md "Connections"): edges between the user's people from shared group chats,
// emails, meetings, employers and introductions, the circles they form, and bridges between them.

// Edge kinds.
const (
	EdgeGroup      = "group"
	EdgeThread     = "thread"
	EdgeMeeting    = "meeting"
	EdgeOrg        = "org"
	EdgeIntroduced = "introduced"
	// The user's own links only (graph.md "Links to the user").
	EdgeChat = "chat"
	EdgeCall = "call"
)

const (
	maxGroupSize   = 50
	maxEmailPeople = 20
	maxEvidence    = 5
	edgeTTL        = time.Hour
	minCircle      = 3
	maxConnections = 12
)

// EdgeKind is one kind of link between two people.
type EdgeKind struct {
	Kind     string   `json:"kind"`
	Weight   float64  `json:"weight"`
	Count    int      `json:"count"`
	Evidence []string `json:"evidence"`
	// Last is the newest piece of evidence's time, in Unix milliseconds, when the kind has one
	// (a photo link's newest photo).
	Last int64 `json:"last,omitempty"`
}

type edge struct {
	a, b     int64
	weight   float64
	kinds    map[string]*EdgeKind
	archived bool
}

func (e *edge) add(kind string, w float64, max float64, evidence string) {
	k := e.kinds[kind]
	if k == nil {
		k = &EdgeKind{Kind: kind}
		e.kinds[kind] = k
	}
	k.Count++
	before := k.Weight
	k.Weight = math.Min(max, k.Weight+w)
	e.weight += k.Weight - before
	if evidence != "" && len(k.Evidence) < maxEvidence {
		for _, x := range k.Evidence {
			if x == evidence {
				return
			}
		}
		k.Evidence = append(k.Evidence, evidence)
	}
}

// raise lifts a kind's count to count when that is more, with the weight w per item up to max: a
// second source of the same items, never added on top.
func (e *edge) raise(kind string, count int, w, max float64) {
	k := e.kinds[kind]
	if k == nil {
		k = &EdgeKind{Kind: kind}
		e.kinds[kind] = k
	}
	if count <= k.Count {
		return
	}
	k.Count = count
	if nw := math.Min(max, w*float64(count)); nw > k.Weight {
		e.weight += nw - k.Weight
		k.Weight = nw
	}
}

type pair struct{ a, b int64 }

func pairOf(x, y int64) pair {
	if x < y {
		return pair{x, y}
	}
	return pair{y, x}
}

// network is the computed edges, kept for an hour.
type network struct {
	at           time.Time
	gen          int64
	persons      map[int64]*Person
	steamFriends map[int64]bool
	edges        map[pair]*edge
	adj          map[int64][]*edge
	// groups are the group chats that link people: their title and members.
	groups []groupInfo
	orgs   map[string][]int64 // org name → persons
	// me is the user (every self person as one), with their links by the other person
	// (graph.md "Links to the user"); nil when there is no self person.
	me      *Person
	meEdges map[int64]*edge
	isSelf  map[int64]bool
}

// linkMe adds to the user's link with person [other] (graph.md "Links to the user").
func (n *network) linkMe(other int64, kind string, w, max float64, ev string) {
	if n.me == nil || n.persons[other] == nil {
		return
	}
	e := n.meEdges[other]
	if e == nil {
		e = &edge{a: n.me.ID, b: other, kinds: map[string]*EdgeKind{}}
		n.meEdges[other] = e
	}
	e.add(kind, w, max, ev)
}

// raiseMe lifts a kind of the user's link to other to count, as edge.raise.
func (n *network) raiseMe(other int64, kind string, count int, w, max float64) {
	if n.me == nil || n.persons[other] == nil || n.isSelf[other] {
		return
	}
	e := n.meEdges[other]
	if e == nil {
		e = &edge{a: n.me.ID, b: other, kinds: map[string]*EdgeKind{}}
		n.meEdges[other] = e
	}
	e.raise(kind, count, w, max)
}

// raiseHistoryMeetings adds the calendar history pass's counts as meeting edges and links.
func (g *Graph) raiseHistoryMeetings(ctx context.Context, n *network, since int64) error {
	pairs, err := g.mailPairCounts(ctx, since, true)
	if err != nil {
		return err
	}
	for k, count := range pairs {
		if k.a == k.b || n.persons[k.a] == nil || n.persons[k.b] == nil || n.isSelf[k.a] || n.isSelf[k.b] {
			continue
		}
		e := n.edges[k]
		if e == nil {
			e = &edge{a: k.a, b: k.b, kinds: map[string]*EdgeKind{}}
			n.edges[k] = e
		}
		e.raise(EdgeMeeting, count, 1, 4)
	}
	met, err := g.mailCorrespondentCounts(ctx, since, true)
	if err != nil {
		return err
	}
	for pid, count := range met {
		n.raiseMe(pid, EdgeMeeting, count, 1, 4)
	}
	return nil
}

// splitSelf reports whether any of [members] is a self person, and the others.
func (n *network) splitSelf(members []int64) (bool, []int64) {
	self := false
	var others []int64
	for _, m := range members {
		if n.isSelf[m] {
			self = true
		} else {
			others = append(others, m)
		}
	}
	return self, others
}

type groupInfo struct {
	conversationID int64
	title          string
	members        []int64
}

var (
	introSubject = regexp.MustCompile(`(?i)(^|\W)(intro|introduction|introducing|meet\s|connecting you|zozn[aá]menie|predstavujem)`)
)

type edgeCache struct {
	mu sync.Mutex
	n  *network
}

// networkOf computes (or returns the recent) edges.
func (g *Graph) networkOf(ctx context.Context) (*network, error) {
	return g.networkOfProfile(ctx, "")
}

func (g *Graph) networkOfProfile(ctx context.Context, profileID string) (*network, error) {
	g.edges.mu.Lock()
	defer g.edges.mu.Unlock()
	now := g.now()
	gen := g.gen.Load()
	if n := g.edges.n; profileID == "" && n != nil && n.gen == gen && now.Sub(n.at) < edgeTTL && !now.Before(n.at) {
		return n, nil
	}
	hidden, err := g.hiddenAnchors(ctx)
	if err != nil {
		return nil, err
	}
	n := &network{at: now, gen: gen, persons: map[int64]*Person{}, edges: map[pair]*edge{}, adj: map[int64][]*edge{},
		orgs: map[string][]int64{}, steamFriends: map[int64]bool{}, meEdges: map[int64]*edge{}, isSelf: map[int64]bool{}}
	main := store.New(g.main)
	known, err := main.GraphKnownPeople(ctx, profileID, g.SourceOn(ctx, SourceGitHub))
	if err != nil {
		return nil, err
	}
	rows, err := g.main.QueryContext(ctx, `SELECT DISTINCT pi.person_id FROM most_person_identity pi
        JOIN most_identity i ON i.id=pi.identity_id AND i.network='steam'
        JOIN most_identity_source src ON src.identity_id=i.id AND src.origin='directory' AND src.relation='friend'
        JOIN most_account a ON a.id=src.account_id AND a.network='steam'`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		n.steamFriends[id] = known[id]
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(known))
	for id := range known {
		ids = append(ids, id)
	}
	ps, err := g.loadPeople(ctx, ids, nil)
	if err != nil {
		return nil, err
	}
	if err = g.loadMe(ctx, n); err != nil {
		return nil, err
	}
	for id, p := range ps.byID {
		// The query above admits engaged and card people and network-specific directory entries.
		if known[id] && p != nil && !p.self && !p.hidden(hidden) {
			n.persons[id] = p
		}
	}
	link := func(x, y int64, kind string, w, max float64, ev string) {
		if x == y || n.persons[x] == nil || n.persons[y] == nil {
			return
		}
		k := pairOf(x, y)
		e := n.edges[k]
		if e == nil {
			e = &edge{a: k.a, b: k.b, kinds: map[string]*EdgeKind{}}
			n.edges[k] = e
		}
		e.add(kind, w, max, ev)
	}
	// Group chats the user has not archived, at most 50 members; a merged group counts once.
	if err = g.scanMembers(ctx, `WITH chats AS MATERIALIZED (
		SELECT c.id, COALESCE(c.thread_group_id, c.id) AS group_id, c.title, c.account_id
		FROM most_conversation c WHERE c.kind = 'group' AND c.id NOT IN (`+store.RosterUnboundedConversations+`)
		AND c.id NOT IN (SELECT conversation_id FROM most_roster_group WHERE conversation_id IS NOT NULL AND left_at IS NOT NULL)
		AND NOT EXISTS (SELECT 1 FROM most_archive a WHERE a.thread_key = 'conv:' || c.native_id AND a.archived = 1)
	), current_roster AS MATERIALIZED (
		SELECT chats.id AS conversation_id, MAX(gr.id) AS roster_id FROM most_roster_group gr
		JOIN chats ON chats.id = gr.conversation_id AND chats.account_id = gr.account_id
		WHERE gr.complete AND gr.left_at IS NULL
		GROUP BY chats.id
	), members AS (
		SELECT ci.conversation_id, ci.identity_id FROM chats
		JOIN most_conversation_identity ci ON ci.conversation_id = chats.id
		WHERE chats.id NOT IN (SELECT conversation_id FROM current_roster)
		UNION ALL
		SELECT cr.conversation_id, rm.identity_id FROM current_roster cr
		JOIN most_roster_member rm ON rm.group_id = cr.roster_id AND rm.left_at IS NULL
	)
	SELECT c.group_id, c.title, pi.person_id, c.id
	FROM chats c JOIN members m ON m.conversation_id = c.id
	JOIN most_person_identity pi ON pi.identity_id = m.identity_id
	ORDER BY 1, c.id, pi.person_id`, []any{maxGroupSize}, func(conversationID int64, title string, members []int64) {
		// The user is in every group chat they hold, whether represented by a ghost or not.
		_, others := n.splitSelf(members)
		size := len(others) + 1
		if size > maxGroupSize {
			return
		}
		w := 2 / math.Log2(float64(size)+1)
		for _, o := range others {
			n.linkMe(o, EdgeGroup, w, 99, title)
		}
		if len(others) < 2 {
			return
		}
		n.groups = append(n.groups, groupInfo{conversationID: conversationID, title: title, members: others})
		for i := range others {
			for j := i + 1; j < len(others); j++ {
				link(others[i], others[j], EdgeGroup, w, 99, title)
			}
		}
	}); err != nil {
		return nil, err
	}
	// Roster-only groups and historical membership in chats.
	if err = g.linkRosters(ctx, n, link); err != nil {
		return nil, err
	}
	since := now.AddDate(-historyYears, 0, 0).UnixMilli()
	// Emails addressed to people together, and introductions.
	if err = g.scanMembers(ctx, `SELECT it.id, it.summary, pi.person_id, it.id FROM most_item it
		JOIN most_item_identity ii ON ii.item_id = it.id JOIN most_person_identity pi ON pi.identity_id = ii.identity_id
		WHERE it.kind = 'email' AND it.relation_type = '' AND ii.role IN ('from', 'to', 'cc') AND it.ts >= ?
			AND NOT `+store.BulkMailItem+`
		ORDER BY 1`, []any{since}, func(_ int64, subject string, members []int64) {
		if len(members) < 2 || len(members) > maxEmailPeople {
			return
		}
		intro := introSubject.MatchString(subject)
		for i := range members {
			for j := i + 1; j < len(members); j++ {
				link(members[i], members[j], EdgeThread, 0.5, 3, subject)
				if intro {
					link(members[i], members[j], EdgeIntroduced, 1, 1, subject)
				}
			}
		}
		// The user is on every email they hold; one to one with the user is their chat.
		if _, others := n.splitSelf(members); len(others) >= 2 {
			for _, o := range others {
				n.linkMe(o, EdgeThread, 0.5, 3, subject)
			}
		}
	}); err != nil {
		return nil, err
	}
	// Emails the history pass counted from headers: the larger of the two counts per pair, so an
	// email normal sync also stored counts once (graph.md "Edge kinds").
	mailPairs, err := g.mailPairCounts(ctx, since, false)
	if err != nil {
		return nil, err
	}
	for k, count := range mailPairs {
		if k.a == k.b || n.persons[k.a] == nil || n.persons[k.b] == nil {
			continue
		}
		e := n.edges[k]
		if e == nil {
			e = &edge{a: k.a, b: k.b, kinds: map[string]*EdgeKind{}}
			n.edges[k] = e
		}
		e.raise(EdgeThread, count, 0.5, 3)
	}
	if g.SourceOn(ctx, SourceCalendar) {
		// Meetings: the same phone calendar event.
		if err = g.scanMembers(ctx, `SELECT it.id, it.summary, pi.person_id, it.id FROM most_item it
			JOIN most_item_identity ii ON ii.item_id = it.id JOIN most_person_identity pi ON pi.identity_id = ii.identity_id
			WHERE it.kind = 'event' AND it.relation_type = '' AND ii.role IN ('host', 'attendee') AND it.ts >= ?
				AND (NOT json_valid(it.payload) OR (COALESCE(json_extract(it.payload, '$.cancelled'), 0) = 0
					AND COALESCE(json_extract(it.payload, '$.self_status'), '') <> 'declined'))
			ORDER BY 1`, []any{since}, func(_ int64, title string, members []int64) {
			if len(members) > maxEmailPeople {
				return
			}
			// The user is at every event on their calendar.
			_, others := n.splitSelf(members)
			for _, o := range others {
				n.linkMe(o, EdgeMeeting, 1, 4, title)
			}
			if len(members) < 2 {
				return
			}
			for i := range members {
				for j := i + 1; j < len(members); j++ {
					link(members[i], members[j], EdgeMeeting, 1, 4, title)
				}
			}
		}); err != nil {
			return nil, err
		}
		// Events the history pass counted from the phone calendar: the larger of the two counts per
		// pair and per person, so an event also stored counts once (graph.md "Edge kinds").
		if err = g.raiseHistoryMeetings(ctx, n, since); err != nil {
			return nil, err
		}
	}
	// The user's own threads: messages, emails and calls.
	if err = g.linkMeThreads(ctx, n, since); err != nil {
		return nil, err
	}
	// Photos: tagged together in the same Google Photos photo.
	if err = g.linkPhotos(ctx, n, link); err != nil {
		return nil, err
	}
	if err = g.linkGitHub(ctx, n, profileID, link); err != nil {
		return nil, err
	}
	// Employers: the same org entity.
	if g.SourceOn(ctx, SourceContacts) {
		claims, err := g.activeClaims(ctx, []string{PredWorksAt}, nil)
		if err != nil {
			return nil, err
		}
		byOrg := map[string]map[int64]bool{}
		display := map[string]string{} // org key → the name first seen, shortest wins
		for _, c := range claims {
			p := ps.byAnchor[c.subject]
			if p == nil || n.persons[p.ID] == nil {
				continue
			}
			org := c.str("org")
			key := NormalizeOrg(org)
			if key == "" {
				continue
			}
			if byOrg[key] == nil {
				byOrg[key] = map[int64]bool{}
			}
			if d, ok := display[key]; !ok || len(org) < len(d) {
				display[key] = org
			}
			byOrg[key][p.ID] = true
		}
		for key, members := range byOrg {
			var ids []int64
			for id := range members {
				ids = append(ids, id)
			}
			sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
			n.orgs[display[key]] = ids
		}
		for org, members := range n.orgs {
			for i := range members {
				for j := i + 1; j < len(members); j++ {
					link(members[i], members[j], EdgeOrg, 1.5, 1.5, org)
				}
			}
		}
		// Family and households: card relations and shared card addresses.
		if err = g.linkFamily(ctx, n, ps, link); err != nil {
			return nil, err
		}
	}
	for _, e := range orderedEdges(n.edges) {
		n.adj[e.a] = append(n.adj[e.a], e)
		n.adj[e.b] = append(n.adj[e.b], e)
	}
	if profileID == "" {
		g.edges.n = n
	}
	return n, nil
}

// scanMembers reads (key, title, person, source ID) rows ordered by key and calls f once per key
// with the first row's title and source ID, and the distinct persons.
func (g *Graph) scanMembers(ctx context.Context, q string, args []any, f func(sourceID int64, title string, members []int64)) error {
	rows, err := g.main.QueryContext(ctx, q, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	var cur, sourceID int64 = -1, 0
	var title string
	var members []int64
	seen := map[int64]bool{}
	flush := func() {
		if cur >= 0 {
			f(sourceID, title, members)
		}
	}
	for rows.Next() {
		var key, pid, source int64
		var t string
		if err = rows.Scan(&key, &t, &pid, &source); err != nil {
			return err
		}
		if key != cur {
			flush()
			cur, sourceID, title, members, seen = key, source, t, nil, map[int64]bool{}
		}
		if !seen[pid] {
			seen[pid] = true
			members = append(members, pid)
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	flush()
	return nil
}

// Connection is one of a person's links, for the profile.
type Connection struct {
	Person Person               `json:"person"`
	Weight float64              `json:"weight"`
	Line   string               `json:"line"`
	Kinds  []EdgeKind           `json:"kinds"`
	Why    []Evidence           `json:"why"`
	Manual []ManualRelationship `json:"manual,omitempty"`
}

var kindOrderEdge = []string{EdgeFamily, EdgeHousehold, EdgeLabel, EdgeIntroduced, EdgeGroup, EdgeMeeting, EdgePhoto, EdgeOrg, EdgeThread, EdgeGHThread}

func describeEdge(e *edge) (string, []EdgeKind, []Evidence) {
	var parts []string
	var kinds []EdgeKind
	var why []Evidence
	plural := func(n int, one, many string) string {
		if n == 1 {
			return "1 " + one
		}
		return fmt.Sprintf("%d %s", n, many)
	}
	for _, kind := range kindOrderEdge {
		k := e.kinds[kind]
		if k == nil {
			continue
		}
		kinds = append(kinds, *k)
		switch kind {
		case EdgeGroup:
			parts = append(parts, plural(k.Count, "group", "groups")+": "+strings.Join(firstN(k.Evidence, 2), ", "))
			for _, ev := range k.Evidence {
				why = append(why, Evidence{Source: "groups", Label: "Both in the group '" + ev + "'"})
			}
		case EdgeThread:
			parts = append(parts, plural(k.Count, "email", "emails")+" together")
			for _, ev := range k.Evidence {
				why = append(why, Evidence{Source: "email", Label: "Both on the email '" + ev + "'"})
			}
		case EdgeMeeting:
			parts = append(parts, plural(k.Count, "meeting", "meetings"))
			for _, ev := range k.Evidence {
				why = append(why, Evidence{Source: SourceCalendar, Label: "Both at the event '" + ev + "'"})
			}
		case EdgePhoto:
			line := plural(k.Count, "photo", "photos") + " together"
			if k.Last > 0 {
				line += ", last in " + time.UnixMilli(k.Last).Format("Jan 2006")
			}
			parts = append(parts, line)
			for _, ev := range k.Evidence {
				why = append(why, Evidence{Source: SourceGPhotos, Label: "Together in your photos in " + ev})
			}
			if len(k.Evidence) == 0 {
				why = append(why, Evidence{Source: SourceGPhotos, Label: "Tagged together in your Google Photos"})
			}
		case EdgeOrg:
			parts = append(parts, "both at "+strings.Join(k.Evidence, ", "))
			for _, ev := range k.Evidence {
				why = append(why, Evidence{Source: SourceContacts, Label: "Both work at " + ev + " (their contact cards)"})
			}
		case EdgeFamily:
			parts = append(parts, "family")
			for _, ev := range k.Evidence {
				why = append(why, Evidence{Source: SourceContacts, Label: ev})
			}
		case EdgeHousehold:
			parts = append(parts, "same address")
			for _, ev := range k.Evidence {
				why = append(why, Evidence{Source: SourceContacts, Label: ev})
			}
		case EdgeLabel:
			parts = append(parts, "both labelled "+strings.Join(k.Evidence, ", "))
			for _, ev := range k.Evidence {
				why = append(why, Evidence{Source: SourceContacts, Label: "Both labelled " + ev + " in your contacts"})
			}
		case EdgeGHThread:
			line, ev := describeGitHub(k, plural)
			parts = append(parts, line)
			why = append(why, ev...)
		case EdgeIntroduced:
			parts = append(parts, "introduced by email")
			for _, ev := range k.Evidence {
				why = append(why, Evidence{Source: "email", Label: "Introduced on the email '" + ev + "'"})
			}
		}
	}
	return strings.Join(parts, " · "), kinds, why
}

func firstN(s []string, n int) []string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// Connections are a person's strongest links.
func (g *Graph) Connections(ctx context.Context, personID int64, limit int) ([]Connection, error) {
	if limit == 0 {
		limit = maxConnections
	}
	out := []Connection{}
	if g.State() != StateOn {
		return out, nil
	}
	n, err := g.networkOf(ctx)
	if err != nil {
		return nil, err
	}
	n = n.discoveryView(g.DiscoveryHidden(ctx))
	es := append([]*edge(nil), n.adj[personID]...)
	sort.SliceStable(es, func(i, j int) bool {
		if es[i].weight != es[j].weight {
			return es[i].weight > es[j].weight
		}
		return es[i].a+es[i].b < es[j].a+es[j].b
	})
	if limit > 0 {
		es = firstEdges(es, limit)
	}
	for _, e := range es {
		other := e.a
		if other == personID {
			other = e.b
		}
		line, kinds, why := describeEdge(e)
		out = append(out, Connection{Person: *n.persons[other], Weight: math.Round(e.weight*10) / 10, Line: line, Kinds: kinds, Why: why})
	}
	return out, nil
}

func firstEdges(es []*edge, n int) []*edge {
	if len(es) > n {
		return es[:n]
	}
	return es
}

// Circle is one cluster of linked people.
type Circle struct {
	Key     string   `json:"key"`
	Name    string   `json:"name"`
	Members []Person `json:"members"`
}

// Bridge is a person linked into several circles.
type Bridge struct {
	Person  Person   `json:"person"`
	Circles []string `json:"circles"`
}

// CirclesResult is the Circles screen.
type CirclesResult struct {
	State   string   `json:"state"`
	Circles []Circle `json:"circles"`
	Bridges []Bridge `json:"bridges"`
}

// Circles finds circles by greedy modularity merging, in a fixed order, and bridges between them.
func (g *Graph) Circles(ctx context.Context) (*CirclesResult, error) {
	res := &CirclesResult{State: g.State(), Circles: []Circle{}, Bridges: []Bridge{}}
	if res.State != StateOn {
		return res, nil
	}
	n, err := g.networkOf(ctx)
	if err != nil {
		return nil, err
	}
	var nodes []int64
	for id := range n.adj {
		nodes = append(nodes, id)
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i] < nodes[j] })
	label, err := communities(ctx, nodes, n.edges, 1)
	if err != nil {
		return nil, err
	}
	byLabel := map[int64][]int64{}
	for _, id := range nodes {
		byLabel[label[id]] = append(byLabel[label[id]], id)
	}
	strength := func(id int64) float64 {
		s := 0.0
		for _, e := range n.adj[id] {
			s += e.weight
		}
		return s
	}
	var labels []int64
	for l, members := range byLabel {
		if len(members) >= minCircle {
			labels = append(labels, l)
		}
	}
	sort.Slice(labels, func(i, j int) bool {
		if len(byLabel[labels[i]]) != len(byLabel[labels[j]]) {
			return len(byLabel[labels[i]]) > len(byLabel[labels[j]])
		}
		return labels[i] < labels[j]
	})
	names := map[int64]string{}
	hidden, _ := g.hiddenAnchors(ctx)
	hs, _, _ := g.homes(ctx, hidden)
	for _, l := range labels {
		members := byLabel[l]
		sort.SliceStable(members, func(i, j int) bool { return strength(members[i]) > strength(members[j]) })
		in := map[int64]bool{}
		for _, m := range members {
			in[m] = true
		}
		name, _ := circleName(n, members, hs)
		names[l] = name
		c := Circle{Key: fmt.Sprintf("circle:%s", n.persons[l].anchor()), Name: name}
		for _, m := range members {
			c.Members = append(c.Members, *n.persons[m])
		}
		res.Circles = append(res.Circles, c)
	}
	for _, id := range nodes {
		seen := map[int64]bool{}
		var circles []string
		for _, e := range n.adj[id] {
			other := e.a
			if other == id {
				other = e.b
			}
			l := label[other]
			if _, ok := names[l]; ok && !seen[l] {
				seen[l] = true
				circles = append(circles, names[l])
			}
		}
		if l := label[id]; names[l] != "" && !seen[l] {
			circles = append(circles, names[l])
		}
		if len(circles) >= 2 {
			sort.Strings(circles)
			res.Bridges = append(res.Bridges, Bridge{Person: *n.persons[id], Circles: circles})
		}
	}
	sort.SliceStable(res.Bridges, func(i, j int) bool { return len(res.Bridges[i].Circles) > len(res.Bridges[j].Circles) })
	return res, nil
}

func firstName(s string) string {
	if f := strings.Fields(s); len(f) > 0 {
		return f[0]
	}
	return s
}

// KnowAt is one answer of Who do I know at….
type KnowAt struct {
	Person Person `json:"person"`
	Reason string `json:"reason"`
}

// WhoAt answers Who do I know at…: employers, cities and group chat titles.
func (g *Graph) WhoAt(ctx context.Context, query string) ([]KnowAt, error) {
	out := []KnowAt{}
	q := geo.Fold(query)
	if g.State() != StateOn || q == "" {
		return out, nil
	}
	n, err := g.networkOf(ctx)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	add := func(id int64, reason string) {
		p := n.persons[id]
		if p == nil || seen[fmt.Sprint(id, reason)] {
			return
		}
		seen[fmt.Sprint(id, reason)] = true
		out = append(out, KnowAt{Person: *p, Reason: reason})
	}
	var orgs []string
	for org := range n.orgs {
		orgs = append(orgs, org)
	}
	sort.Strings(orgs)
	for _, org := range orgs {
		if strings.Contains(geo.Fold(org), q) {
			for _, id := range n.orgs[org] {
				add(id, "Works at "+org)
			}
		}
	}
	places, err := g.Places(ctx, query)
	if err != nil {
		return nil, err
	}
	for _, pl := range places.Places {
		for _, pp := range pl.People {
			add(pp.Person.ID, "Lives in "+pl.City)
		}
	}
	for _, gr := range n.groups {
		if strings.Contains(geo.Fold(gr.title), q) {
			for _, id := range gr.members {
				add(id, "In the group '"+gr.title+"'")
			}
		}
	}
	return out, nil
}

func orderedEdges(edges map[pair]*edge) []*edge {
	ordered := make([]*edge, 0, len(edges))
	for _, e := range edges {
		ordered = append(ordered, e)
	}
	sort.Slice(ordered, func(i, j int) bool {
		a, b := ordered[i], ordered[j]
		return a.a < b.a || (a.a == b.a && a.b < b.b)
	})
	return ordered
}

// communities clusters nodes by greedy modularity merging (Clauset–Newman–Moore): every node starts
// alone, and the two linked communities whose merge raises modularity most are merged until no
// merge raises it. Ties go to the lowest IDs, so the result is the same for the same data. It
// returns each node's community, named by its lowest member.
func communities(ctx context.Context, nodes []int64, edges map[pair]*edge, resolution float64) (map[int64]int64, error) {
	ordered := orderedEdges(edges)
	total := 0.0
	for _, e := range ordered {
		total += e.weight
	}
	label := map[int64]int64{}
	for _, id := range nodes {
		label[id] = id
	}
	if total == 0 {
		return label, nil
	}
	// e[i][j] is the share of edge weight between communities i and j; a[i] the share at i.
	ew := map[int64]map[int64]float64{}
	a := map[int64]float64{}
	for _, id := range nodes {
		ew[id] = map[int64]float64{}
	}
	for _, e := range ordered {
		w := e.weight / (2 * total)
		ew[e.a][e.b] += w
		ew[e.b][e.a] += w
		a[e.a] += w
		a[e.b] += w
	}
	members := map[int64][]int64{}
	for _, id := range nodes {
		members[id] = []int64{id}
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		bi, bj, best := int64(0), int64(0), 0.0
		for i, row := range ew {
			for j, w := range row {
				if j <= i {
					continue
				}
				dq := 2 * (w - resolution*a[i]*a[j])
				if dq > best || (dq == best && (i < bi || (i == bi && j < bj))) {
					bi, bj, best = i, j, dq
				}
			}
		}
		if best <= 1e-12 {
			break
		}
		// Merge bj into bi.
		for k, w := range ew[bj] {
			if k == bi {
				continue
			}
			ew[bi][k] += w
			ew[k][bi] += w
			delete(ew[k], bj)
		}
		delete(ew[bi], bj)
		delete(ew, bj)
		a[bi] += a[bj]
		delete(a, bj)
		members[bi] = append(members[bi], members[bj]...)
		delete(members, bj)
	}
	for root, ms := range members {
		low := root
		for _, m := range ms {
			if m < low {
				low = m
			}
		}
		for _, m := range ms {
			label[m] = low
		}
	}
	return label, nil
}

// NetworkNode is one person on the whole-network graph (graph.md "Graph page"), with what the
// page's filters need.
type NetworkNode struct {
	Person   Person  `json:"person"`
	Circle   int64   `json:"circle"`
	Strength float64 `json:"strength"`
	// Networks are the chat networks and email the person can be reached on (no address books).
	Networks    []string `json:"networks"`
	SteamFriend bool     `json:"steam_friend,omitempty"`
	// Tier is engaged (the user talks with them) or card (in the address book only).
	Tier        string `json:"tier"`
	Starred     bool   `json:"starred,omitempty"`
	CadenceDays int    `json:"cadence_days,omitempty"`
	City        string `json:"city,omitempty"`
	Country     string `json:"country,omitempty"`
	// Profiles are the profiles the person is in; the API fills them in.
	Profiles []string `json:"profiles"`
	// AccountIDs contains the node's exact source account memberships, added by the API.
	AccountIDs []string `json:"account_ids,omitempty"`
	// LinkedInImportOwners identifies the accounts whose imports include the person.
	LinkedInImportOwners []string `json:"-"`
}

// NetworkLink is one link between two people on the whole-network graph.
type NetworkLink struct {
	A        int64   `json:"a"`
	B        int64   `json:"b"`
	Weight   float64 `json:"weight"`
	Manual   bool    `json:"manual,omitempty"`
	Archived bool    `json:"archived,omitempty"`
}

// CircleNameSource identifies the source selected by the naming algorithm.
type CircleNameSource struct {
	Kind           string `json:"kind"`
	ConversationID int64  `json:"conversation_id,omitempty"`
	PersonID       int64  `json:"person_id,omitempty"`
}

// CircleGroupRoute is the live destination and its eligible profiles, added by the API.
type CircleGroupRoute struct {
	Merged   bool     `json:"merged"`
	Profiles []string `json:"profiles"`
}

// NetworkCircle is one circle on the page, for its legend and filter.
type NetworkCircle struct {
	ID         int64             `json:"id"`
	Name       string            `json:"name"`
	Count      int               `json:"count"`
	NameSource *CircleNameSource `json:"name_source,omitempty"`
	GroupRoute *CircleGroupRoute `json:"group_route,omitempty"`
}

// NetworkAccount identifies an account represented by people in this Graph result.
type NetworkAccount struct {
	ID      string `json:"id"`
	Network string `json:"network"`
	Name    string `json:"name,omitempty"`
}

// NetworkResult contains the people, their circles, and the links between them.
type NetworkResult struct {
	State    string           `json:"state"`
	Nodes    []NetworkNode    `json:"nodes"`
	Links    []NetworkLink    `json:"links"`
	Circles  []NetworkCircle  `json:"circles"`
	Accounts []NetworkAccount `json:"accounts,omitempty"`
	// Total reports eligible people before the bound on linked nodes, along with the
	// directory-only people included by this view.
	Total int `json:"total"`
	// Me is the user and their links to the people in Nodes, for the page's Show me; absent
	// without a self person.
	Me *NetworkMe `json:"me,omitempty"`
}

type networkCacheKey struct {
	limit    int
	unlinked bool
}

type networkCache struct {
	gen      int64
	at       time.Time
	excluded map[int64]bool
	res      *NetworkResult
}

// UnlinkedCircle is the circle of the people with no link, when the network includes them.
const UnlinkedCircle = -1

// addressBooks are identity networks that are not ways to reach someone.
var addressBooks = map[string]bool{"androidcontacts": true, "maccontacts": true}

// Network is the whole graph for the Graph page: everyone with a link (or the [limit] most
// connected, limit > 0) and every link between them, each person tagged with their circle and what
// the page's filters need. It is kept until Graph's data changes, for 10 minutes at most.
func (g *Graph) Network(ctx context.Context, limit int) (*NetworkResult, error) {
	return g.NetworkWith(ctx, limit, false)
}

// NetworkWith is Network that, with [unlinked], also has the people with no link at all (after the
// linked ones, outside the limit), in the circle UnlinkedCircle, for Show people with no links
// (graph.md "Graph page"). They come from the same people Network already loads.
func (g *Graph) NetworkWith(ctx context.Context, limit int, unlinked bool) (*NetworkResult, error) {
	return g.NetworkWithProfile(ctx, limit, unlinked, "")
}

// NetworkWithProfile applies account evidence before node ranking and rendering.
func (g *Graph) NetworkWithProfile(ctx context.Context, limit int, unlinked bool, profileID string) (*NetworkResult, error) {
	return g.NetworkWithCircleSize(ctx, limit, unlinked, profileID, 0)
}

const circleSizeLimit = 20

// Each four steps double or halve the modularity resolution.
func circleResolution(size int) float64 {
	return math.Exp2(-float64(size) / 4)
}

// NetworkWithCircleSize changes the resolution of inferred circles on this Graph page.
func (g *Graph) NetworkWithCircleSize(ctx context.Context, limit int, unlinked bool, profileID string, circleSize int) (*NetworkResult, error) {
	if circleSize < -circleSizeLimit || circleSize > circleSizeLimit {
		return nil, errors.New("circle size must be between -20 and 20")
	}
	archiveProfile := profileID
	if profileID == store.EverythingProfile {
		profileID = ""
	}
	if limit < 0 {
		limit = 0
	}
	res := &NetworkResult{State: g.State(), Nodes: []NetworkNode{}, Links: []NetworkLink{}, Circles: []NetworkCircle{}}
	if res.State != StateOn {
		return res, nil
	}
	gen := g.gen.Load()
	excluded := g.DiscoveryHidden(ctx)
	g.netMu.Lock()
	defer g.netMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	key := networkCacheKey{limit: limit, unlinked: unlinked}
	cacheable := archiveProfile == "" && circleSize == 0
	if c := g.netU[key]; cacheable && c != nil && c.gen == gen && maps.Equal(c.excluded, excluded) && g.now().Sub(c.at) < 10*time.Minute {
		return c.res, nil
	}
	n, err := g.networkOfProfile(ctx, profileID)
	if err != nil {
		return nil, err
	}
	n = n.discoveryView(excluded)
	hidden, err := g.hiddenAnchors(ctx)
	if err != nil {
		return nil, err
	}
	var linkedInOwners map[int64][]string
	if unlinked {
		n, linkedInOwners, err = g.withLinkedInImports(ctx, n, hidden, excluded, profileID)
		if err != nil {
			return nil, err
		}
	}
	archive, err := g.archiveProjection(ctx, archiveProfile, hidden, excluded)
	if err != nil {
		return nil, err
	}
	n = withArchiveNetwork(n, archive)
	var ids []int64
	strength := map[int64]float64{}
	for id, es := range n.adj {
		if n.persons[id] == nil || len(es) == 0 {
			continue
		}
		s := 0.0
		for _, e := range es {
			s += e.weight
		}
		strength[id] = s
		ids = append(ids, id)
	}
	res.Total = len(ids)
	sort.Slice(ids, func(i, j int) bool {
		if strength[ids[i]] != strength[ids[j]] {
			return strength[ids[i]] > strength[ids[j]]
		}
		return ids[i] < ids[j]
	})
	if limit > 0 && len(ids) > limit {
		ids = ids[:limit]
	}
	in := map[int64]bool{}
	for _, id := range ids {
		in[id] = true
	}
	sorted := append([]int64(nil), ids...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	// Circles are found among the people shown, so a limit never leaves a link to someone missing.
	sub := map[pair]*edge{}
	for k, e := range n.edges {
		if in[e.a] && in[e.b] {
			sub[k] = e
		}
	}
	label, err := communities(ctx, sorted, sub, circleResolution(circleSize))
	if err != nil {
		return nil, err
	}
	var lone []int64
	for id, p := range n.persons {
		if p != nil && len(n.adj[id]) == 0 && (unlinked || n.steamFriends[id] || p.Archived) {
			lone = append(lone, id)
			if n.steamFriends[id] || len(linkedInOwners[id]) > 0 || p.Archived {
				res.Total++
			}
		}
	}
	sort.Slice(lone, func(i, j int) bool { return lone[i] < lone[j] })
	for _, id := range lone {
		label[id] = UnlinkedCircle
		ids = append(ids, id)
	}

	keeps, err := g.keeps(ctx)
	if err != nil {
		return nil, err
	}
	hs, _, err := g.homes(ctx, hidden)
	if err != nil {
		return nil, err
	}
	home := map[int64]home{}
	for _, h := range hs {
		if _, ok := home[h.person.ID]; !ok {
			home[h.person.ID] = h
		}
	}
	byCircle := map[int64][]int64{}
	for _, id := range ids {
		p := n.persons[id]
		node := networkNodeOf(p, label[id], math.Round(strength[id]*10)/10)
		node.SteamFriend = n.steamFriends[id]
		node.LinkedInImportOwners = linkedInOwners[id]
		if archive != nil {
			node.Profiles = append(node.Profiles, archive.profiles[id]...)
			if loc := archive.locations[id]; loc != nil {
				node.City, node.Country = loc.Place.Label, loc.Place.Country
			}
		}
		k := keepOf(p, keeps)
		node.Starred, node.CadenceDays = k.Starred, k.CadenceDays
		if h, ok := home[id]; ok {
			node.City, node.Country = h.place.Name, h.place.Country
		}
		res.Nodes = append(res.Nodes, node)
		byCircle[label[id]] = append(byCircle[label[id]], id)
	}
	for l, members := range byCircle {
		circle := NetworkCircle{ID: l, Name: "No links", Count: len(members)}
		if l != UnlinkedCircle {
			circle.Name, circle.NameSource = circleName(n, members, hs)
		}
		res.Circles = append(res.Circles, circle)
	}
	sortNetworkCircles(res.Circles)
	for _, e := range sub {
		res.Links = append(res.Links, NetworkLink{A: e.a, B: e.b, Weight: math.Round(e.weight*10) / 10, Archived: e.archived})
	}
	sort.Slice(res.Links, func(i, j int) bool {
		if res.Links[i].A != res.Links[j].A {
			return res.Links[i].A < res.Links[j].A
		}
		return res.Links[i].B < res.Links[j].B
	})
	drawn := map[int64]bool{}
	for _, id := range ids {
		drawn[id] = true
	}
	res.Me = networkMe(n, drawn)
	if cacheable {
		if g.netU == nil {
			g.netU = map[networkCacheKey]*networkCache{}
		}
		g.netU[key] = &networkCache{gen: gen, at: g.now(), excluded: excluded, res: res}
	}
	return res, nil
}

func sortNetworkCircles(circles []NetworkCircle) {
	sort.Slice(circles, func(i, j int) bool {
		if circles[i].Count != circles[j].Count {
			return circles[i].Count > circles[j].Count
		}
		return circles[i].ID < circles[j].ID
	})
}

func networkNodeOf(p *Person, circle int64, strength float64) NetworkNode {
	node := NetworkNode{Person: *p, Circle: circle, Strength: strength, Tier: p.tier,
		Networks: []string{}, Profiles: []string{}}
	seen := map[string]bool{}
	for _, anchor := range p.anchors {
		network, _, _ := strings.Cut(anchor, "/")
		if addressBooks[network] || seen[network] {
			continue
		}
		seen[network] = true
		node.Networks = append(node.Networks, network)
	}
	sort.Strings(node.Networks)
	return node
}

// circleName names a circle after the group chat that links the most of its members, else their
// most common employer, else their most common city, else its first member (graph.md "Circles").
func circleName(n *network, members []int64, hs []home) (string, *CircleNameSource) {
	in := map[int64]bool{}
	for _, m := range members {
		in[m] = true
	}
	name := ""
	var source *CircleNameSource
	bestN := 1
	for _, gr := range n.groups {
		c := 0
		for _, m := range gr.members {
			if in[m] {
				c++
			}
		}
		if c > bestN && gr.title != "" {
			name, bestN = gr.title, c
			source = &CircleNameSource{Kind: "group", ConversationID: gr.conversationID}
		}
	}
	if name == "" {
		bestN = 1
		for org, ms := range n.orgs {
			c := 0
			for _, m := range ms {
				if in[m] {
					c++
				}
			}
			if c > bestN || (c == bestN && c > 1 && org < name) {
				name, bestN = org, c
				source = &CircleNameSource{Kind: "employer"}
			}
		}
	}
	if name == "" {
		count := map[string]int{}
		for _, h := range hs {
			if in[h.person.ID] {
				count[h.place.Name]++
			}
		}
		bestN = 1
		for city, c := range count {
			if c > bestN || (c == bestN && c > 1 && city < name) {
				name, bestN = city, c
				source = &CircleNameSource{Kind: "city"}
			}
		}
	}
	if name == "" && len(members) > 0 && n.persons[members[0]] != nil {
		name = firstName(n.persons[members[0]].Name) + "'s circle"
		source = &CircleNameSource{Kind: "person", PersonID: members[0]}
	}
	return name, source
}
