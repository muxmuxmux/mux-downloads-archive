package graph

import (
	"strings"
	"testing"
	"time"
)

// photo adds a photo to the main store's Google Photos index, tagged with name keys.
func (f *fixture) photo(key string, taken time.Time, city string, names ...string) {
	f.t.Helper()
	res, err := f.st.DB.ExecContext(f.ctx, `INSERT INTO most_gphotos_photo (photo_key, title, taken_ts, city, updated_ts) VALUES (?, ?, ?, ?, 0)`,
		key, key, taken.UnixMilli(), city)
	if err != nil {
		f.t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	for _, n := range names {
		if _, err = f.st.DB.ExecContext(f.ctx, `INSERT INTO most_gphotos_tag (photo_id, name_key) VALUES (?, ?)`, id, n); err != nil {
			f.t.Fatal(err)
		}
	}
}

// TestPhotoLinksAndFacts: people tagged together are linked with "N photos together, last in …";
// a person's facts say known since, how many photos, and the places together.
func TestPhotoLinksAndFacts(t *testing.T) {
	f := newFixture(t)
	alice := f.person("Alice Ford", "engaged", "whatsapp/alice", "gphotos/alice ford")
	bob := f.person("Bob Roe", "engaged", "whatsapp/bob", "gphotos/bob roe")
	f.person("Carol Diaz", "directory", "gphotos/carol diaz")
	f.photo("a", time.Date(2015, 3, 10, 12, 0, 0, 0, time.UTC), "Vienna", "alice ford", "bob roe", "carol diaz")
	f.photo("b", time.Date(2019, 7, 4, 12, 0, 0, 0, time.UTC), "Vienna", "alice ford", "bob roe")
	f.photo("c", time.Date(2026, 8, 2, 12, 0, 0, 0, time.UTC), "Lisbon", "alice ford")
	f.on()
	cs, err := f.g.Connections(f.ctx, alice, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Carol is only a Google Photos name, and still a person linked by photos.
	if len(cs) != 2 || cs[0].Person.ID != bob || cs[0].Line != "2 photos together, last in Jul 2019" ||
		cs[1].Person.Name != "Carol Diaz" || cs[1].Line != "1 photo together, last in Mar 2015" {
		t.Fatalf("%+v", cs)
	}
	if len(cs[0].Why) == 0 || !strings.Contains(cs[0].Why[0].Label, "Vienna") {
		t.Errorf("why %+v", cs[0].Why)
	}
	facts, err := f.g.PersonFacts(f.ctx, alice)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	for _, x := range facts {
		got[x.Predicate] = append(got[x.Predicate], x.Text)
	}
	if s := got["known_since"]; len(s) != 1 || s[0] != "Mar 2015 (photos)" {
		t.Errorf("known since %v", s)
	}
	if s := got["photos"]; len(s) != 1 || s[0] != "3 photos · last Aug 2026" {
		t.Errorf("photos %v", s)
	}
	if s := got["photo_place"]; len(s) != 2 || s[0] != "Vienna · 2 photos · Jul 2019 · first" || s[1] != "Lisbon · 1 photo · Aug 2026" {
		t.Errorf("places %v", s)
	}
	// The source switched off: no photo facts, no photo links.
	if err = f.g.SetSourceOn(f.ctx, SourceGPhotos, false); err != nil {
		t.Fatal(err)
	}
	f.g.MainChanged()
	if cs, _ = f.g.Connections(f.ctx, alice, 0); len(cs) != 0 {
		t.Errorf("links with the source off: %+v", cs)
	}
}

// TestGPhotosOnlyPeopleOnNetwork: people known only by a Google Photos name (directory tier, no
// chat) are nodes of the whole-network graph, linked to whoever they are photographed with, and a
// name tagged alone is a node among the unlinked people (google-photos.md "Every Google Photos
// name is a person").
func TestGPhotosOnlyPeopleOnNetwork(t *testing.T) {
	f := newFixture(t)
	alice := f.person("Alice Ford", "engaged", "whatsapp/alice", "gphotos/alice ford")
	carol := f.person("Carol Diaz", "directory", "gphotos/carol diaz")
	dan := f.person("Dan Moss", "directory", "gphotos/dan moss")
	erin := f.person("Erin Lake", "directory", "gphotos/erin lake")
	f.photo("a", time.Date(2018, 5, 1, 12, 0, 0, 0, time.UTC), "Vienna", "alice ford", "carol diaz")
	f.photo("b", time.Date(2020, 6, 2, 12, 0, 0, 0, time.UTC), "Lisbon", "carol diaz", "dan moss")
	f.photo("c", time.Date(2021, 7, 3, 12, 0, 0, 0, time.UTC), "Lisbon", "erin lake")
	f.on()
	r, err := f.g.NetworkWith(f.ctx, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	nodes := map[int64]NetworkNode{}
	for _, n := range r.Nodes {
		nodes[n.Person.ID] = n
	}
	for _, id := range []int64{alice, carol, dan} {
		if _, ok := nodes[id]; !ok {
			t.Fatalf("person %d missing from the network: %+v", id, r.Nodes)
		}
	}
	// Its badge is the Google Photos network's.
	if nodes[carol].Person.Name != "Carol Diaz" || len(nodes[carol].Networks) != 1 || nodes[carol].Networks[0] != "gphotos" {
		t.Errorf("carol %+v", nodes[carol])
	}
	if _, ok := nodes[erin]; ok {
		t.Errorf("erin has no link yet shows among the linked: %+v", nodes[erin])
	}
	linked := func(a, b int64) bool {
		for _, l := range r.Links {
			if (l.A == a && l.B == b) || (l.A == b && l.B == a) {
				return true
			}
		}
		return false
	}
	if !linked(alice, carol) || !linked(carol, dan) {
		t.Errorf("links %+v", r.Links)
	}
	all, err := f.g.NetworkWith(f.ctx, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, n := range all.Nodes {
		if n.Person.ID == erin {
			found = n.Circle == UnlinkedCircle
		}
	}
	if !found {
		t.Errorf("erin missing from the unlinked people: %+v", all.Nodes)
	}
	// Their profile's About and Places come from the photos too.
	facts, err := f.g.PersonFacts(f.ctx, dan)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	for _, x := range facts {
		got[x.Predicate] = append(got[x.Predicate], x.Text)
	}
	if s := got["known_since"]; len(s) != 1 || s[0] != "Jun 2020 (photos)" {
		t.Errorf("known since %v", s)
	}
	if s := got["photo_place"]; len(s) != 1 || !strings.HasPrefix(s[0], "Lisbon · 1 photo") {
		t.Errorf("places %v", s)
	}
}
