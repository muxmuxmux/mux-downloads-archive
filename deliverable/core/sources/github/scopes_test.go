package github

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"most/core/sources"
	"most/core/sources/github/githubtest"
	"most/core/store"
)

// newAliceFixture is a fixture signed in as the fictional user alice.
func newAliceFixture(t *testing.T) *fixture {
	t.Helper()
	writeGap = time.Millisecond
	gh := githubtest.New(token)
	gh.Login = "alice"
	t.Cleanup(gh.Close)
	s := openStore(t)
	f := &fixture{gh: gh, s: s, sink: &testSink{}, now: time.Now()}
	_ = s.UpsertAccount(context.Background(), &store.Account{ID: "github:alice", Kind: "code", Network: Network, LoginID: "alice"})
	f.acc = New(Options{Login: "alice", Token: token, Store: s, Sink: f.sink, Log: zerolog.Nop(), API: gh.URL,
		Now: func() time.Time { return f.now }})
	return f
}

func (f *fixture) lastState() string {
	f.sink.mu.Lock()
	defer f.sink.mu.Unlock()
	if len(f.sink.states) == 0 {
		return ""
	}
	return f.sink.states[len(f.sink.states)-1]
}

// TestMissingScopesNeedReauthButInboxWorks (github.md "New permissions"): a token without read:org
// and read:user keeps syncing its inbox, but the account shows "GitHub needs new permissions: Sign
// in again" until GitHub lists the scopes; adding them to the same token turns it green again.
func TestMissingScopesNeedReauthButInboxWorks(t *testing.T) {
	ctx := context.Background()
	f := newAliceFixture(t)
	f.gh.Scopes = "notifications, repo"
	past := f.now.Add(-2 * time.Hour)
	f.gh.Add(&githubtest.Thread{Repo: "example-org/api", Number: 3, Type: "Issue", Title: "Cache", User: "bob", Body: "Hi",
		Created: past, Reason: "mention", Unread: true, Updated: past})
	err := f.acc.Poll(ctx)
	f.acc.reportPoll(ctx, err)
	if err != nil {
		t.Fatal(err)
	}
	if got := f.lastState(); got != sources.StateNeedsReauth+" "+NeedsReauthMessage {
		t.Fatalf("state = %q", got)
	}
	if miss := f.acc.MissingScopes(); strings.Join(miss, ",") != "read:org,read:user" {
		t.Fatalf("missing = %v", miss)
	}
	ref := store.GitHubThreadRef{AccountID: "github:alice", Owner: "example-org", Repo: "api", Type: "issue", Number: 3}
	if items, _ := f.s.ConversationItems(ctx, f.conv(t, ref).ID); len(items) != 1 {
		t.Fatalf("the inbox did not sync: %d items", len(items))
	}
	// The user ticks the scopes on the same classic token: the next poll sees them.
	f.gh.Lock(func() { f.gh.Scopes = "notifications, repo, read:org, read:user" })
	f.gh.Touch()
	f.now = f.now.Add(2 * time.Minute)
	err = f.acc.Poll(ctx)
	f.acc.reportPoll(ctx, err)
	if err != nil || f.lastState() != sources.StateConnected+" " {
		t.Fatalf("state = %q, %v", f.lastState(), err)
	}
}

// TestBotsAreNotIdentities (github.md "Sync", Apps are not authors): a comment by a bot shows its
// login but makes no identity.
func TestBotsAreNotIdentities(t *testing.T) {
	ctx := context.Background()
	f := newAliceFixture(t)
	past := f.now.Add(-2 * time.Hour)
	th := f.gh.Add(&githubtest.Thread{Repo: "example-org/api", Number: 4, Type: "Issue", Title: "Bump deps", User: "dependabot[bot]", Body: "Bumps x",
		Created: past, Reason: "subscribed", Unread: true, Updated: past})
	f.gh.AddComment(th, "bob", "Thanks", past.Add(time.Minute))
	f.poll(t)
	ref := store.GitHubThreadRef{AccountID: "github:alice", Owner: "example-org", Repo: "api", Type: "issue", Number: 4}
	items, _ := f.s.ConversationItems(ctx, f.conv(t, ref).ID)
	if len(items) != 2 || items[0].SenderIdentityID != nil || items[1].SenderIdentityID == nil {
		t.Fatalf("items = %+v", items)
	}
	if p, _ := DecodePayload(items[0].Payload); p.Author != "dependabot[bot]" {
		t.Fatalf("the bot's login is not kept: %+v", p)
	}
	var n int
	_ = f.s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_identity WHERE native_id LIKE '%[bot]'`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d bot identities", n)
	}
}
