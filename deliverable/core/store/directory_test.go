package store

import (
	"context"
	"strings"
	"testing"
)

// TestDirectoryPass covers a directory import (directory.md "Provenance"): names only fill empty
// ones, keys and provenance are written, a finished pass removes what it did not see, and orphaned
// directory identities are collected while chat participants stay.
func TestDirectoryPass(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	if err := s.UpsertAccount(ctx, &Account{ID: "telegram:1", Kind: "chat", Network: "telegram"}); err != nil {
		t.Fatal(err)
	}
	chatID, _, _ := s.EnsureIdentity(ctx, "telegram", "11", "")
	_ = s.SetIdentityName(ctx, chatID, "Eve (chat)")
	conv, _, _ := s.EnsureConversation(ctx, "!tg", "telegram:1", "dm")
	if err := s.AddConversationIdentity(ctx, conv, chatID); err != nil {
		t.Fatal(err)
	}
	ids, err := s.ImportIdentities(ctx, "telegram:1", OriginDirectory, 1, []DirectoryEntry{
		{Network: "telegram", NativeID: "11", Name: "Eve Ford", Relation: "contact", Keys: [][2]string{{"phone", "+16135550001"}}},
		{Network: "telegram", NativeID: "12", Name: "Nadja Bell", Relation: "contact", Extra: map[string]string{"handle": "nadjab"}},
	})
	if err != nil || len(ids) != 2 || ids[0] != chatID {
		t.Fatalf("import: %v %v", ids, err)
	}
	if ident, _ := s.GetIdentity(ctx, chatID); ident.DisplayName != "Eve (chat)" {
		t.Errorf("directory overwrote a chat name: %q", ident.DisplayName)
	}
	if keys, _ := s.IdentityKeys(ctx, chatID); len(keys) != 1 {
		t.Errorf("keys: %v", keys)
	}
	if hits, _ := s.SearchIdentityIDs(ctx, "nadjab", 5); len(hits) != 1 || hits[0] != ids[1] {
		t.Errorf("handle search: %v", hits)
	}
	if hits, _ := s.SearchIdentityIDs(ctx, "613-555", 5); len(hits) != 1 || hits[0] != chatID {
		t.Errorf("phone search: %v", hits)
	}
	srcs, _ := s.IdentitySources(ctx, ids)
	if len(srcs[chatID]) != 2 || len(srcs[ids[1]]) != 1 || srcs[ids[1]][0].Relation != "contact" {
		t.Fatalf("sources: %+v", srcs)
	}
	// Pass 2 sees nobody: both directory rows go, the orphan identity too, the chat one stays.
	if n, err := s.FinishDirectoryPass(ctx, "telegram:1", 2); err != nil || n != 2 {
		t.Fatalf("finish: %d %v", n, err)
	}
	if ident, _ := s.GetIdentity(ctx, ids[1]); ident != nil {
		t.Error("orphaned directory identity kept")
	}
	if ident, _ := s.GetIdentity(ctx, chatID); ident == nil {
		t.Error("chat identity collected")
	}
}

// TestSearchExpiry: unused search results expire; used ones become lookups and stay.
func TestSearchExpiry(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	ids, err := s.ImportIdentities(ctx, "linkedin:me", OriginSearch, 0, []DirectoryEntry{
		{Network: "linkedin", NativeID: "ACoAA1", Name: "Nadja Ford"},
		{Network: "linkedin", NativeID: "ACoAA2", Name: "Nadja Bell"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.UseIdentity(ctx, ids[0], "linkedin:me"); err != nil {
		t.Fatal(err)
	}
	if n, err := s.ExpireSearchSources(ctx, now()+1); err != nil || n != 1 {
		t.Fatalf("expire: %d %v", n, err)
	}
	if ident, _ := s.GetIdentity(ctx, ids[1]); ident != nil {
		t.Error("unused search result kept")
	}
	if ident, _ := s.GetIdentity(ctx, ids[0]); ident == nil {
		t.Error("used search result collected")
	}
}

// TestProfileAccounts: live search asks a custom profile's member accounts, Global the accounts no
// custom profile claims, and Everything every account (directory.md "Live search").
func TestProfileAccounts(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	for _, id := range []string{"slack:work", "whatsapp:1", "linkedin:me"} {
		network, _, _ := strings.Cut(id, ":")
		if err := s.UpsertAccount(ctx, &Account{ID: id, Kind: "chat", Network: network}); err != nil {
			t.Fatal(err)
		}
	}
	work, err := s.CreateProfile(ctx, "Work", "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"slack:work", "linkedin:me"} {
		if err = s.SetAccountMember(ctx, work.ID, id, true); err != nil {
			t.Fatal(err)
		}
	}
	got, all, err := s.ProfileAccounts(ctx, work.ID)
	if err != nil || all || len(got) != 2 || !got["slack:work"] || !got["linkedin:me"] {
		t.Errorf("work: %v %v %v", got, all, err)
	}
	got, all, _ = s.ProfileAccounts(ctx, GlobalProfile)
	if all || len(got) != 1 || !got["whatsapp:1"] {
		t.Errorf("global: %v %v", got, all)
	}
	if _, all, _ = s.ProfileAccounts(ctx, EverythingProfile); !all {
		t.Error("everything is not all accounts")
	}
}

// TestImportFiresOnlyOnChange: importing the same page again does not ask for regrouping, so a
// weekly pass or a repeated search over known people costs no recompute.
func TestImportFiresOnlyOnChange(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	fired := 0
	s.Hooks.IdentityChanged = func(int64) { fired++ }
	page := []DirectoryEntry{{Network: "telegram", NativeID: "11", Name: "Eve Ford", Relation: "contact", Keys: [][2]string{{"phone", "+16135550001"}}}}
	if _, err := s.ImportIdentities(ctx, "telegram:1", OriginDirectory, 1, page); err != nil || fired != 1 {
		t.Fatalf("first import: fired %d, %v", fired, err)
	}
	if _, err := s.ImportIdentities(ctx, "telegram:1", OriginDirectory, 2, page); err != nil || fired != 1 {
		t.Fatalf("same page again: fired %d, %v", fired, err)
	}
	page[0].Keys = append(page[0].Keys, [2]string{"email", "eve@example.com"})
	if _, _ = s.ImportIdentities(ctx, "telegram:1", OriginDirectory, 3, page); fired != 2 {
		t.Fatalf("new key: fired %d", fired)
	}
	if _, _ = s.ImportIdentities(ctx, "telegram:2", OriginDirectory, 1, page); fired != 3 {
		t.Fatalf("new account: fired %d", fired)
	}
}
