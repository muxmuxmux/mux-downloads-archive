package devicecontacts

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"path/filepath"
	"testing"

	_ "github.com/mattn/go-sqlite3"

	"most/core/people"
	"most/core/store"
)

type memBlobs map[string][]byte

func (m memBlobs) Put(data []byte) (string, error) {
	h := sha256.Sum256(data)
	k := hex.EncodeToString(h[:])
	m[k] = data
	return k, nil
}

func openStore(t *testing.T) *store.Store {
	t.Helper()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "most.db")+"?_foreign_keys=on&_txlock=immediate&_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	s := store.New(db)
	if err = s.Upgrade(context.Background()); err != nil {
		t.Fatal(err)
	}
	return s
}

func personOf(t *testing.T, s *store.Store, identity int64) int64 {
	t.Helper()
	var p int64
	if err := s.DB.QueryRow(`SELECT person_id FROM most_person_identity WHERE identity_id = ?`, identity).Scan(&p); err != nil {
		t.Fatal(err)
	}
	return p
}

// Phone contacts become cards that auto-merge by phone and email, drive name suggestions with a plain
// reason, and disappear when deleted on the phone (contacts.md "Phone contacts on Android").
func TestSync(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	people.SetDefaultRegion("")
	blobs := memBlobs{}
	o := Options{Network: "androidcontacts", Store: s, Blobs: blobs, AvatarURI: func(h string) string { return "mxc://most.local/" + h }}

	sms, _, _ := s.EnsureIdentity(ctx, "gmessages", "1.64", "")
	_ = s.SetIdentityName(ctx, sms, "(613) 555-0401")
	_ = s.AddIdentityKey(ctx, sms, "phone", "+16135550401")
	fb, _, _ := s.EnsureIdentity(ctx, "messenger", "100", "")
	_ = s.SetIdentityName(ctx, fb, "Sofia")
	// Someone the user chats with: only people the user knows are suggested (people.md "Suggestions").
	_ = s.AddIdentitySource(ctx, fb, "messenger:1", store.OriginChat, "", 0)
	fbJoe, _, _ := s.EnsureIdentity(ctx, "messenger", "101", "")
	_ = s.SetIdentityName(ctx, fbJoe, "Joe Rivers")
	mail, _, _ := s.EnsureIdentity(ctx, "gmail", "joe@example.com", "")
	_ = s.SetIdentityName(ctx, mail, "joe@example.com")
	_ = s.AddIdentityKey(ctx, mail, "email", "joe@example.com")

	res, err := Sync(ctx, o, "CA", []Contact{
		{Key: "k1", Name: "Sofia Kovac", Phones: []string{"(613) 555-0401"}, Photo: []byte("jpeg")},
		{Key: "k2", Name: "Joe Rivers", Emails: []string{"Joe@Example.com"}},
		{Key: "k3", Name: "Old Friend", Phones: []string{"613 555 0100"}},
		{Key: ""}, // ignored
	})
	if err != nil || res.Cards != 3 || res.Changed != 3 || res.Removed != 0 {
		t.Fatalf("first sync: %+v, %v", res, err)
	}
	cards, _ := s.IdentitiesWithPrefix(ctx, "androidcontacts", "device/")
	if len(cards) != 3 || cards[0].NativeID != "device/k1" || cards[0].Avatar == "" {
		t.Fatalf("cards: %+v", cards)
	}
	if keys, _ := s.IdentityKeys(ctx, cards[2].ID); len(keys) != 1 || keys[0][1] != "+16135550100" {
		t.Errorf("a number without a country code is read in the SIM's region: %v", keys)
	}
	if acc, _ := s.GetAccount(ctx, AccountID("androidcontacts")); acc == nil || acc.Kind != "contacts" || acc.State != StateSynced || acc.StateMessage != "Synced 3 contacts" {
		t.Errorf("account: %+v", acc)
	}

	e := people.NewEngine(s)
	if _, err = e.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	if personOf(t, s, sms) != personOf(t, s, cards[0].ID) || personOf(t, s, mail) != personOf(t, s, cards[1].ID) {
		t.Error("cards should auto-merge by phone and email")
	}
	// A keyless Messenger identity with the card's unique full name is linked automatically.
	if personOf(t, s, fbJoe) != personOf(t, s, cards[1].ID) {
		t.Error("a unique full name in the contacts should link automatically")
	}
	sugg := e.Suggestions()
	if len(sugg) != 1 || sugg[0].Reason != "Name in your contacts" {
		t.Fatalf("suggestions: %+v", sugg)
	}
	want := [2]int64{personOf(t, s, sms), personOf(t, s, fb)}
	if want[0] > want[1] {
		want[0], want[1] = want[1], want[0]
	}
	if sugg[0].PersonIDs != want {
		t.Errorf("suggested %v, want the SMS contact and Messenger %v", sugg[0].PersonIDs, want)
	}

	// Unchanged contacts change nothing; a deleted contact loses its card.
	res, err = Sync(ctx, o, "CA", []Contact{
		{Key: "k1", Name: "Sofia Kovac", Phones: []string{"+1 613 555 0401"}, Photo: []byte("jpeg")},
		{Key: "k2", Name: "Joe Rivers", Emails: []string{"joe@example.com"}},
	})
	if err != nil || res.Changed != 0 || res.Removed != 1 {
		t.Fatalf("resync: %+v, %v", res, err)
	}
	if cards, _ = s.IdentitiesWithPrefix(ctx, "androidcontacts", "device/"); len(cards) != 2 {
		t.Errorf("after delete: %d cards", len(cards))
	}
	// Access turned off is reported for the Accounts screen.
	if err = SetState(ctx, s, "androidcontacts", StateAccessOff, "Contacts access off"); err != nil {
		t.Fatal(err)
	}
	if acc, _ := s.GetAccount(ctx, AccountID("androidcontacts")); acc == nil || acc.State != StateAccessOff {
		t.Errorf("state after access off: %+v", acc)
	}
}

