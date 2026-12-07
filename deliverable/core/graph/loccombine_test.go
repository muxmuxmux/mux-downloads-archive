package graph

import (
	"math"
	"testing"
)

func cand(kind, source, text string, certainty float64) LocationCandidate {
	pl, prec, ok := PlaceOfText(text)
	if !ok {
		panic(text)
	}
	return LocationCandidate{Kind: kind, Source: source, Place: pl, Precision: prec, Certainty: certainty,
		Key: candidateKey(kind, prec, pl)}
}

// Agreeing sources lift a place, a likely city beats a certain country, and a card address always
// wins (graph.md "Where people live").
func TestCombineLocation(t *testing.T) {
	// A phone's region alone is a guess.
	loc := combineLocation(1, []LocationCandidate{cand(LocPhoneArea, SourcePhonePlaces, "Ontario", certPhoneRegion),
		cand(LocPhoneCountry, SourcePhonePlaces, "Canada", certPhoneCountry)})
	if loc.Tier != TierGuess || loc.Precision != PrecisionRegion || loc.Place.Region != "Ontario" {
		t.Errorf("phone only: %+v", loc)
	}
	// GitHub's city inside the area code's region: likelier than GitHub alone.
	gh := cand(LocGitHub, SourceGitHub, "Ottawa, ON", certProfileCity)
	alone := combineLocation(2, []LocationCandidate{gh})
	both := combineLocation(2, []LocationCandidate{gh, cand(LocPhoneArea, SourcePhonePlaces, "Ontario", certPhoneRegion)})
	if both.Place.City != "Ottawa" || both.Certainty <= alone.Certainty || both.Tier != TierLikely {
		t.Errorf("github %v, with phone %+v", alone.Certainty, both)
	}
	want := 1 - (1-certProfileCity)*(1-coarserWeight*certPhoneRegion)
	if math.Abs(both.Certainty-want) > 1e-9 {
		t.Errorf("support %v, want %v", both.Certainty, want)
	}
	// A likely city beats a certain-ish country elsewhere.
	far := combineLocation(3, []LocationCandidate{cand(LocGitHub, SourceGitHub, "Lisbon, Portugal", certProfileCity),
		cand(LocPhoneCountry, SourcePhonePlaces, "Slovakia", 0.8)})
	if far.Place.City != "Lisbon" {
		t.Errorf("city vs country: %+v", far)
	}
	// A card address is never outranked, even by agreeing evidence elsewhere.
	card := combineLocation(4, []LocationCandidate{cand(LocCard, SourceContacts, "Vienna, Austria", certCard),
		cand(LocGitHub, SourceGitHub, "Lisbon, Portugal", certProfileCity), cand(LocPhotoHome, SourceGPhotos, "Lisbon, Portugal", certPhotoHome),
		cand(LocShared, SourceSharedPlaces, "Lisbon, Portugal", certSharedDays)})
	if card.Kind != LocCard || card.Place.City != "Vienna" {
		t.Errorf("card outranked: %+v", card)
	}
	if card.Tier != TierCertain {
		t.Errorf("weaker sources cast doubt on a card: %+v", card)
	}
	// Two equally sure sources that disagree weaken each other.
	split := combineLocation(5, []LocationCandidate{cand(LocGitHub, SourceGitHub, "Lisbon, Portugal", certProfileCity),
		cand(LocPhotoHome, SourceGPhotos, "Vienna, Austria", certPhotoHome)})
	if split.Tier != TierGuess {
		t.Errorf("disagreeing likely places: %+v", split)
	}
	if TierOf(0.85) != TierCertain || TierOf(0.5) != TierLikely || TierOf(0.49) != TierGuess {
		t.Error("tiers")
	}
}

func TestCombineLocationShowsLikelyCountryOverCityGuess(t *testing.T) {
	city := cand(LocShared, SourceSharedPlaces, "Košice, Slovakia", 0.25)
	country := cand(LocPhoneCountry, SourcePhonePlaces, "Slovakia", 0.4)
	got := combineLocation(1, []LocationCandidate{city, country})
	if got.Key != country.Key || got.Tier != TierLikely || len(got.Candidates) != 2 || got.Candidates[1].Key != city.Key {
		t.Fatalf("expected a likely country and a selectable city guess: %+v", got)
	}
}

