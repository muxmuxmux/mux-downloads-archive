package github

import (
	"context"
	"errors"
	"testing"
	"time"

	"most/core/sources/github/githubtest"
	"most/core/store"
)

func repoEventSummaries(t *testing.T, f *fixture, convID int64) []string {
	t.Helper()
	items, err := f.s.ConversationItems(context.Background(), convID)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, it := range items {
		out = append(out, it.Summary)
	}
	return out
}

// github.md "Repository events": check suites, security alerts and releases become items of one
// conversation per account and repository; only check suite failures notify.
func TestRepositoryEvents(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.poll(t) // the first sync, with an empty inbox
	at := f.now.Add(-time.Minute)
	ci := f.gh.Add(&githubtest.Thread{Repo: "example-org/api", Number: 501, Type: "CheckSuite", Title: "CI workflow run failed for main branch",
		Conclusion: "failure", Branch: "main", Reason: "ci_activity", Unread: true, Updated: at})
	f.gh.Add(&githubtest.Thread{Repo: "example-org/api", Number: 0, Type: "CheckSuite", Title: "Build workflow run timed out for dev branch",
		Reason: "ci_activity", Unread: true, Updated: at.Add(time.Second)})
	f.gh.Add(&githubtest.Thread{Repo: "example-org/web", Number: 502, Type: "CheckSuite", Title: "CI workflow run succeeded for main branch",
		Conclusion: "success", Reason: "ci_activity", Unread: true, Updated: at})
	f.gh.Add(&githubtest.Thread{Repo: "example-org/api", Type: "RepositoryDependabotAlertsThread", Title: "Bump example-lib from 1.0 to 1.1",
		Reason: "security_alert", Unread: true, Updated: at.Add(2 * time.Second)})
	f.gh.Add(&githubtest.Thread{Repo: "example-org/api", Type: "RepositoryAdvisory", Title: "Path traversal in uploads",
		Reason: "security_alert", Updated: at.Add(3 * time.Second)})
	f.gh.Add(&githubtest.Thread{Repo: "example-org/api", Number: 77, Type: "Release", Title: "Spring release", Tag: "v2.0",
		Reason: "subscribed", Unread: true, Updated: at.Add(4 * time.Second)})
	f.gh.Add(&githubtest.Thread{Repo: "example-org/api", Number: 78, Type: "Release", Title: "v2.1", DetailBroken: true,
		Reason: "subscribed", Unread: true, Updated: at.Add(5 * time.Second)})
	f.poll(t)

	ref := store.GitHubThreadRef{AccountID: "github:matus", Owner: "example-org", Repo: "api", Type: store.GitHubRepoEvents}
	if ref.NativeID() != "github:matus/example-org/api/repo" {
		t.Fatalf("native ID = %s", ref.NativeID())
	}
	if back, ok := store.ParseGitHubNativeID(ref.NativeID()); !ok || back != ref {
		t.Fatalf("parsed %+v %v", back, ok)
	}
	c := f.conv(t, ref)
	if c.Title != "example-org/api" || c.Kind != "thread" || c.GitHubRepo != "example-org/api" || c.UnreadCount != 5 || c.Archived {
		t.Fatalf("repository conversation = %+v", c)
	}
	want := []string{
		"CI failed: CI workflow run failed for main branch",
		"CI failed: Build workflow run timed out for dev branch",
		"Security alert: Bump example-lib from 1.0 to 1.1",
		"Security alert: Path traversal in uploads",
		"Released Spring release",
		"Released v2.1",
	}
	got := repoEventSummaries(t, f, c.ID)
	if len(got) != len(want) {
		t.Fatalf("items = %q", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("item %d = %q, want %q", i, got[i], want[i])
		}
	}
	items, _ := f.s.ConversationItems(ctx, c.ID)
	urls := map[string]string{}
	for _, it := range items {
		p, _ := DecodePayload(it.Payload)
		if it.SenderIdentityID != nil || it.FromMe || p.ThreadType != "repo" {
			t.Fatalf("item %q: sender %v from me %v payload %+v", it.Summary, it.SenderIdentityID, it.FromMe, p)
		}
		urls[it.Summary] = p.URL
	}
	for summary, url := range map[string]string{
		want[0]: "https://github.com/example-org/api/actions",
		want[2]: "https://github.com/example-org/api/security/dependabot",
		want[3]: "https://github.com/example-org/api/security/advisories",
		want[4]: "https://github.com/example-org/api/releases/tag/v2.0",
		want[5]: "https://github.com/example-org/api/releases",
	} {
		if urls[summary] != url {
			t.Fatalf("%q links %q, want %q", summary, urls[summary], url)
		}
	}
	// A successful check suite is no item and no conversation.
	if id, _, _ := f.s.ConversationIDByNativeID(ctx, "github:matus/example-org/web/repo"); id != 0 {
		t.Fatal("a successful check suite made a conversation")
	}
	// Only the two check suite failures notified, in the repository conversation.
	if f.sink.notified != 2 || f.sink.alerted[0] != c.ID || f.sink.alerted[1] != c.ID {
		t.Fatalf("notified %d in %v", f.sink.notified, f.sink.alerted)
	}
	th, _, err := f.acc.Thread(ctx, c)
	if err != nil || th.Reason == "" || th.URL != "https://github.com/example-org/api" {
		t.Fatalf("thread state %+v %v", th, err)
	}

	// Unchanged notifications read nothing again and add nothing.
	details := f.gh.Count("GET /repos/example-org/api/")
	f.now = f.now.Add(2 * time.Minute)
	f.gh.Touch()
	f.poll(t)
	if f.gh.Count("GET /repos/example-org/api/") != details || len(repoEventSummaries(t, f, c.ID)) != 6 {
		t.Fatal("an unchanged repository event was read or stored again")
	}

	// The same check suite failing again is a new item that notifies.
	f.gh.Lock(func() { ci.Updated, ci.Unread = f.now.Add(-time.Minute), true })
	f.poll(t)
	if n := len(repoEventSummaries(t, f, c.ID)); n != 7 || f.sink.notified != 3 {
		t.Fatalf("after a new failure: %d items, %d notified", n, f.sink.notified)
	}
	// Passing afterwards adds no item, notifies nothing, and no longer counts as unread.
	f.now = f.now.Add(time.Minute)
	f.gh.Lock(func() {
		ci.Updated, ci.Unread, ci.Conclusion, ci.Title = f.now.Add(-time.Second), true, "success", "CI workflow run succeeded for main branch"
	})
	f.poll(t)
	c = f.conv(t, ref)
	if n := len(repoEventSummaries(t, f, c.ID)); n != 7 || f.sink.notified != 3 || c.UnreadCount != 4 {
		t.Fatalf("after success: %d items, %d notified, unread %d", n, f.sink.notified, c.UnreadCount)
	}

	// Only Done is available; the rest write nothing.
	for _, action := range []string{"unsubscribe", "refresh"} {
		if err := f.acc.ThreadAction(ctx, c, action); !errors.Is(err, errRepoEventsAction) {
			t.Fatalf("%s: %v", action, err)
		}
	}
	if _, err := f.acc.Reply(ctx, c, "hello", nil); err == nil {
		t.Fatal("a reply was accepted in a repository conversation")
	}
	if err := f.acc.React(ctx, items[0], "+1", true); !errors.Is(err, errRepoEventsAction) {
		t.Fatalf("react: %v", err)
	}
	if n := f.gh.Count("PUT ") + f.gh.Count("POST "); n != 0 {
		t.Fatalf("%d writes for unavailable actions", n)
	}

	// Opening marks each unread notification with an item read on GitHub.
	if err := f.acc.MarkRead(ctx, c); err != nil {
		t.Fatal(err)
	}
	if n := f.gh.Count("PATCH /notifications/threads/"); n != 4 {
		t.Fatalf("%d notifications marked read", n)
	}
	f.poll(t)
	if c = f.conv(t, ref); c.UnreadCount != 0 {
		t.Fatalf("unread after reading = %d", c.UnreadCount)
	}

	// Done marks each one done and archives; the next new item brings the conversation back.
	if err := f.acc.ThreadAction(ctx, c, "done"); err != nil {
		t.Fatal(err)
	}
	if c = f.conv(t, ref); !c.Archived || f.gh.Count("DELETE /notifications/threads/") != 5 {
		t.Fatalf("after done: archived %v, %d deletes", c.Archived, f.gh.Count("DELETE /notifications/threads/"))
	}
	f.now = f.now.Add(time.Minute)
	f.gh.Add(&githubtest.Thread{Repo: "example-org/api", Number: 79, Type: "Release", Title: "v2.2", Tag: "v2.2",
		Reason: "subscribed", Unread: true, Updated: f.now.Add(-time.Second)})
	f.poll(t)
	if c = f.conv(t, ref); c.Archived || c.UnreadCount != 1 || f.sink.notified != 3 {
		t.Fatalf("after a new release: %+v, notified %d", c, f.sink.notified)
	}
}

// A repository event marked done elsewhere is done at the next full reconciliation.
func TestRepositoryEventsDoneElsewhere(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	alert := f.gh.Add(&githubtest.Thread{Repo: "example-org/api", Type: "RepositoryVulnerabilityAlert", Title: "Example advisory",
		Reason: "security_alert", Unread: true, Updated: f.now.Add(-time.Hour)})
	f.poll(t)
	ref := store.GitHubThreadRef{AccountID: "github:matus", Owner: "example-org", Repo: "api", Type: store.GitHubRepoEvents}
	if c := f.conv(t, ref); c.UnreadCount != 1 || f.sink.notified != 0 {
		t.Fatalf("first sync: %+v notified %d", c, f.sink.notified)
	}
	f.gh.Lock(func() { alert.Done = true })
	f.now = f.now.Add(fullEvery)
	f.poll(t)
	c := f.conv(t, ref)
	if !c.Archived || c.UnreadCount != 0 {
		t.Fatalf("after done elsewhere: %+v", c)
	}
	repos, err := f.s.GitHubRepos(ctx, "github:matus", "")
	if err != nil || len(repos) != 1 || repos[0].Repo != "example-org/api" {
		t.Fatalf("repositories = %+v %v", repos, err)
	}
}
