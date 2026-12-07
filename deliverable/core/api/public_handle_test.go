package api

import (
	"context"
	"testing"

	"most/core/people"
	"most/core/store"
)

// An opened LinkedIn result's public profile slug is read once per member and account, saved as
// its handle, and never requested again (data-exports.md "File imports").
func TestOpenedResultPublicHandleIsReadOnce(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	target := &bridgeTarget{network: "linkedin", accountID: "linkedin:work-fixture"}
	ids, err := c.Store.ImportIdentities(ctx, target.accountID, store.OriginLookup, 0, []store.DirectoryEntry{
		{Network: "linkedin", NativeID: "ACoAAErin1", Name: "Erin Example"},
		{Network: "linkedin", NativeID: "ACoAAFrank1", Name: "Frank Example", Extra: map[string]string{"handle": "frank-example"}},
		{Network: "linkedin", NativeID: "ACoAAGrace1", Name: "Grace Example"},
	})
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	fetch := func(slug string) func(context.Context) (string, error) {
		return func(context.Context) (string, error) { calls++; return slug, nil }
	}

	c.recordPublicHandle(target, ids[0], "ACoAAErin1", fetch("erin-example"))
	if handle, _ := c.Store.IdentityHandle(ctx, ids[0]); handle != "erin-example" || calls != 1 {
		t.Fatalf("handle = %q after %d requests", handle, calls)
	}
	c.recordPublicHandle(target, ids[0], "ACoAAErin1", fetch("erin-example"))
	if calls != 1 {
		t.Error("an opened result's slug was requested twice")
	}
	// A member with a public handle already needs no request.
	c.recordPublicHandle(target, ids[1], "ACoAAFrank1", fetch("frank-example"))
	if calls != 1 {
		t.Error("a member with a public handle was requested")
	}
	// A member without a public slug is remembered too, and not asked again.
	c.recordPublicHandle(target, ids[2], "ACoAAGrace1", fetch(""))
	c.recordPublicHandle(target, ids[2], "ACoAAGrace1", fetch(""))
	if handle, _ := c.Store.IdentityHandle(ctx, ids[2]); handle != "" || calls != 2 {
		t.Errorf("handle = %q after %d requests", handle, calls)
	}
}

// Opening a person reads public handles only for LinkedIn members who can be the user's
// connection: first-degree or explicitly looked up, through each live account that knows them.
func TestPersonViewReadsPublicHandlesOnlyForPossibleConnections(t *testing.T) {
	work := "linkedin:work-fixture"
	ids := []*people.IdentityInfo{
		{ID: 1, Network: "linkedin", NativeID: "ACoAAErin1", Sources: []*store.IdentitySource{{AccountID: work, Origin: store.OriginChat}}},
		{ID: 2, Network: "linkedin", NativeID: "ACoAAFrank1", Sources: []*store.IdentitySource{{AccountID: work, Origin: store.OriginChat}}},
		{ID: 3, Network: "linkedin", NativeID: "ACoAAGrace1", Sources: []*store.IdentitySource{{AccountID: work, Origin: store.OriginLookup}}},
		{ID: 4, Network: "linkedin", NativeID: "owner/" + work + "/erin", Sources: []*store.IdentitySource{{AccountID: store.FileImportAccountID(work), Origin: store.OriginDirectory}}},
		{ID: 5, Network: "instagram", NativeID: "erin", Sources: []*store.IdentitySource{{AccountID: "instagram:me", Origin: store.OriginLookup}}},
	}
	reads := publicHandleReads(ids, func(id int64) int {
		if id == 1 {
			return 1
		}
		return 0
	})
	got := map[int64]string{}
	for _, r := range reads {
		got[r.identity.ID] = r.account
	}
	if len(got) != 2 || got[1] != work || got[3] != work {
		t.Fatalf("reads = %v", got)
	}
}
