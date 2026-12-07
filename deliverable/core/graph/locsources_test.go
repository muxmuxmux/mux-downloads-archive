package graph

import (
	"testing"
)

// A phone number gives its country, and a North American area code its region or city
// (graph.md "Where people live").
func TestPhonePlaces(t *testing.T) {
	got := PhonePlaces("+16135550123")
	if len(got) != 2 {
		t.Fatalf("613: %+v", got)
	}
	if c := got[0]; c.Precision != PrecisionCountry || c.Place.Country != "CA" || c.Certainty != certPhoneCountry || c.Evidence != "Guessed from phone number: area code 613, in Canada" {
		t.Errorf("country %+v", c)
	}
	if c := got[1]; c.Precision != PrecisionRegion || c.Place.Region != "Ontario" || c.Evidence != "Guessed from phone number: area code 613" || TierOf(c.Certainty) != TierGuess {
		t.Errorf("region %+v", c)
	}
	sk := PhonePlaces("+421905123456")
	if len(sk) != 1 || sk[0].Place.Country != "SK" || sk[0].Evidence != "Guessed from phone number: country code +421" {
		t.Errorf("Slovak mobile %+v", sk)
	}
	if free := PhonePlaces("+18005550123"); len(free) != 0 {
		t.Errorf("toll-free %+v", free)
	}
	if bad := PhonePlaces("not a number"); len(bad) != 0 {
		t.Errorf("garbage %+v", bad)
	}
}

// Cards, GitHub profiles and phone numbers become candidates for the people Graph places; other
// directory people get none.
func TestLocationSources(t *testing.T) {
	f := newFixture(t)
	alice := f.person("Alice Example", "card", "androidcontacts/device/a1")
	bob := f.person("Bob Example", "directory", "github/bob-example")
	carol := f.person("Carol Example", "directory", "github/carol-example")
	dave := f.person("Dave Example", "engaged", "whatsapp/16135550142")
	githubAccount := f.githubAccount("alex")
	f.githubThread(githubAccount, "issue", 1, ghActor{"alex", "opening", "", true}, ghActor{"bob-example", "comment", "", false})
	f.ingest(ContactCard{NativeID: "device/a1", Addresses: []CardAddress{{Formatted: "Vienna, Austria", City: "Vienna", Country: "Austria"}}})
	for login, rel := range map[string]string{"bob-example": "collaborator", "carol-example": "org_member"} {
		if _, err := f.st.DB.Exec(`UPDATE most_identity SET extra = json_object('github', json_object('location', 'Lisbon, Portugal'))
			WHERE network = 'github' AND native_id = ?`, login); err != nil {
			t.Fatal(err)
		}
		if _, err := f.st.DB.Exec(`INSERT INTO most_identity_source (identity_id, account_id, origin, relation, first_seen, last_seen)
			SELECT id, 'github:me', 'directory', ?, 1, 1 FROM most_identity WHERE network = 'github' AND native_id = ?`, rel, login); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.st.DB.Exec(`INSERT INTO most_identity_key (identity_id, type, value)
		SELECT id, 'phone', '+16135550142' FROM most_identity WHERE network = 'whatsapp'`); err != nil {
		t.Fatal(err)
	}
	hidden, _ := f.g.hiddenAnchors(f.ctx)
	in, err := f.g.placeablePersons(f.ctx, hidden)
	if err != nil {
		t.Fatal(err)
	}
	all := f.g.locationCandidates(f.ctx, in)
	if c := all[alice]; len(c) != 1 || c[0].Kind != LocCard || c[0].Place.City != "Vienna" || c[0].Precision != PrecisionCity || TierOf(c[0].Certainty) != TierCertain {
		t.Errorf("card %+v", c)
	}
	if c := all[bob]; len(c) != 1 || c[0].Kind != LocGitHub || c[0].Place.City != "Lisbon" || TierOf(c[0].Certainty) != TierLikely ||
		c[0].Evidence != "From their GitHub profile: “Lisbon, Portugal”" {
		t.Errorf("github %+v", c)
	}
	if c := all[carol]; len(c) != 0 {
		t.Errorf("an org member who never contributed is placed: %+v", c)
	}
	if c := all[dave]; len(c) != 2 {
		t.Errorf("phone %+v", c)
	}
	if err = f.g.SetSourceOn(f.ctx, SourcePhonePlaces, false); err != nil {
		t.Fatal(err)
	}
	if c := f.g.locationCandidates(f.ctx, in)[dave]; len(c) != 0 {
		t.Errorf("phone places off still give %+v", c)
	}
}

func TestGeoURI(t *testing.T) {
	if lat, lon, ok := geoURI("geo:48.144,17.1078;u=35"); !ok || lat != 48.144 || lon != 17.1078 {
		t.Errorf("%v %v %v", lat, lon, ok)
	}
	if _, _, ok := geoURI("geo:0,0"); ok {
		t.Error("0,0 read")
	}
}