// Two cards of one person (a contact saved twice) can still be suggested: cards are not networks.
func TestCardsAreNotNetworks(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	o := Options{Network: "androidcontacts", Store: s}
	wa, _, _ := s.EnsureIdentity(ctx, "whatsapp", "16135550001", "")
	_ = s.AddIdentityKey(ctx, wa, "phone", "+16135550001")
	tg, _, _ := s.EnsureIdentity(ctx, "telegram", "77", "")
	_ = s.AddIdentityKey(ctx, tg, "phone", "+16135550002")
	// Both are people the user chats with, so both persons are known.
	_ = s.AddIdentitySource(ctx, wa, "whatsapp:me", store.OriginChat, "", 0)
	_ = s.AddIdentitySource(ctx, tg, "telegram:me", store.OriginChat, "", 0)
	if _, err := Sync(ctx, o, "CA", []Contact{
		{Key: "a", Name: "Joe Rivers", Phones: []string{"+16135550001"}},
		{Key: "b", Name: "Joe Rivers", Phones: []string{"+16135550002"}},
	}); err != nil {
		t.Fatal(err)
	}
	e := people.NewEngine(s)
	if _, err := e.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	if sugg := e.Suggestions(); len(sugg) != 1 || sugg[0].Reason != "Name in your contacts" {
		t.Errorf("a contact saved twice should be suggested: %+v", sugg)
	}
}

// A number that is not E.164 in the SIM's region (a foreign number saved without its country code,
// a short code) is kept on the card as written and shown, but is never a key; an existing card
// without it gains it on the next sync, and syncing again changes nothing (contacts.md).
func TestNumbersThatAreNotE164(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	people.SetDefaultRegion("")
	o := Options{Network: "androidcontacts", Store: s}

	// A card as an earlier sync left it: the contact's only number was dropped, so it has no keys.
	old, _, _ := s.EnsureIdentity(ctx, "androidcontacts", "device/k1", "")
	_ = s.SetIdentityName(ctx, old, "Alice Example")
	other, _, _ := s.EnsureIdentity(ctx, "gmessages", "1.70", "")
	_ = s.AddIdentityKey(ctx, other, "phone", "+97688001234")

	contacts := []Contact{
		// Eight digits with no country code: not a possible number in Canada.
		{Key: "k1", Name: "Alice Example", Phones: []string{"  88  001234 "}},
		// A number with its country code is a key; the short code and a duplicate are kept once.
		{Key: "k2", Name: "Bob Example", Phones: []string{"+976 8800 5678", "*99", "*99", "PAGER"}},
	}
	res, err := Sync(ctx, o, "CA", contacts)
	if err != nil || res.Cards != 2 || res.Changed != 2 {
		t.Fatalf("first sync: %+v, %v", res, err)
	}
	if keys, _ := s.IdentityKeys(ctx, old); len(keys) != 0 {
		t.Errorf("a number that is not E.164 must not become a key: %v", keys)
	}
	if raw, _ := s.IdentityRawPhones(ctx, old); len(raw) != 1 || raw[0] != "88 001234" {
		t.Errorf("the existing card should gain the number as written: %q", raw)
	}
	bob, _, _ := s.EnsureIdentity(ctx, "androidcontacts", "device/k2", "")
	if keys, _ := s.IdentityKeys(ctx, bob); len(keys) != 1 || keys[0] != [2]string{"phone", "+97688005678"} {
		t.Errorf("keys: %v", keys)
	}
	if raw, _ := s.IdentityRawPhones(ctx, bob); len(raw) != 1 || raw[0] != "*99" {
		t.Errorf("raw phones: %q", raw)
	}

	// Idempotent: the same address book changes nothing.
	if res, err = Sync(ctx, o, "CA", contacts); err != nil || res.Changed != 0 {
		t.Fatalf("resync: %+v, %v", res, err)
	}

	// The profile shows the number; the card does not merge with the +976 identity by guessing.
	e := people.NewEngine(s)
	if _, err = e.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	if personOf(t, s, old) == personOf(t, s, other) {
		t.Error("a number without a country code must not merge by a guessed country")
	}
	phonesOf := func(identity int64) []string {
		sums, err := e.Summaries(ctx, []int64{personOf(t, s, identity)})
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range sums {
			for _, ii := range p.Identities {
				if ii.ID == identity {
					return ii.Phones
				}
			}
		}
		return nil
	}
	if phones := phonesOf(old); len(phones) != 1 || phones[0] != "88 001234" {
		t.Errorf("profile phones: %q", phones)
	}
	if phones := phonesOf(bob); len(phones) != 2 || phones[0] != "+97688005678" || phones[1] != "*99" {
		t.Errorf("keys first, then numbers as written: %q", phones)
	}

	// The number fixed on the phone (country code added) becomes a key and the raw copy goes.
	contacts[0].Phones = []string{"+976 88 001234"}
	if res, err = Sync(ctx, o, "CA", contacts); err != nil || res.Changed != 1 {
		t.Fatalf("fixed: %+v, %v", res, err)
	}
	if raw, _ := s.IdentityRawPhones(ctx, old); len(raw) != 0 {
		t.Errorf("raw phones after fix: %q", raw)
	}
	if keys, _ := s.IdentityKeys(ctx, old); len(keys) != 1 || keys[0][1] != "+97688001234" {
		t.Errorf("keys after fix: %v", keys)
	}
}

