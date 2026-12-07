package directory

import (
	"context"
	"testing"

	"most/core/store"
)

// A forgotten stranger is left out of later live searches until an explicit lookup stores them
// again (people.md "Forget").
func TestLiveSearchLeavesOutForgottenIdentities(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	live := &Live{Store: st, Context: ctx}
	target := &fakeTarget{network: "whatsapp", account: "whatsapp:one", search: true,
		people: []string{"Alex A", "Alex B"}}
	entries, err := target.Search(ctx, "Alex")
	if err != nil || len(entries) != 2 {
		t.Fatalf("entries = %d, %v", len(entries), err)
	}
	hits, err := live.store(ctx, target, store.OriginSearch, entries)
	if err != nil || len(hits) != 2 {
		t.Fatalf("first search = %d, %v", len(hits), err)
	}
	res, err := st.DB.Exec(`INSERT INTO most_person (display_name) VALUES ('Alex A')`)
	if err != nil {
		t.Fatal(err)
	}
	person, _ := res.LastInsertId()
	if _, err = st.DB.Exec(`INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto')`, person, hits[0].IdentityID); err != nil {
		t.Fatal(err)
	}
	if _, err = st.ForgetPerson(ctx, person, false); err != nil {
		t.Fatal(err)
	}
	again, err := live.store(ctx, target, store.OriginSearch, entries)
	if err != nil || len(again) != 1 || again[0].UserID != entries[1].UserID {
		t.Fatalf("search after Forget = %+v, %v", again, err)
	}
	var n int
	_ = st.DB.QueryRow(`SELECT COUNT(*) FROM most_identity WHERE network = 'whatsapp' AND native_id = ?`, entries[0].NativeID).Scan(&n)
	if n != 0 {
		t.Fatal("live search stored a forgotten identity")
	}
	looked, err := live.store(ctx, target, store.OriginLookup, entries[:1])
	if err != nil || len(looked) != 1 {
		t.Fatalf("lookup = %+v, %v", looked, err)
	}
	if again, _ = live.store(ctx, target, store.OriginSearch, entries); len(again) != 2 {
		t.Fatalf("search after the lookup = %d", len(again))
	}
}
