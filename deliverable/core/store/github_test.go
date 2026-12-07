package store

import (
	"context"
	"testing"
	"time"
)

func TestGitHubNativeIDAndRepoKeys(t *testing.T) {
	ref := GitHubThreadRef{AccountID: "github:matus", Owner: "Initech", Repo: "API", Type: "pull", Number: 412}
	id := ref.NativeID()
	if id != "github:matus/initech/api/pull/412" {
		t.Fatalf("native id = %q", id)
	}
	got, ok := ParseGitHubNativeID(id)
	if !ok || got.FullName() != "initech/api" || got.Number != 412 || got.Type != "pull" || got.AccountID != "github:matus" {
		t.Fatalf("parsed = %+v %v", got, ok)
	}
	for _, bad := range []string{"gmail:x/thread/1", "github:matus/a/b/commit/1", "github:matus/a/b/issue/x", "github:matus/a/issue/1"} {
		if _, ok := ParseGitHubNativeID(bad); ok {
			t.Fatalf("%q parsed", bad)
		}
	}
	acc, owner, name, ok := ParseRepoKey(RepoKey("github:matus", "Initech", "*"))
	if !ok || acc != "github:matus" || owner != "initech" || name != "*" {
		t.Fatalf("repo key = %q %q %q %v", acc, owner, name, ok)
	}
}

// ghConv adds one active GitHub thread conversation.
func ghConv(t *testing.T, s *Store, account, owner, repo string, n int, unread bool) int64 {
	t.Helper()
	ctx := context.Background()
	ref := GitHubThreadRef{AccountID: account, Owner: owner, Repo: repo, Type: "issue", Number: n}
	id, _, err := s.EnsureConversation(ctx, ref.NativeID(), account, "thread")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SetConversationThread(ctx, id, "standalone", nil); err != nil {
		t.Fatal(err)
	}
	if _, err = s.InsertItem(ctx, &Item{AccountID: account, ConversationID: id, Kind: "github", NativeID: ref.NativeID() + "/c",
		TS: time.Now().Add(-time.Duration(n) * time.Minute).UnixMilli(), Summary: "comment"}, unread); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestRepoMembersClaimGitHubThreads(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	_ = s.UpsertAccount(ctx, &Account{ID: "github:matus", Kind: "code", Network: GitHubNetwork, LoginID: "matus"})
	_ = s.UpsertAccount(ctx, &Account{ID: "github:matus-work", Kind: "code", Network: GitHubNetwork, LoginID: "matus-work"})
	api := ghConv(t, s, "github:matus-work", "initech", "api", 1, true)
	web := ghConv(t, s, "github:matus-work", "initech", "web", 2, false)
	own := ghConv(t, s, "github:matus", "matus", "most", 3, true)
	// The same initech repo seen from the personal account is a different conversation.
	personalAPI := ghConv(t, s, "github:matus", "initech", "api", 4, false)

	work, _ := s.CreateProfile(ctx, "Work", "briefcase", "blue")
	personal, _ := s.CreateProfile(ctx, "Personal", "house", "green")
	if err := s.SetRepoMember(ctx, work.ID, "github:matus-work", "Initech", "*", true); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRepoMember(ctx, personal.ID, "github:matus", "matus", "most", true); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRepoMember(ctx, GlobalProfile, "github:matus", "matus", "most", true); err == nil {
		t.Fatal("Global took a member")
	}

	m, err := s.LoadMembership(ctx)
	if err != nil {
		t.Fatal(err)
	}
	lite := func(id int64) *Conversation {
		c, err := s.ConversationLite(ctx, id)
		if err != nil || c == nil {
			t.Fatal(err)
		}
		return c
	}
	for _, tc := range []struct {
		conv int64
		want string
	}{{api, work.ID}, {web, work.ID}, {own, personal.ID}, {personalAPI, GlobalProfile}} {
		if got := m.Of(lite(tc.conv)); len(got) != 1 || got[0] != tc.want {
			t.Fatalf("conversation %d in %v, want %s", tc.conv, got, tc.want)
		}
	}

	// The profile's members list the repository with its account.
	p, _ := s.GetProfile(ctx, work.ID)
	if len(p.Members) != 1 || p.Members[0].Repo != "initech/*" || p.Members[0].AccountID != "github:matus-work" {
		t.Fatalf("members = %+v", p.Members)
	}

	// An organization member outranks another profile's member of the whole account: not ambiguous.
	if err = s.SetAccountMember(ctx, personal.ID, "github:matus-work", true); err != nil {
		t.Fatal(err)
	}
	matches, err := s.ProfileMatches(ctx, work.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 2 || matches[0].Ambiguous || matches[0].Reason != "repository" || len(matches[0].Repos) != 1 {
		t.Fatalf("matches = %+v", matches[0])
	}
	if o := matches[0].Others; len(o) != 0 {
		t.Fatalf("others = %+v", o)
	}
	if out := matches[0].Outranks; len(out) != 1 || out[0] != personal.ID {
		t.Fatalf("outranks = %v", out)
	}
	if sc := matches[0].Scopes; len(sc) != 1 || sc[0] != "repo:github:matus-work/initech/*" {
		t.Fatalf("scopes = %v", sc)
	}

	// The hub filters to one repository or a whole owner.
	threads, err := s.ListThreads(ctx, HubFilter{Repos: []string{RepoKey("github:matus-work", "initech", "api")}})
	if err != nil {
		t.Fatal(err)
	}
	if len(threads) != 1 || threads[0].ConversationID != api || len(threads[0].GitHubRepos) != 1 || threads[0].GitHubRepos[0] != "initech/api" {
		t.Fatalf("repo filter = %+v", threads)
	}
	threads, _ = s.ListThreads(ctx, HubFilter{Repos: []string{"repo:github:matus-work/initech/*"}})
	if len(threads) != 2 {
		t.Fatalf("owner filter = %d threads", len(threads))
	}

	// Repositories seen, newest first, scoped to a profile.
	repos, err := s.GitHubRepos(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(repos) != 4 || repos[0].Repo != "initech/api" || repos[0].AccountID != "github:matus-work" || repos[0].UnreadThreads != 1 {
		t.Fatalf("repos = %+v", repos[0])
	}
	// Personal has the rest of the work account; initech is Work's.
	repos, _ = s.GitHubRepos(ctx, "", personal.ID)
	if len(repos) != 1 || repos[0].Repo != "matus/most" {
		t.Fatalf("personal repos = %d", len(repos))
	}
	conv, _ := s.GetConversation(ctx, own)
	if conv.GitHubRepo != "matus/most" {
		t.Fatalf("github_repo = %q", conv.GitHubRepo)
	}
}
