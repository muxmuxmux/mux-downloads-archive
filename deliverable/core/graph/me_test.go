package graph

import (
	"math"
	"testing"
	"time"
)

// TestNetworkMe: the user on the Graph page (graph.md "Show me", "Links to the user"): every self
// person is one user, never a node; the user is linked to the people drawn, weighed from the same
// evidence, once per item however many self addresses it holds; the links between people, their
// strengths and Connections do not change.
func TestNetworkMe(t *testing.T) {
	f := newFixture(t)
	me := f.person("Alice", "engaged", "whatsapp/me", "email/me@example.com")
	alias := f.person("Alice Alias", "engaged", "email/alias@example.com")
	bob := f.person("Bob", "engaged", "whatsapp/bob", "email/bob@example.com")
	carol := f.person("Carol", "engaged", "whatsapp/carol", "email/carol@example.com")
	eve := f.person("Eve", "engaged", "whatsapp/eve")
	if _, err := f.st.DB.Exec(`UPDATE most_person SET is_self = 1, avatar = CASE id WHEN ? THEN 'blob:alias' ELSE '' END WHERE id IN (?, ?)`,
		alias, me, alias); err != nil {
		t.Fatal(err)
	}
	f.group("Trip", "whatsapp/me", "whatsapp/bob", "whatsapp/carol")
	// Both of the user's addresses on one email: it counts once.
	f.email("Plans", "email/me@example.com", "email/alias@example.com", "email/bob@example.com", "email/carol@example.com")
	// One to one with Bob, by email: the chat, not a shared email.
	f.email("Just us", "email/alias@example.com", "email/bob@example.com")
	at := f.now.Add(-time.Hour)
	f.talk(bob, []time.Time{at, at.Add(time.Minute), at.Add(2 * time.Minute)}, func(int) bool { return false })
	// Eve has only the user: she is on the page only with the people with no link.
	f.talk(eve, []time.Time{at}, func(int) bool { return true })
	f.on()

	res, err := f.g.Network(f.ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range res.Nodes {
		if n.Person.ID == me || n.Person.ID == alias {
			t.Fatalf("a self person is a node: %+v", n)
		}
	}
	if len(res.Nodes) != 2 || len(res.Links) != 1 {
		t.Fatalf("people and their links: %+v %+v", res.Nodes, res.Links)
	}
	if res.Me == nil || res.Me.Person.ID != me || res.Me.Person.Avatar != "blob:alias" {
		t.Fatalf("the user: %+v", res.Me)
	}
	group := 1.0 // Two other people and the user make a group of three.
	want := map[int64]float64{bob: round1(group + 0.5 + 1), carol: round1(group + 0.5)}
	if len(res.Me.Links) != len(want) {
		t.Fatalf("one link per person: %+v", res.Me.Links)
	}
	for _, l := range res.Me.Links {
		if l.A != me || want[l.B] != l.Weight {
			t.Fatalf("link %+v, want %v", l, want)
		}
	}
	// The user's links change nothing about the people's own.
	if l := res.Links[0]; l.Weight != round1(group+0.5) {
		t.Fatalf("bob and carol: %+v", l)
	}
	cs, err := f.g.Connections(f.ctx, bob, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 1 || cs[0].Person.ID != carol {
		t.Fatalf("connections: %+v", cs)
	}

	all, err := f.g.NetworkWith(f.ctx, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	var eveLink *NetworkLink
	for i, l := range all.Me.Links {
		if l.B == eve {
			eveLink = &all.Me.Links[i]
		}
	}
	if len(all.Me.Links) != 3 || eveLink == nil || eveLink.Weight != round1(chatWeight(1)) {
		t.Fatalf("with the people with no link: %+v", all.Me.Links)
	}
}

// TestNetworkMeAbsent: with no self person there is no user.
func TestNetworkMeAbsent(t *testing.T) {
	f := newFixture(t)
	f.person("Bob", "engaged", "whatsapp/bob")
	f.person("Carol", "engaged", "whatsapp/carol")
	f.group("Trip", "whatsapp/bob", "whatsapp/carol")
	f.on()
	res, err := f.g.Network(f.ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if res.Me != nil || len(res.Nodes) != 2 {
		t.Fatalf("%+v", res)
	}
}

func TestChatWeight(t *testing.T) {
	for n, w := range map[int]float64{1: 0.5, 3: 1, 15: 2, 255: 4, 100000: 4} {
		if got := chatWeight(n); math.Abs(got-w) > 1e-9 {
			t.Errorf("chatWeight(%d) = %v, want %v", n, got, w)
		}
	}
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }

// TestNetworkMePhotos: a photo the user is tagged in links them to everyone in it, once however
// many of the user's names are tagged; a photo without the user does not.
func TestNetworkMePhotos(t *testing.T) {
	f := newFixture(t)
	me := f.person("Alice Ford", "engaged", "whatsapp/me", "gphotos/alice ford")
	old := f.person("Alice F", "engaged", "gphotos/alice f")
	bob := f.person("Bob Roe", "engaged", "whatsapp/bob", "gphotos/bob roe")
	f.person("Carol Diaz", "directory", "gphotos/carol diaz")
	if _, err := f.st.DB.Exec(`UPDATE most_person SET is_self = 1 WHERE id IN (?, ?)`, me, old); err != nil {
		t.Fatal(err)
	}
	f.photo("a", time.Date(2019, 7, 4, 12, 0, 0, 0, time.UTC), "Vienna", "alice ford", "alice f", "bob roe")
	f.photo("b", time.Date(2020, 7, 4, 12, 0, 0, 0, time.UTC), "Vienna", "bob roe", "carol diaz")
	f.on()
	res, err := f.g.Network(f.ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if res.Me == nil || len(res.Me.Links) != 1 || res.Me.Links[0].B != bob || res.Me.Links[0].Weight != round1(0.25) {
		t.Fatalf("%+v", res.Me)
	}
	if len(res.Nodes) != 2 {
		t.Fatalf("nodes %+v", res.Nodes)
	}
}
