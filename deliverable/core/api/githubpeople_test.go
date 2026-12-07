package api

import (
	"context"
	"os"
	"testing"

	"most/core/store"
)

// TestGitHubSystemIdentitiesRemovedOnUpgrade (github.md "GitHub addresses are not people"): the
// one-time upgrade removes identities of GitHub's repository, reason and notification addresses
// and of bots, and system-address keys of cards, while the items keep their text and a real
// person keeps their identity.
func TestGitHubSystemIdentitiesRemovedOnUpgrade(t *testing.T) {
	ctx := context.Background()
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	c, err := New(Config{DataDir: t.TempDir(), LogLevel: "debug", Networks: []string{"none"}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Shutdown()
	st := c.Store
	if err = st.UpsertAccount(ctx, &store.Account{ID: "gmail:alice@example.com", Kind: "email", Network: "gmail", LoginID: "alice@example.com"}); err != nil {
		t.Fatal(err)
	}
	convID, _, _ := st.EnsureConversation(ctx, "gmail:alice@example.com/thread/1", "gmail:alice@example.com", "email_thread")
	ident := func(network, native string) int64 {
		id, _, err := st.EnsureIdentity(ctx, network, native, "")
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	repo := ident("gmail", "api@noreply.github.com")
	_ = st.SetIdentityName(ctx, repo, "example-org/api")
	notif := ident("gmail", "notifications@github.com")
	bob := ident("gmail", "bob@example.com")
	bot := ident("github", "dependabot[bot]")
	card := ident("androidcontacts", "device/1")
	_ = st.AddIdentityKey(ctx, card, "email", "noreply@github.com")
	_ = st.AddIdentityKey(ctx, card, "email", "carol@example.com")
	it := &store.Item{AccountID: "gmail:alice@example.com", ConversationID: convID, Kind: "email", NativeID: "m1", TS: 1, Summary: "PR #12", SenderIdentityID: &notif}
	if _, err = st.InsertItem(ctx, it, false); err != nil {
		t.Fatal(err)
	}
	_ = st.AddItemIdentity(ctx, it.ID, repo, "to")
	_ = st.AddItemIdentity(ctx, it.ID, bob, "cc")

	_ = st.SetMeta(ctx, "migrated:github_system_identities_v1", "")
	c.removeGitHubSystemIdentities()

	for _, id := range []int64{repo, notif, bot} {
		if got, _ := st.GetIdentity(ctx, id); got != nil {
			t.Fatalf("identity %s was not removed", got.NativeID)
		}
	}
	if got, _ := st.GetIdentity(ctx, bob); got == nil {
		t.Fatal("a real person was removed")
	}
	keys, _ := st.IdentityKeys(ctx, card)
	if len(keys) != 1 || keys[0][1] != "carol@example.com" {
		t.Fatalf("card keys = %v", keys)
	}
	kept, _ := st.ItemByNativeID(ctx, "m1")
	if kept == nil || kept.Summary != "PR #12" || kept.SenderIdentityID != nil {
		t.Fatalf("item = %+v", kept)
	}
	if v, _ := st.Meta(ctx, "migrated:github_system_identities_v1"); v != "1" {
		t.Fatal("the upgrade is not marked done")
	}
}
