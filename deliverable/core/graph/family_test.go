package graph

import (
	"strings"
	"testing"

	"most/core/store"
)

// cardDetails names a card identity and stores its relations.
func (f *fixture) cardDetails(native, name string, relations ...store.ContactDetailValue) {
	f.t.Helper()
	id, _, err := f.st.EnsureIdentity(f.ctx, "androidcontacts", native, "")
	if err != nil {
		f.t.Fatal(err)
	}
	if _, err = f.st.DB.Exec(`UPDATE most_identity SET display_name = ? WHERE id = ?`, name, id); err != nil {
		f.t.Fatal(err)
	}
	if len(relations) > 0 {
		if err = f.st.SetIdentityExtraField(f.ctx, id, store.DeviceContactDetailsField, relations); err != nil {
			f.t.Fatal(err)
		}
	}
}

func rel(label, value string) store.ContactDetailValue {
	return store.ContactDetailValue{Kind: "relationship", Label: label, Value: value}
}

// A relation on a card that names exactly one other person links them as family; a relation
// naming two different people links nobody.
func TestFamilyFromCardRelations(t *testing.T) {
	f := newFixture(t)
	alice := f.person("Alice Novak", "card", "androidcontacts/device/alice")
	bob := f.person("Bob Novak", "card", "androidcontacts/device/bob")
	f.person("Carol Kral", "card", "androidcontacts/device/carol1")
	f.person("Carol Kral", "card", "androidcontacts/device/carol2")
	f.cardDetails("device/alice", "Alice Novak", rel("Spouse", "Bob Novák"), rel("Sister", "Carol Kral"))
	f.cardDetails("device/bob", "Bob Novak")
	f.cardDetails("device/carol1", "Carol Kral")
	f.cardDetails("device/carol2", "Carol Kral")
	f.on()
	c := mustConn(t, f, alice, "Bob Novak")
	if c.Line != "family" || len(c.Why) != 1 || c.Why[0].Label != "Spouse on Alice Novak's contact card" {
		t.Fatalf("Alice–Bob %+v", c)
	}
	cs, err := f.g.Connections(f.ctx, alice, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cs {
		if c.Person.Name == "Carol Kral" {
			t.Fatalf("ambiguous relation linked: %+v", c)
		}
	}
	_ = bob
}

// People whose cards carry the same street address are a household; a city alone is not, and an
// address shared by more than eight people links nobody.
func TestHouseholdFromCardAddresses(t *testing.T) {
	f := newFixture(t)
	ids := map[string]int64{}
	for _, n := range []string{"Ana", "Ben", "Cid"} {
		ids[n] = f.person(n, "card", "androidcontacts/device/"+n)
	}
	var office []ContactCard
	var firstOffice int64
	for i := 0; i < 9; i++ {
		n := string(rune('P'+i)) + "o"
		if id := f.person(n, "card", "androidcontacts/device/"+n); i == 0 {
			firstOffice = id
		}
		office = append(office, ContactCard{NativeID: "device/" + n, Addresses: []CardAddress{{Formatted: "1 Office Park, Bratislava", City: "Bratislava"}}})
	}
	f.on()
	home := []CardAddress{{Formatted: "12 Example Street, Bratislava, Slovakia", City: "Bratislava", Country: "Slovakia"}}
	f.ingest(append(office,
		ContactCard{NativeID: "device/Ana", Addresses: home},
		ContactCard{NativeID: "device/Ben", Addresses: []CardAddress{{Formatted: "12  example street,\nBratislava, Slovakia", City: "Bratislava", Country: "Slovakia"}}},
		ContactCard{NativeID: "device/Cid", Addresses: []CardAddress{{Formatted: "Bratislava, Slovakia", City: "Bratislava", Country: "Slovakia"}}})...)
	c := mustConn(t, f, ids["Ana"], "Ben")
	if !strings.Contains(c.Line, "same address") || c.Why[0].Label != "Same address on their contact cards: 12 Example Street" {
		t.Fatalf("Ana–Ben %+v", c)
	}
	cs, err := f.g.Connections(f.ctx, ids["Ana"], 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cs {
		if c.Person.Name == "Cid" {
			t.Fatalf("city-only address linked: %+v", c)
		}
	}
	cs, err = f.g.Connections(f.ctx, firstOffice, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 0 {
		t.Fatalf("office of nine linked: %+v", cs)
	}
}

// A relation on the user's own card links that person to the user, and a relation on someone's
// card naming the user links them to the user, never to another person.
func TestFamilyWithTheUser(t *testing.T) {
	f := newFixture(t)
	me := f.person("Jan Novak", "engaged", "androidcontacts/device/me")
	if _, err := f.st.DB.Exec(`UPDATE most_person SET is_self = 1 WHERE id = ?`, me); err != nil {
		t.Fatal(err)
	}
	son := f.person("Peter Novak", "card", "androidcontacts/device/son")
	mom := f.person("Eva Novak", "card", "androidcontacts/device/mom")
	f.cardDetails("device/me", "Jan Novak", rel("Child", "Peter Novak"))
	f.cardDetails("device/son", "Peter Novak")
	f.cardDetails("device/mom", "Eva Novak", rel("Son", "Jan Novak"))
	f.on()
	n, err := f.g.networkOf(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []int64{son, mom} {
		if e := n.meEdges[p]; e == nil || e.kinds[EdgeFamily] == nil {
			t.Fatalf("no family link to the user for %d: %+v", p, n.meEdges)
		}
	}
	if len(n.edges) != 0 {
		t.Fatalf("relation naming the user linked two people: %+v", n.edges)
	}
}

// People whose cards share a label the user made are linked; a label on one card links nobody,
// and the link goes when the label is removed.
func TestLabelLinks(t *testing.T) {
	f := newFixture(t)
	ids := map[string]int64{}
	for _, n := range []string{"Ana", "Ben", "Cid"} {
		ids[n] = f.person(n, "card", "androidcontacts/device/"+n)
	}
	f.on()
	f.ingest(ContactCard{NativeID: "device/Ana", Labels: []string{"Climbing club", " Family "}},
		ContactCard{NativeID: "device/Ben", Labels: []string{"climbing  club"}},
		ContactCard{NativeID: "device/Cid", Labels: []string{"Family"}})
	c := mustConn(t, f, ids["Ana"], "Ben")
	if c.Line != "both labelled Climbing club" || c.Why[0].Label != "Both labelled Climbing club in your contacts" {
		t.Fatalf("Ana–Ben %+v", c)
	}
	mustConn(t, f, ids["Ana"], "Cid")
	f.ingest(ContactCard{NativeID: "device/Ana"}, ContactCard{NativeID: "device/Ben", Labels: []string{"Climbing club"}},
		ContactCard{NativeID: "device/Cid", Labels: []string{"Family"}})
	f.g.gen.Add(1)
	cs, err := f.g.Connections(f.ctx, ids["Ana"], 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 0 {
		t.Fatalf("label links kept after the labels went: %+v", cs)
	}
}