// A number that is not a number in the SIM's country is read in a country the contact itself hints:
// its address, then its person's other numbers. A hinted country counts only where the number is
// valid there, hints that disagree cancel out, and the hint is recorded (contacts.md).
func TestPhoneCountryHints(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	people.SetDefaultRegion("")
	o := Options{Network: "androidcontacts", Store: s}

	// Carol chats on WhatsApp from a Mongolian number; her card shares her unique full name.
	wa, _, _ := s.EnsureIdentity(ctx, "whatsapp", "97699112233", "")
	_ = s.SetIdentityName(ctx, wa, "Carol Example")
	_ = s.AddIdentityKey(ctx, wa, "phone", "+97699112233")

	contacts := []Contact{
		// Address hint: the country written on the address.
		{Key: "addr", Name: "Alice Example", Phones: []string{"88 001234"}, Addresses: []Address{{Country: "Mongolia"}}},
		// Address hint: a city the gazetteer places in a country.
		{Key: "city", Name: "Bob Example", Phones: []string{"99 001234"}, Addresses: []Address{{City: "Ulaanbaatar"}}},
		// Identity hint, once the card is in Carol's person.
		{Key: "ident", Name: "Carol Example", Phones: []string{"95 001234"}},
		// Two address countries where the number is valid in both, as different numbers.
		{Key: "conflict", Name: "Dan Example", Phones: []string{"88 005678"},
			Addresses: []Address{{Country: "Mongolia"}, {Country: "Norway"}}},
		// Not a valid number in the hinted country.
		{Key: "invalid", Name: "Eve Example", Phones: []string{"88 001111"}, Addresses: []Address{{Country: "Slovakia"}}},
	}
	if _, err := Sync(ctx, o, "CA", contacts); err != nil {
		t.Fatal(err)
	}
	e := people.NewEngine(s)
	if _, err := e.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	// The next sync sees the card in Carol's person.
	res, err := Sync(ctx, o, "CA", contacts)
	if err != nil || res.Changed != 1 {
		t.Fatalf("second sync: %+v, %v", res, err)
	}
	// Idempotent.
	if res, err = Sync(ctx, o, "CA", contacts); err != nil || res.Changed != 0 {
		t.Fatalf("third sync: %+v, %v", res, err)
	}

	check := func(key, wantKey, wantHint, wantRaw string) {
		t.Helper()
		id, _, _ := s.EnsureIdentity(ctx, "androidcontacts", "device/"+key, "")
		keys, _ := s.IdentityKeys(ctx, id)
		hints, _ := s.IdentityPhoneHints(ctx, id)
		raw, _ := s.IdentityRawPhones(ctx, id)
		if wantKey == "" {
			if len(keys) != 0 || len(hints) != 0 || len(raw) != 1 || raw[0] != wantRaw {
				t.Errorf("%s: keys %v, hints %v, raw %q; want kept as written", key, keys, hints, raw)
			}
			return
		}
		if len(keys) != 1 || keys[0] != [2]string{"phone", wantKey} || hints[wantKey] != wantHint || len(raw) != 0 {
			t.Errorf("%s: keys %v, hints %v, raw %q; want %s by %s", key, keys, hints, raw, wantKey, wantHint)
		}
	}
	check("addr", "+97688001234", HintAddress, "")
	check("city", "+97699001234", HintAddress, "")
	check("ident", "+97695001234", HintIdentity, "")
	check("conflict", "", "", "88 005678")
	check("invalid", "", "", "88 001111")
}
