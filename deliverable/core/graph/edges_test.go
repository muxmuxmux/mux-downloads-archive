package graph

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"most/core/store"
)

// group makes a group chat whose members are the persons' first identities.
func (f *fixture) group(title string, members ...string) {
	f.t.Helper()
	f.conv++
	_ = f.st.UpsertAccount(f.ctx, &store.Account{ID: "whatsapp:1", Kind: "chat", Network: "whatsapp"})
	cid, _, err := f.st.EnsureConversation(f.ctx, fmt.Sprintf("grp%d", f.conv), "whatsapp:1", "group")
	if err != nil {
		f.t.Fatal(err)
	}
	_ = f.st.SetConversationTitle(f.ctx, cid, title)
	for _, a := range members {
		network, native, _ := strings.Cut(a, "/")
		id, _, _ := f.st.EnsureIdentity(f.ctx, network, native, "")
		if err = f.st.AddConversationIdentity(f.ctx, cid, id); err != nil {
			f.t.Fatal(err)
		}
	}
}

// email makes an email item addressed to identities.
func (f *fixture) email(subject string, to ...string) {
	f.t.Helper()
	f.conv++
	_ = f.st.UpsertAccount(f.ctx, &store.Account{ID: "gmail:1", Kind: "email", Network: "gmail"})
	cid, _, _ := f.st.EnsureConversation(f.ctx, fmt.Sprintf("thr%d", f.conv), "gmail:1", "email_thread")
	it := &store.Item{AccountID: "gmail:1", ConversationID: cid, Kind: "email", NativeID: fmt.Sprintf("mail%d", f.conv),
		TS: f.now.Add(-24 * time.Hour).UnixMilli(), Summary: subject, FromMe: true}
	if _, err := f.st.InsertItem(f.ctx, it, false); err != nil {
		f.t.Fatal(err)
	}
	for _, a := range to {
		network, native, _ := strings.Cut(a, "/")
		id, _, _ := f.st.EnsureIdentity(f.ctx, network, native, "")
		_ = f.st.AddItemIdentity(f.ctx, it.ID, id, "to")
	}
}

// TestConnectionsAndCircles: shared groups, an introduction email and a shared employer link
// people; two dense groups form two named circles; the person in both is a bridge; Who do I know
// at finds the employer and the group.
func TestConnectionsAndCircles(t *testing.T) {
	f := newFixture(t)
	ids := map[string]int64{}
	for _, n := range []string{"Ana", "Ben", "Cid", "Dan", "Eva", "Fay", "Gus"} {
		ids[n] = f.person(n, "engaged", "whatsapp/"+n, "email/"+strings.ToLower(n)+"@x.com", "androidcontacts/device/"+n)
	}
	f.person("Stranger", "directory", "whatsapp/S")
	f.group("Climbing", "whatsapp/Ana", "whatsapp/Ben", "whatsapp/Cid", "whatsapp/Dan", "whatsapp/S")
	f.group("Climbing trip", "whatsapp/Ana", "whatsapp/Ben", "whatsapp/Cid")
	f.group("Work", "whatsapp/Dan", "whatsapp/Eva", "whatsapp/Fay", "whatsapp/Gus")
	f.group("Work lunch", "whatsapp/Eva", "whatsapp/Fay", "whatsapp/Gus")
	f.email("Intro: Ana meet Gus", "email/ana@x.com", "email/gus@x.com")
	f.on()
	f.ingest(ContactCard{NativeID: "device/Eva", Company: "Stripe, Inc."}, ContactCard{NativeID: "device/Fay", Company: "Stripe"})
	cs, err := f.g.Connections(f.ctx, ids["Ana"], 0)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]Connection{}
	for _, c := range cs {
		byName[c.Person.Name] = c
	}
	if c := byName["Ben"]; c.Line != "2 groups: Climbing, Climbing trip" {
		t.Fatalf("Ana–Ben %+v", c)
	}
	if c := byName["Gus"]; c.Line != "introduced by email · 1 email together" || len(c.Why) == 0 {
		t.Fatalf("Ana–Gus %+v", c)
	}
	if _, ok := byName["Stranger"]; ok {
		t.Fatal("directory person linked")
	}
	if c := mustConn(t, f, ids["Eva"], "Fay"); !strings.Contains(c.Line, "both at Stripe") {
		t.Fatalf("Eva–Fay %+v", c)
	}
	res, err := f.g.Circles(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Circles) != 2 {
		t.Fatalf("circles %+v", res.Circles)
	}
	names := []string{res.Circles[0].Name, res.Circles[1].Name}
	if !(contains(strings.Join(names, ","), "Climbing") && contains(strings.Join(names, ","), "Work")) {
		t.Fatalf("circle names %v", names)
	}
	bridged := false
	for _, b := range res.Bridges {
		bridged = bridged || b.Person.ID == ids["Dan"]
	}
	if !bridged {
		t.Fatalf("bridges %+v", res.Bridges)
	}
	who, _ := f.g.WhoAt(f.ctx, "stripe")
	if len(who) != 2 {
		t.Fatalf("who at stripe %+v", who)
	}
	who, _ = f.g.WhoAt(f.ctx, "climbing")
	if len(who) < 3 {
		t.Fatalf("who climbing %+v", who)
	}
}