// The picker's choice wins with certainty 1, follows the person, and Automatic forgets it.
func TestPersonLocationChoice(t *testing.T) {
	f := newFixture(t)
	dave := f.person("Dave Example", "engaged", "whatsapp/16135550142")
	if _, err := f.st.DB.Exec(`INSERT INTO most_identity_key (identity_id, type, value)
		SELECT id, 'phone', '+16135550142' FROM most_identity WHERE network = 'whatsapp'`); err != nil {
		t.Fatal(err)
	}
	loc, err := f.g.PersonLocation(f.ctx, dave)
	if err != nil || loc == nil || loc.Tier != TierGuess || loc.Chosen {
		t.Fatalf("automatic %+v %v", loc, err)
	}
	// Confirm: choosing the automatic candidate makes it certain.
	loc, err = f.g.SetPersonLocation(f.ctx, LocationPick{PersonID: dave, Key: loc.Key})
	if err != nil || loc.Tier != TierCertain || !loc.Chosen || loc.Automatic == nil || loc.Automatic.Tier != TierGuess {
		t.Fatalf("confirmed %+v %v", loc, err)
	}
	// Custom by search.
	loc, err = f.g.SetPersonLocation(f.ctx, LocationPick{PersonID: dave, Query: "Lisbon"})
	if err != nil || loc.Place.City != "Lisbon" || loc.Kind != LocUser || loc.Evidence != "You chose it" || loc.Certainty != 1 {
		t.Fatalf("custom %+v %v", loc, err)
	}
	// On the map at the chosen place, certain.
	m, err := f.g.Map(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, p := range m.People {
		if p.ID == dave {
			found = p.City == "Lisbon" && p.Tier == TierCertain && p.Chosen
		}
	}
	if !found {
		t.Fatalf("map %+v", m.People)
	}
	// Custom by a point picked on the Map: the nearest city.
	lat, lon := 48.15, 17.11
	if loc, err = f.g.SetPersonLocation(f.ctx, LocationPick{PersonID: dave, Lat: &lat, Lon: &lon}); err != nil || loc.Place.City != "Bratislava" {
		t.Fatalf("picked %+v %v", loc, err)
	}
	if loc, err = f.g.SetPersonLocation(f.ctx, LocationPick{PersonID: dave, Automatic: true}); err != nil || loc.Chosen || loc.Tier != TierGuess {
		t.Fatalf("automatic again %+v %v", loc, err)
	}
	if _, err = f.g.SetPersonLocation(f.ctx, LocationPick{PersonID: dave, Key: "nope"}); err == nil {
		t.Fatal("unknown key accepted")
	}
}

// Everyone with a place is on the map, styled by tier; the Guesses switch is remembered.
func TestMapTiers(t *testing.T) {
	f := newFixture(t)
	alice := f.person("Alice Example", "card", "androidcontacts/device/a1")
	dave := f.person("Dave Example", "engaged", "whatsapp/16135550142")
	f.ingest(ContactCard{NativeID: "device/a1", Addresses: []CardAddress{{Formatted: "Vienna, Austria", City: "Vienna", Country: "Austria"}}})
	if _, err := f.st.DB.Exec(`INSERT INTO most_identity_key (identity_id, type, value)
		SELECT id, 'phone', '+16135550142' FROM most_identity WHERE network = 'whatsapp'`); err != nil {
		t.Fatal(err)
	}
	m, err := f.g.Map(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	tiers := map[int64]string{}
	for _, p := range m.People {
		tiers[p.ID] = p.Tier + "/" + p.Precision
	}
	if tiers[alice] != "certain/city" || tiers[dave] != "guess/region" {
		t.Fatalf("tiers %v", tiers)
	}
	if len(m.Bands[BandRegion]) != 2 || !m.GuessesOn {
		t.Fatalf("regions %+v guesses %v", m.Bands[BandRegion], m.GuessesOn)
	}
	if err = f.g.SetMapGuessesOn(f.ctx, true); err != nil || !f.g.MapGuessesOn(f.ctx) {
		t.Fatal("guesses switch on")
	}
	if err = f.g.SetMapGuessesOn(f.ctx, false); err != nil || f.g.MapGuessesOn(f.ctx) {
		t.Fatal("guesses switch")
	}
}
