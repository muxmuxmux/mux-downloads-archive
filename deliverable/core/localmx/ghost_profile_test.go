package localmx

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"most/core/people"
	"most/core/store"
)

// TestGhostProfileFacts checks that display fields a connector exports with a ghost profile become
// account-scoped provider facts on the person, and never identity keys (contact-fields.md).
func TestGhostProfileFacts(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "most.db")+"?_foreign_keys=on&_txlock=immediate&_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	st := store.New(db)
	if err = st.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	blobs, err := NewBlobs(filepath.Join(t.TempDir(), "blobs"))
	if err != nil {
		t.Fatal(err)
	}
	if err = st.UpsertAccount(ctx, &store.Account{ID: "slack:T1-U0", Kind: "bridge", Network: "slack", RemoteName: "Example", State: "connected"}); err != nil {
		t.Fatal(err)
	}
	c := New("slack", "slack", st, blobs, &recordingSink{}, zerolog.Nop())
	alice := c.GhostIntent("T1-U1")
	if err = alice.SetDisplayName(ctx, "Alice"); err != nil {
		t.Fatal(err)
	}
	ident, err := st.IdentityByMXID(ctx, string(alice.GetMXID()))
	if err != nil || ident == nil {
		t.Fatalf("identity = %+v, %v", ident, err)
	}
	profile := map[string]any{"m.tz": "Europe/Bratislava", "io.most.profile": map[string]any{
		"title": "Engineer", "pronouns": "she/her", "headline": "Builds bridges", "verified": true, "bio": ""}}

	// Before the account knows the identity, nothing is recorded for it.
	if err = alice.SetExtraProfileMeta(ctx, profile); err != nil {
		t.Fatal(err)
	}
	if got := fieldsOf(t, st, ident.ID); len(got) != 0 {
		t.Fatalf("fields without an account source = %v", got)
	}
	if err = st.AddIdentitySource(ctx, ident.ID, "slack:T1-U0", "chat", "", 0); err != nil {
		t.Fatal(err)
	}
	if err = alice.SetExtraProfileMeta(ctx, profile); err != nil {
		t.Fatal(err)
	}
	got := fieldsOf(t, st, ident.ID)
	want := map[string]string{"profile.timezone": "Europe/Bratislava", "employment.title": "Engineer",
		"profile.pronouns": "she/her", "profile.headline": "Builds bridges", "profile.verified": "Verified"}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q (all %v)", k, got[k], v, got)
		}
	}
	if _, ok := got["profile.bio"]; ok {
		t.Errorf("an empty bio was recorded: %v", got)
	}
	if keys, _ := st.IdentityKeys(ctx, ident.ID); len(keys) != 0 {
		t.Errorf("display fields became keys: %v", keys)
	}

	// An update that omits a field keeps its earlier value.
	if err = alice.SetExtraProfileMeta(ctx, map[string]any{"io.most.profile": map[string]any{"title": "Lead engineer"}}); err != nil {
		t.Fatal(err)
	}
	got = fieldsOf(t, st, ident.ID)
	if got["employment.title"] != "Lead engineer" || got["profile.timezone"] != "Europe/Bratislava" {
		t.Errorf("after partial update = %v", got)
	}
}

func TestGhostProfileFactsParsing(t *testing.T) {
	if facts := ghostProfileFacts([]byte(`{"com.beeper.bridge.identifiers":["tel:+16135550101"]}`)); len(facts) != 0 {
		t.Errorf("identifiers only = %v", facts)
	}
	if facts := ghostProfileFacts([]byte(`{"io.most.profile":{"verified":false,"location":"  Ottawa "}}`)); len(facts) != 1 ||
		facts[0].Predicate != "profile.location" || facts[0].Value != "Ottawa" {
		t.Errorf("location only = %v", facts)
	}
	if facts := ghostProfileFacts([]byte(`{"io.most.profile":"not an object","m.tz":"America/Toronto"}`)); len(facts) != 1 ||
		facts[0].Predicate != "profile.timezone" {
		t.Errorf("malformed profile = %v", facts)
	}
}

func fieldsOf(t *testing.T, st *store.Store, identityID int64) map[string]string {
	t.Helper()
	personID, err := people.Resolve(context.Background(), st, identityID)
	if err != nil {
		t.Fatal(err)
	}
	fields, err := st.ContactProviderFields(context.Background(), personID, nil, true, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range fields {
		out[f.Kind] = f.Value
	}
	return out
}
