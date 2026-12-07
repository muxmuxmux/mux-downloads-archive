package localmx

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/rs/zerolog"

	"most/core/store"
)

// TestNetworkIdentifierHandle checks that a ghost's identifier in the network's own scheme, such as
// Instagram's "instagram:<username>", becomes the identity's searchable handle and not a key
// (people.md), while tel: identifiers still become keys.
func TestNetworkIdentifierHandle(t *testing.T) {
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
	c := New("instagram", "instagram", st, blobs, &recordingSink{}, zerolog.Nop())
	ana := c.GhostIntent("17841400000000001")
	if err = ana.SetDisplayName(ctx, "Ana Kovac"); err != nil {
		t.Fatal(err)
	}
	meta := map[string]any{"com.beeper.bridge.identifiers": []string{"instagram:zvezdicka.ana", "facebook:nope"}}
	if err = ana.SetExtraProfileMeta(ctx, meta); err != nil {
		t.Fatal(err)
	}
	ident, err := st.IdentityByMXID(ctx, string(ana.GetMXID()))
	if err != nil || ident == nil {
		t.Fatalf("identity = %+v, %v", ident, err)
	}
	var handle string
	_ = db.QueryRow(`SELECT COALESCE(json_extract(extra, '$.handle'), '') FROM most_identity WHERE id = ?`, ident.ID).Scan(&handle)
	if handle != "zvezdicka.ana" {
		t.Errorf("handle = %q", handle)
	}
	if keys, _ := st.IdentityKeys(ctx, ident.ID); len(keys) != 0 {
		t.Errorf("an Instagram username became a key: %v", keys)
	}
	ids, err := st.SearchIdentityIDs(ctx, "zvezdicka", 10)
	if err != nil || len(ids) != 1 || ids[0] != ident.ID {
		t.Errorf("search by username = %v, %v", ids, err)
	}

	// The same handle again changes nothing; a phone identifier still becomes a key.
	if err = ana.SetExtraProfileMeta(ctx, map[string]any{"com.beeper.bridge.identifiers": []string{"instagram:zvezdicka.ana", "tel:+421900000001"}}); err != nil {
		t.Fatal(err)
	}
	if keys, _ := st.IdentityKeys(ctx, ident.ID); len(keys) != 1 || keys[0] != [2]string{"phone", "+421900000001"} {
		t.Errorf("keys = %v", keys)
	}

	// X's connector names handles "twitter:<handle>": it is the X identity's handle, so a scanned
	// x.com/<handle> code matches the bridged contact (views.md "Connect").
	x := New("x", "x", st, blobs, &recordingSink{}, zerolog.Nop())
	bob := x.GhostIntent("12345")
	if err = bob.SetDisplayName(ctx, "Bob"); err != nil {
		t.Fatal(err)
	}
	if err = bob.SetExtraProfileMeta(ctx, map[string]any{"com.beeper.bridge.identifiers": []string{"twitter:bob_example"}}); err != nil {
		t.Fatal(err)
	}
	xi, err := st.IdentityByMXID(ctx, string(bob.GetMXID()))
	if err != nil || xi == nil {
		t.Fatalf("X identity = %+v, %v", xi, err)
	}
	handle = ""
	_ = db.QueryRow(`SELECT COALESCE(json_extract(extra, '$.handle'), '') FROM most_identity WHERE id = ?`, xi.ID).Scan(&handle)
	if handle != "bob_example" {
		t.Errorf("X handle = %q", handle)
	}

	// LinkedIn's connector lists the member ID first; the public profile slug, when reported, is
	// the handle (data-exports.md "File imports").
	li := New("linkedin", "linkedin", st, blobs, &recordingSink{}, zerolog.Nop())
	erin := li.GhostIntent("ACoAAErin1")
	if err = erin.SetDisplayName(ctx, "Erin Example"); err != nil {
		t.Fatal(err)
	}
	if err = erin.SetExtraProfileMeta(ctx, map[string]any{"com.beeper.bridge.identifiers": []string{"linkedin:ACoAAErin1", "linkedin-public:erin-example"}}); err != nil {
		t.Fatal(err)
	}
	ei, err := st.IdentityByMXID(ctx, string(erin.GetMXID()))
	if err != nil || ei == nil {
		t.Fatalf("LinkedIn identity = %+v, %v", ei, err)
	}
	handle = ""
	_ = db.QueryRow(`SELECT COALESCE(json_extract(extra, '$.handle'), '') FROM most_identity WHERE id = ?`, ei.ID).Scan(&handle)
	if handle != "erin-example" {
		t.Errorf("LinkedIn handle = %q", handle)
	}

	// A first-degree connection is recorded on the identity, never as a key or a handle.
	if err = erin.SetExtraProfileMeta(ctx, map[string]any{"com.beeper.bridge.identifiers": []string{"linkedin:ACoAAErin1", "linkedin-degree:1"}}); err != nil {
		t.Fatal(err)
	}
	var degree int
	_ = db.QueryRow(`SELECT COALESCE(json_extract(extra, '$.`+store.ConnectionDegreeField+`'), 0) FROM most_identity WHERE id = ?`, ei.ID).Scan(&degree)
	if degree != 1 {
		t.Errorf("connection degree = %d", degree)
	}
	if keys, _ := st.IdentityKeys(ctx, ei.ID); len(keys) != 0 {
		t.Errorf("the degree became a key: %v", keys)
	}
	// Another network's identifier of the same shape means nothing.
	if err = ana.SetExtraProfileMeta(ctx, map[string]any{"com.beeper.bridge.identifiers": []string{"linkedin-degree:1"}}); err != nil {
		t.Fatal(err)
	}
	degree = 0
	_ = db.QueryRow(`SELECT COALESCE(json_extract(extra, '$.`+store.ConnectionDegreeField+`'), 0) FROM most_identity WHERE id = ?`, ident.ID).Scan(&degree)
	if degree != 0 {
		t.Errorf("an Instagram identity got a LinkedIn degree")
	}
}