func mustConn(t *testing.T, f *fixture, id int64, name string) Connection {
	cs, _ := f.g.Connections(f.ctx, id, 0)
	for _, c := range cs {
		if c.Person.Name == name {
			return c
		}
	}
	t.Fatalf("no connection to %s: %+v", name, cs)
	return Connection{}
}

// The Graph page's whole network: linked people with their circle, links among them, and a limit.
func TestNetwork(t *testing.T) {
	f := newFixture(t)
	ids := map[string]int64{}
	for _, n := range []string{"Ana", "Ben", "Cid", "Dan", "Eva", "Fay", "Gus"} {
		ids[n] = f.person(n, "engaged", "whatsapp/"+n, "email/"+strings.ToLower(n)+"@x.com")
	}
	f.person("Loner", "engaged", "whatsapp/L")
	f.group("Climbing", "whatsapp/Ana", "whatsapp/Ben", "whatsapp/Cid", "whatsapp/Dan")
	f.group("Climbing trip", "whatsapp/Ana", "whatsapp/Ben", "whatsapp/Cid")
	f.group("Work", "whatsapp/Dan", "whatsapp/Eva", "whatsapp/Fay", "whatsapp/Gus")
	f.group("Work lunch", "whatsapp/Eva", "whatsapp/Fay", "whatsapp/Gus")
	f.on()
	res, err := f.g.Network(f.ctx, -1)
	if err != nil {
		t.Fatal(err)
	}
	if res.Total != 7 || len(res.Nodes) != 7 {
		t.Fatalf("nodes %d total %d", len(res.Nodes), res.Total)
	}
	for _, circle := range res.Circles {
		var id int64
		err := f.st.DB.QueryRow(`SELECT id FROM most_conversation WHERE title = ?`, circle.Name).Scan(&id)
		if err != nil || circle.NameSource == nil || *circle.NameSource != (CircleNameSource{Kind: "group", ConversationID: id}) {
			t.Fatalf("circle %q has unexpected projected provenance %+v (%v)", circle.Name, circle.NameSource, err)
		}
	}
	circle := map[string]int64{}
	for _, n := range res.Nodes {
		if n.Person.Name == "Loner" {
			t.Fatal("a person with no links is on the graph")
		}
		circle[n.Person.Name] = n.Circle
	}
	if circle["Ana"] != circle["Ben"] || circle["Eva"] != circle["Fay"] || circle["Ana"] == circle["Eva"] {
		t.Fatalf("circles %v", circle)
	}
	weak := pairOf(ids["Dan"], ids["Eva"])
	fractional := false
	for _, l := range res.Links {
		if l.A >= l.B || l.Weight <= 0 {
			t.Fatalf("link %+v", l)
		}
		if l.A == weak.a && l.B == weak.b && l.Weight < 1 {
			fractional = true
		}
	}
	if !fractional {
		t.Fatal("network omitted the fractional link between Dan and Eva")
	}
	// Asked for, the people with no link come too, in their own circle and with no link.
	all, err := f.g.NetworkWith(f.ctx, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(all.Nodes) != 8 || all.Total != 7 || len(all.Links) != len(res.Links) {
		t.Fatalf("with unlinked: %d nodes, total %d, %d links", len(all.Nodes), all.Total, len(all.Links))
	}
	lone := all.Nodes[len(all.Nodes)-1]
	if lone.Person.Name != "Loner" || lone.Circle != UnlinkedCircle || lone.Strength != 0 {
		t.Fatalf("unlinked person %+v", lone)
	}
	if c := all.Circles[len(all.Circles)-1]; c.ID != UnlinkedCircle || c.Count != 1 || c.Name != "No links" {
		t.Fatalf("unlinked circle %+v", all.Circles)
	}
	// The plain network is cached apart and still leaves them out.
	if again, _ := f.g.Network(f.ctx, -1); len(again.Nodes) != 7 {
		t.Fatalf("plain network has %d", len(again.Nodes))
	}
	// A limit keeps the most connected people and only the links among them.
	small, err := f.g.Network(f.ctx, 3)
	if err != nil {
		t.Fatal(err)
	}
	in := map[int64]bool{}
	for _, n := range small.Nodes {
		in[n.Person.ID] = true
	}
	if len(small.Nodes) != 3 || small.Total != 7 {
		t.Fatalf("limited %d of %d", len(small.Nodes), small.Total)
	}
	for _, l := range small.Links {
		if !in[l.A] || !in[l.B] {
			t.Fatalf("link outside the limit %+v", l)
		}
	}
	if !in[ids["Dan"]] {
		t.Fatalf("the bridge between both circles is among the strongest: %+v", small.Nodes)
	}
}

func TestCircleNameSourceUsesTheWinningIdentity(t *testing.T) {
	n := &network{
		persons: map[int64]*Person{1: {ID: 1, Name: "Alice Example"}},
		groups: []groupInfo{
			{conversationID: 10, title: "Shared name", members: []int64{1, 2}},
			{conversationID: 20, title: "Shared name", members: []int64{1, 2, 3}},
		},
		orgs: map[string][]int64{"Example": {1, 2, 3}},
	}
	ids := []int64{1, 2, 3}
	name, source := circleName(n, ids, nil)
	if name != "Shared name" || source == nil || *source != (CircleNameSource{Kind: "group", ConversationID: 20}) {
		t.Fatalf("wrong group winner: %q %+v", name, source)
	}
	n.groups = nil
	name, source = circleName(n, ids, nil)
	if name != "Example" || source == nil || source.Kind != "employer" {
		t.Fatalf("wrong employer winner: %q %+v", name, source)
	}
	n.orgs = nil
	name, source = circleName(n, ids, nil)
	if name != "Alice's circle" || source == nil || *source != (CircleNameSource{Kind: "person", PersonID: 1}) {
		t.Fatalf("wrong fallback: %q %+v", name, source)
	}
}

func TestGroupLinksCountSelfOnce(t *testing.T) {
	f := newFixture(t)
	me := f.person("Me", "engaged", "whatsapp/me")
	if _, err := f.st.DB.Exec(`UPDATE most_person SET is_self = 1 WHERE id = ?`, me); err != nil {
		t.Fatal(err)
	}
	members := []string{"whatsapp/me"}
	var alice, bob int64
	for i := 1; i < maxGroupSize; i++ {
		member := fmt.Sprintf("Member %d", i)
		ref := fmt.Sprintf("whatsapp/member%d", i)
		id := f.person(member, "engaged", ref)
		members = append(members, ref)
		if i == 1 {
			alice = id
		} else if i == 2 {
			bob = id
		}
	}
	f.group("Workshop", members...)
	f.on()
	n, err := f.g.networkOf(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if e := n.edges[pairOf(alice, bob)]; e == nil || e.kinds[EdgeGroup] == nil {
		t.Fatal("a group with 49 peers and the user did not link its members")
	}
}

func TestPartialGroupChatUsesLinkedRosterSize(t *testing.T) {
	for _, size := range []int{0, maxGroupSize + 1} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			f := newFixture(t)
			alice := f.person("Alice", "engaged", "whatsapp/alice")
			bob := f.person("Bob", "engaged", "whatsapp/bob")
			f.group("Workshop", "whatsapp/alice", "whatsapp/bob")
			cid, _, err := f.st.ConversationIDByNativeID(f.ctx, "grp1")
			if err != nil || cid == 0 {
				t.Fatalf("conversation: id %d, err %v", cid, err)
			}
			if err := f.st.ApplyRoster(f.ctx, store.RosterRead{AccountID: "whatsapp:1", Now: f.now.UnixMilli(),
				Groups: []store.RosterGroup{{NativeID: "workshop", Size: size, ConversationID: cid}}}); err != nil {
				t.Fatal(err)
			}
			f.on()
			n, err := f.g.networkOf(f.ctx)
			if err != nil {
				t.Fatal(err)
			}
			if n.persons[alice] != nil || n.persons[bob] != nil || n.edges[pairOf(alice, bob)] != nil {
				t.Fatal("a partial group chat admitted its members or linked them as a small group")
			}
		})
	}
}

