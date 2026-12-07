package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/sources/fileimport"
	"most/core/store"
)

func TestVerifyLinkedInOpen(t *testing.T) {
	candidate := func(id, slug string) *bridgev2.ResolveIdentifierResponse {
		result := &bridgev2.ResolveIdentifierResponse{UserID: networkid.UserID(id)}
		if slug != "" {
			result.UserInfo = &bridgev2.UserInfo{Identifiers: []string{"linkedin-public:" + slug}}
		}
		return result
	}
	first, other := candidate("first", "alice-%C3%A9"), candidate("other", "another-alice")
	missing := candidate("missing", "")
	var oversized []*bridgev2.ResolveIdentifierResponse
	for i := range publicHandleBatchSize + 1 {
		oversized = append(oversized, candidate(fmt.Sprint(i), ""))
	}
	for _, tc := range []struct {
		name    string
		results []*bridgev2.ResolveIdentifierResponse
		read    []string
		slugs   map[string]string
		err     error
		want    *bridgev2.ResolveIdentifierResponse
	}{
		{name: "exact with dedup", results: []*bridgev2.ResolveIdentifierResponse{first, first, other}, want: first},
		{name: "verified from batch", results: []*bridgev2.ResolveIdentifierResponse{other, missing}, read: []string{"missing"}, slugs: map[string]string{"missing": "ALICE-é"}, want: missing},
		{name: "two members with same slug", results: []*bridgev2.ResolveIdentifierResponse{first, missing}, read: []string{"missing"}, slugs: map[string]string{"missing": "alice-é"}},
		{name: "unresolved candidate", results: []*bridgev2.ResolveIdentifierResponse{first, missing}, read: []string{"missing"}},
		{name: "conflicting duplicate", results: []*bridgev2.ResolveIdentifierResponse{first, candidate("first", "someone-else")}},
		{name: "namesake only", results: []*bridgev2.ResolveIdentifierResponse{other}},
		{name: "failed batch", results: []*bridgev2.ResolveIdentifierResponse{missing}, read: []string{"missing"}, err: errors.New("request failed")},
		{name: "oversized response", results: oversized},
		{name: "empty response"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			got := verifyLinkedInOpen("alice-é", tc.results, func(ids []string) (map[string]string, error) {
				calls++
				if !slices.Equal(ids, tc.read) {
					t.Fatalf("read = %v, want %v", ids, tc.read)
				}
				return tc.slugs, tc.err
			})
			if got != tc.want || (calls == 1) != (len(tc.read) != 0) || calls > 1 {
				t.Fatalf("match = %v, want %v, read calls = %d", got, tc.want, calls)
			}
		})
	}
}

func TestLinkedInOpenSharesChecksAndCachesFailure(t *testing.T) {
	now := time.Now()
	c := &Core{cfg: Config{Now: func() time.Time { return now }}}
	key := linkedInOpenKey{"linkedin:owner", 1, "alice-fixture"}
	entered, release := make(chan struct{}), make(chan struct{})
	unavailable := linkedInOpenResult{State: "unavailable"}
	var pending sync.WaitGroup
	pending.Go(func() {
		c.shareLinkedInOpen(context.Background(), key, func() linkedInOpenResult {
			close(entered)
			<-release
			return unavailable
		})
	})
	<-entered
	pending.Go(func() {
		got := c.shareLinkedInOpen(context.Background(), key, func() linkedInOpenResult {
			t.Error("duplicate request")
			return linkedInOpenResult{}
		})
		if got != unavailable {
			t.Errorf("shared result = %+v", got)
		}
	})
	close(release)
	pending.Wait()
	now = now.Add(linkedInOpenCooldown)
	available := linkedInOpenResult{State: "available", PersonID: 1}
	if got := c.shareLinkedInOpen(context.Background(), key, func() linkedInOpenResult { return available }); got != available {
		t.Fatalf("expired result = %+v", got)
	}
}

func TestLinkedInOpenScopesAndUsesExistingGrouping(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	const owner = "linkedin:owner"
	const other = "linkedin:other"
	for _, account := range []string{owner, other} {
		if err := c.Store.UpsertAccount(ctx, &store.Account{ID: account, Network: "linkedin", Kind: "chat"}); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := fileimport.DirectoryEntries(fileimport.LinkedIn, owner, []fileimport.Record{
		{Key: "alice", Name: "Alice Fixture", URL: "https://ca.linkedin.com/in/alice-fixture/"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Store.ReplaceFileImport(ctx, owner, entries); err != nil {
		t.Fatal(err)
	}
	if _, err = c.people.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	var personID int64
	if err := c.Store.DB.QueryRowContext(ctx, `
		SELECT pi.person_id FROM most_person_identity pi JOIN most_identity i ON i.id=pi.identity_id
		WHERE i.network='linkedin' AND i.native_id=?`, entries[0].NativeID).Scan(&personID); err != nil {
		t.Fatal(err)
	}
	var profile store.Profile
	if err := json.Unmarshal(call(t, c, "profiles.create", map[string]any{"name": "Separate"}), &profile); err != nil {
		t.Fatal(err)
	}
	call(t, c, "profiles.set_account", map[string]any{"profile_id": profile.ID, "account_id": other, "member": true})
	if _, ok := c.linkedInContact(ctx, personID, profile.ID); ok {
		t.Fatal("an unrelated account's profile can hydrate the import")
	}
	contact, ok := c.linkedInContact(ctx, personID, store.EverythingProfile)
	if !ok || contact.account != owner || contact.available {
		t.Fatalf("unexpected import target: %+v", contact)
	}
	var status linkedInOpenResult
	params := map[string]any{"person_id": personID, "profile_id": store.EverythingProfile}
	if err := json.Unmarshal(call(t, c, "person.linkedin_open", params), &status); err != nil || status.State != "unavailable" {
		t.Fatalf("disconnected result = %+v, %v", status, err)
	}
	entry := store.DirectoryEntry{Network: "linkedin", NativeID: "member-alice",
		Name: "Alice Fixture", Extra: map[string]string{"handle": contact.slug}}
	otherIDs, err := c.Store.ImportIdentities(ctx, other, store.OriginSearch, 0, []store.DirectoryEntry{{
		Network: "linkedin", NativeID: "member-namesake", Name: entry.Name, Extra: entry.Extra,
	}})
	if err != nil {
		t.Fatal(err)
	}
	canonical, err := c.saveLinkedInOpen(ctx, contact, entry)
	if err != nil || canonical == 0 {
		t.Fatalf("save verified candidate = %d, %v", canonical, err)
	}
	if batchPersonOf(t, c, otherIDs[0]) == canonical {
		t.Fatal("an identity from another account joined the imported person")
	}
	params["person_id"] = canonical
	if err := json.Unmarshal(call(t, c, "person.linkedin_open", params), &status); err != nil || status.State != "available" || status.PersonID != canonical {
		t.Fatalf("available result = %+v, %v", status, err)
	}
}
