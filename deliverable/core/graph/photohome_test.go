package graph

import (
	"fmt"
	"testing"
	"time"
)

func factText(facts []Fact, pred string) string {
	for _, f := range facts {
		if f.Predicate == pred {
			return f.Text
		}
	}
	return ""
}

// TestPhotoHome: a city on enough photo days across months is "Probably lives in"; a one-day burst
// elsewhere does not outweigh it; one trip alone is not enough; a card address stops it; Not right
// dismisses it and Accept makes it the person's city.
func TestPhotoHome(t *testing.T) {
	f := newFixture(t)
	carol := f.person("Carol Diaz", "engaged", "whatsapp/carol", "gphotos/carol diaz", "androidcontacts/device/carol")
	dan := f.person("Dan Ito", "engaged", "whatsapp/dan", "gphotos/dan ito")
	eve := f.person("Eve Roe", "engaged", "whatsapp/eve", "gphotos/eve roe")
	n := 0
	photo := func(when time.Time, city, who string) {
		n++
		f.photo(fmt.Sprint("p", n), when, city, who)
	}
	for _, who := range []string{"carol diaz", "dan ito"} {
		for _, m := range []time.Month{2, 5, 8, 11} {
			photo(time.Date(2025, m, 10, 12, 0, 0, 0, time.UTC), "Vienna", who)
		}
		// A burst of 20 photos on one day in Lisbon counts as one day.
		for i := 0; i < 20; i++ {
			photo(time.Date(2025, 7, 1, 10, i, 0, 0, time.UTC), "Lisbon", who)
		}
	}
	// Eve: one trip, two days in one city.
	photo(time.Date(2025, 3, 1, 12, 0, 0, 0, time.UTC), "Lisbon", "eve roe")
	photo(time.Date(2025, 3, 2, 12, 0, 0, 0, time.UTC), "Lisbon", "eve roe")
	f.on()
	f.ingest(ContactCard{NativeID: "device/carol", Addresses: []CardAddress{{City: "Bratislava", Country: "SK"}}})

	facts, err := f.g.PersonFacts(f.ctx, dan)
	if err != nil {
		t.Fatal(err)
	}
	if got := factText(facts, "photo_home"); got != "Vienna" {
		t.Fatalf("dan: %q in %+v", got, facts)
	}
	if facts, _ = f.g.PersonFacts(f.ctx, carol); factText(facts, "photo_home") != "" {
		t.Errorf("an inferred city over a card address")
	}
	if facts, _ = f.g.PersonFacts(f.ctx, eve); factText(facts, "photo_home") != "" {
		t.Errorf("one trip inferred a home")
	}
	// On the Map at the inferred city, marked inferred.
	m, err := f.g.Map(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if mp, ok := m.People[fmt.Sprint(dan)]; !ok || mp.City != "Vienna" || !mp.Inferred {
		t.Errorf("dan on the map: %+v", mp)
	}
	if err = f.g.SetPhotoHome(f.ctx, dan, "Vienna", false); err != nil {
		t.Fatal(err)
	}
	if facts, _ = f.g.PersonFacts(f.ctx, dan); factText(facts, "photo_home") != "" {
		t.Errorf("dismissed, still shown")
	}
	if err = f.g.SetPhotoHome(f.ctx, dan, "Vienna", true); err != nil {
		t.Fatal(err)
	}
	if facts, _ = f.g.PersonFacts(f.ctx, dan); factText(facts, PredLivesIn) != "Vienna" || factText(facts, "photo_home") != "" {
		t.Errorf("accepted: %+v", facts)
	}
	if m, _ = f.g.Map(f.ctx); m.People[fmt.Sprint(dan)].Inferred || m.People[fmt.Sprint(dan)].City != "Vienna" {
		t.Errorf("accepted on the map: %+v", m.People[fmt.Sprint(dan)])
	}
}

func TestPhotoHomeUsesRegionAndCountry(t *testing.T) {
	f := newFixture(t)
	person := f.person("Alice Example", "engaged", "gphotos/alice example")
	for _, month := range []time.Month{2, 5, 8} {
		date := time.Date(2025, month, 10, 12, 0, 0, 0, time.UTC)
		f.photo(fmt.Sprint(month), date, "London", "alice example")
	}
	if _, err := f.st.DB.Exec(`UPDATE most_gphotos_photo SET region = 'Ontario', country = 'CA'`); err != nil {
		t.Fatal(err)
	}
	f.on()
	loc, err := f.g.PersonLocation(f.ctx, person)
	if err != nil || loc == nil || loc.Place.Country != "CA" || loc.Place.Region != "Ontario" {
		t.Fatalf("expected London, Ontario: %+v, %v", loc, err)
	}
	if err := f.g.SetPhotoHome(f.ctx, person, "London", true); err != nil {
		t.Fatal(err)
	}
	loc, err = f.g.PersonLocation(f.ctx, person)
	if err != nil || loc == nil || loc.Place.Country != "CA" || loc.Kind != LocPhotoAccepted {
		t.Fatalf("accepted London lost its country: %+v, %v", loc, err)
	}
	if _, err := f.st.DB.Exec(`UPDATE most_gphotos_photo SET region = 'England', country = 'GB' WHERE photo_key = 'February'`); err != nil {
		t.Fatal(err)
	}
	loc, err = f.g.PersonLocation(f.ctx, person)
	if err != nil || loc != nil {
		t.Fatalf("conflicting location metadata should not pick a city: %+v, %v", loc, err)
	}
}