func TestGroupChatUsesCurrentCompleteRoster(t *testing.T) {
	f := newFixture(t)
	me := f.person("Me", "engaged", "whatsapp/me")
	if _, err := f.st.DB.Exec(`UPDATE most_person SET is_self = 1 WHERE id = ?`, me); err != nil {
		t.Fatal(err)
	}
	alice := f.person("Alice", "engaged", "whatsapp/alice")
	bob := f.person("Bob", "engaged", "whatsapp/bob")
	carol := f.person("Carol", "engaged", "whatsapp/carol")
	f.group("Workshop", "whatsapp/alice", "whatsapp/carol")
	cid, _, err := f.st.ConversationIDByNativeID(f.ctx, "grp1")
	if err != nil || cid == 0 {
		t.Fatalf("conversation: id %d, err %v", cid, err)
	}
	members, err := f.st.IdentityIDsByNative(f.ctx, "whatsapp", []string{"alice", "bob", "carol"})
	if err != nil || len(members) != 3 {
		t.Fatalf("fixture members: count %d, err %v", len(members), err)
	}
	for i, peer := range []string{"carol", "bob"} {
		read := store.RosterRead{AccountID: "whatsapp:1", Now: f.now.UnixMilli() + int64(i), Groups: []store.RosterGroup{{
			NativeID: "grp1", Size: 3, Complete: true, ConversationID: cid, Members: []int64{members["alice"], members[peer]},
		}}}
		if err := f.st.ApplyRoster(f.ctx, read); err != nil {
			t.Fatal(err)
		}
	}
	f.on()
	n, err := f.g.networkOf(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if e := n.edges[pairOf(alice, bob)]; e == nil || e.kinds[EdgeGroup] == nil {
		t.Fatal("current roster member missing from the chat's group edges")
	}
	if c := mustConn(t, f, alice, "Carol"); !strings.Contains(c.Line, fmt.Sprintf("(%d)", f.now.Year())) {
		t.Fatalf("the member who left should have only a historical group link: %+v", c)
	}
	if n.meEdges[bob] == nil || n.meEdges[carol] != nil {
		t.Fatal("the user should link only to current members of the group")
	}
}

func TestBulkMailDoesNotCreateGraphRelationships(t *testing.T) {
	f := newFixture(t)
	alice := f.person("Alice", "engaged", "email/alice@example.com")
	bob := f.person("Bob", "engaged", "email/bob@example.com")
	newsletter := f.person("Newsletter", "engaged", "email/news@example.com")
	f.email("Community newsletter", "email/alice@example.com", "email/bob@example.com")
	f.mail("news@example.com", "Monthly edition", "I moved to Vienna", f.now.Add(-24*time.Hour))
	if _, err := f.st.DB.Exec(`UPDATE most_item SET payload = json_set(payload, '$.bulk', 1) WHERE kind = 'email'`); err != nil {
		t.Fatal(err)
	}
	f.on()
	n, err := f.g.networkOf(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n.persons[newsletter] != nil || n.edges[pairOf(alice, bob)] != nil {
		t.Fatal("bulk mail contributed a person or shared mail edge")
	}
	if learned, err := f.g.ScanPass(f.ctx); err != nil || learned {
		t.Fatalf("bulk mail contributed facts from text: learned=%t, err=%v", learned, err)
	}
	f.email("Shared plan", "email/alice@example.com", "email/bob@example.com")
	f.g.MainChanged()
	if c := mustConn(t, f, alice, "Bob"); c.Line != "1 email together" {
		t.Fatalf("regular mail no longer establishes an edge: %+v", c)
	}
}
