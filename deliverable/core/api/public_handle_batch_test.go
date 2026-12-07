package api

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"most/core/people"
	"most/core/store"
)

const batchAccount = "linkedin:work-fixture"

// liveAndConnection seeds the account's imported connection and a first-degree live chat record of
// the same name, which the people engine suggests together.
func liveAndConnection(t *testing.T, c *Core) (live, connection int64) {
	t.Helper()
	ctx := c.ctx
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: batchAccount, Network: "linkedin", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	receipt := store.LinkedInArchiveReceipt{ContentHash: strings.Repeat("d", 64)}
	if _, _, err := c.Store.ReplaceLinkedInArchive(ctx, batchAccount, []store.DirectoryEntry{{
		Network: "linkedin", NativeID: "owner/" + batchAccount + "/erin", Name: "Erin Example", Relation: "connection",
		Extra: map[string]string{"export_url": "https://www.linkedin.com/in/erin-example/"},
	}}, nil, nil, receipt); err != nil {
		t.Fatal(err)
	}
	if err := c.Store.DB.QueryRowContext(ctx, `SELECT id FROM most_identity WHERE native_id = ?`, "owner/"+batchAccount+"/erin").Scan(&connection); err != nil {
		t.Fatal(err)
	}
	var err error
	if live, _, err = c.Store.EnsureIdentity(ctx, "linkedin", "ACoAAErin1", ""); err != nil {
		t.Fatal(err)
	}
	_ = c.Store.SetIdentityName(ctx, live, "Erin Example")
	_ = c.Store.SetIdentityExtraField(ctx, live, store.ConnectionDegreeField, 1)
	if err = c.Store.AddIdentitySource(ctx, live, batchAccount, store.OriginChat, "", 0); err != nil {
		t.Fatal(err)
	}
	conv, _, err := c.Store.EnsureConversation(ctx, "!erin-dm:most.local", batchAccount, "dm")
	if err != nil {
		t.Fatal(err)
	}
	_ = c.Store.AddConversationIdentity(ctx, conv, live)
	if _, err = c.people.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	return live, connection
}

func batchPersonOf(t *testing.T, c *Core, identity int64) int64 {
	t.Helper()
	p, err := people.Resolve(c.ctx, c.Store, identity)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func suggestedTogether(t *testing.T, c *Core, a, b int64) bool {
	pa, pb := personOf(t, c, a), personOf(t, c, b)
	for _, s := range c.people.Suggestions() {
		if s.PersonIDs == [2]int64{pa, pb} || s.PersonIDs == [2]int64{pb, pa} {
			return true
		}
	}
	return false
}

// A background batch reads the live record's public slug; matching the export's profile URL, the
// records join and the suggestion disappears. The member is never read again.
func TestBackgroundSlugBatchJoinsMatchingConnection(t *testing.T) {
	c, _ := newBareCore(t)
	live, connection := liveAndConnection(t, c)
	if !suggestedTogether(t, c, live, connection) {
		t.Fatal("fixture: the live record and the connection were not suggested")
	}
	target := &bridgeTarget{network: "linkedin", accountID: batchAccount}
	var asked [][]string
	fetch := func(_ context.Context, ids []string) (map[string]string, error) {
		asked = append(asked, ids)
		return map[string]string{"ACoAAErin1": "Erin-Example"}, nil
	}
	if n, err := c.publicHandleBatch(c.ctx, target, false, fetch); err != nil || n != 1 || len(asked) != 1 || len(asked[0]) != 1 {
		t.Fatalf("batch read %d members, asked %v: %v", n, asked, err)
	}
	if _, err := c.people.Recompute(c.ctx); err != nil {
		t.Fatal(err)
	}
	if personOf(t, c, live) != personOf(t, c, connection) {
		t.Fatal("the matching slug did not join the live record and the connection")
	}
	// Once read, the member is not a candidate any more.
	_ = c.Store.SetSourceStateJSON(c.ctx, batchAccount, publicHandleBatchKey, publicHandleBatchState{})
	if n, _ := c.publicHandleBatch(c.ctx, target, false, fetch); n != 0 || len(asked) != 1 {
		t.Error("a member already read was requested again")
	}
}

// A slug that differs from the export's profile URL joins nothing: the suggestion stays, so a
// namesake is never merged.
func TestBackgroundSlugBatchMismatchKeepsSuggestion(t *testing.T) {
	c, _ := newBareCore(t)
	live, connection := liveAndConnection(t, c)
	target := &bridgeTarget{network: "linkedin", accountID: batchAccount}
	fetch := func(context.Context, []string) (map[string]string, error) {
		return map[string]string{"ACoAAErin1": "erin-example-other"}, nil
	}
	if _, err := c.publicHandleBatch(c.ctx, target, false, fetch); err != nil {
		t.Fatal(err)
	}
	if _, err := c.people.Recompute(c.ctx); err != nil {
		t.Fatal(err)
	}
	if personOf(t, c, live) == personOf(t, c, connection) {
		t.Fatal("a different slug joined the records")
	}
	if !suggestedTogether(t, c, live, connection) {
		t.Error("the suggestion disappeared without a match")
	}
}

// With the daily cap, the gap or the lookup budget spent, the batch is deferred: nothing is
// requested and the member stays a candidate for a later wake.
func TestBackgroundSlugBatchDefersWhenBudgetSpent(t *testing.T) {
	c, _ := newBareCore(t)
	liveAndConnection(t, c)
	target := &bridgeTarget{network: "linkedin", accountID: batchAccount}
	calls := 0
	fetch := func(context.Context, []string) (map[string]string, error) { calls++; return nil, nil }
	today := c.now().Local().Format("2006-01-02")

	_ = c.Store.SetSourceStateJSON(c.ctx, batchAccount, publicHandleBatchKey, publicHandleBatchState{Day: today, Count: publicHandleBatchesPerDay})
	if _, err := c.publicHandleBatch(c.ctx, target, false, fetch); !errors.Is(err, errPublicHandleDeferred) || calls != 0 {
		t.Fatalf("daily cap: %v after %d calls", err, calls)
	}
	_ = c.Store.SetSourceStateJSON(c.ctx, batchAccount, publicHandleBatchKey, publicHandleBatchState{Day: today, Last: c.now().Add(-time.Minute).UnixMilli()})
	if _, err := c.publicHandleBatch(c.ctx, target, false, fetch); !errors.Is(err, errPublicHandleDeferred) || calls != 0 {
		t.Fatalf("gap: %v after %d calls", err, calls)
	}
	_ = c.Store.SetSourceStateJSON(c.ctx, batchAccount, publicHandleBatchKey, publicHandleBatchState{})
	for c.live().RunLookup(c.ctx, target, func(context.Context) error { return nil }) == nil {
	}
	if _, err := c.publicHandleBatch(c.ctx, target, false, fetch); !errors.Is(err, errPublicHandleDeferred) || calls != 0 {
		t.Fatalf("lookup budget: %v after %d calls", err, calls)
	}
	if cands, err := c.publicHandleCandidates(c.ctx, batchAccount, false); err != nil || len(cands) != 1 {
		t.Fatalf("the deferred member is no longer a candidate: %v, %v", cands, err)
	}
}
