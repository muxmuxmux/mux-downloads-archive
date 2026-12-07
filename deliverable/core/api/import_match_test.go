package api

import (
	"context"
	"strings"
	"testing"

	"most/core/sources/fileimport"
	"most/core/store"
)

// liveChat is a live identity the account chats with one to one.
func liveChat(t *testing.T, c *Core, account, network, nativeID, name, handle string, keys ...[2]string) int64 {
	t.Helper()
	ctx := c.ctx
	id, _, err := c.Store.EnsureIdentity(ctx, network, nativeID, "")
	if err != nil {
		t.Fatal(err)
	}
	_ = c.Store.SetIdentityName(ctx, id, name)
	if handle != "" {
		_ = c.Store.SetIdentityHandle(ctx, id, handle)
	}
	for _, k := range keys {
		_ = c.Store.AddIdentityKey(ctx, id, k[0], k[1])
	}
	if err = c.Store.AddIdentitySource(ctx, id, account, store.OriginChat, "", 0); err != nil {
		t.Fatal(err)
	}
	conv, _, err := c.Store.EnsureConversation(ctx, "!"+nativeID+":most.local", account, "dm")
	if err != nil {
		t.Fatal(err)
	}
	_ = c.Store.AddConversationIdentity(ctx, conv, id)
	return id
}

// A LinkedIn import joins its connections by a read slug and by email, suggests a same-name
// member whose slug differs, and counts each outcome (data-exports.md "Matching after an import").
func TestLinkedInImportMatchesAndCounts(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	owner := "linkedin:work-fixture"
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: owner, Network: "linkedin", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	erin := liveChat(t, c, owner, "linkedin", "ACoAAErin1", "Erin Example", "")
	grace := liveChat(t, c, owner, "linkedin", "ACoAAGrace1", "Grace Example", "")
	liveChat(t, c, "gmail:me", "gmail", "frank@example.com", "Frank Example", "", [2]string{"email", "frank@example.com"})
	entries, err := fileimport.DirectoryEntries(fileimport.LinkedIn, owner, []fileimport.Record{
		{Key: "erin", Name: "Erin Example", URL: "https://www.linkedin.com/in/erin-example"},
		{Key: "frank", Name: "Frank Example", URL: "https://www.linkedin.com/in/frank-example", Emails: []string{"frank@example.com"}},
		{Key: "grace", Name: "Grace Example", URL: "https://www.linkedin.com/in/grace-example"},
		{Key: "heidi", Name: "Heidi Example", URL: "https://www.linkedin.com/in/heidi-example"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = c.Store.ReplaceLinkedInArchive(ctx, owner, entries, nil, nil,
		store.LinkedInArchiveReceipt{ContentHash: strings.Repeat("e", 64)}); err != nil {
		t.Fatal(err)
	}
	target := &bridgeTarget{network: "linkedin", accountID: owner}
	var asked []string
	c.readImportHandles(ctx, target, func(_ context.Context, ids []string) (map[string]string, error) {
		asked = append(asked, ids...)
		return map[string]string{"ACoAAErin1": "erin-example", "ACoAAGrace1": "grace-someone-else"}, nil
	})
	if len(asked) != 2 {
		t.Fatalf("the import read %d members, want the 2 with a connection's name", len(asked))
	}
	match, err := c.countImportMatch(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if match != (store.ImportMatch{Joined: 2, Suggested: 1, Unmatched: 1}) {
		t.Fatalf("match = %+v", match)
	}
	status, _ := c.Store.FileImportStatus(ctx, store.FileImportAccountID(owner))
	if status.Match == nil || *status.Match != match {
		t.Errorf("the counts were not kept with the import: %+v", status.Match)
	}
	if batchPersonOf(t, c, grace) == batchPersonOf(t, c, erin) {
		t.Error("fixture: unrelated members joined")
	}
}

// An Instagram import joins by a unique username, and a Facebook import by a unique exact name.
func TestInstagramAndFacebookImportsMatch(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	ig, fb := "instagram:me-fixture", "messenger:me-fixture"
	for _, a := range []store.Account{{ID: ig, Network: "instagram", Kind: "chat"}, {ID: fb, Network: "messenger", Kind: "chat"}} {
		if err := c.Store.UpsertAccount(ctx, &a); err != nil {
			t.Fatal(err)
		}
	}
	liveChat(t, c, ig, "instagram", "178001", "Erin E.", "erin.example")
	liveChat(t, c, fb, "messenger", "100001", "Ivan Example", "")
	igEntries, _ := fileimport.DirectoryEntries(fileimport.Instagram, ig, []fileimport.Record{
		{Key: "erin", Name: "Erin Example", Handle: "erin.example", Relation: "follower"},
		{Key: "zed", Name: "Zed Example", Handle: "zed.example", Relation: "follower"},
	})
	if _, err := c.Store.ReplaceFileImport(ctx, ig, igEntries); err != nil {
		t.Fatal(err)
	}
	fbEntries, _ := fileimport.DirectoryEntries(fileimport.Facebook, fb, []fileimport.Record{
		{Key: "ivan", Name: "Ivan Example"},
	})
	if _, err := c.Store.ReplaceFileImport(ctx, fb, fbEntries); err != nil {
		t.Fatal(err)
	}
	if m, err := c.countImportMatch(ctx, ig); err != nil || m != (store.ImportMatch{Joined: 1, Unmatched: 1}) {
		t.Errorf("Instagram match = %+v, %v", m, err)
	}
	if m, err := c.countImportMatch(ctx, fb); err != nil || m != (store.ImportMatch{Joined: 1}) {
		t.Errorf("Facebook match = %+v, %v", m, err)
	}
}
