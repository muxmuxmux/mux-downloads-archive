package github

import (
	"context"
	"strings"
	"testing"

	"most/core/sources/github/githubtest"
)

func TestInvitationsConditionalAndAnswers(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.gh.Lock(func() {
		f.gh.RepoInvites = []*githubtest.RepoInvite{{ID: 41, Repo: "initech/api", Inviter: "nadja"}, {ID: 42, Repo: "initech/web", Inviter: "dave"}}
		f.gh.OrgInvites = []string{"initech"}
	})
	invs, err := f.acc.Invitations(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(invs) != 3 {
		t.Fatalf("invitations = %+v, want 2 repositories and 1 organization", invs)
	}
	if invs[0].Kind != InviteRepo || invs[0].Key != "41" || invs[0].Target != "initech/api" || invs[0].Inviter != "nadja" ||
		invs[0].Permission != "write" || invs[0].TS == 0 || !strings.Contains(invs[0].URL, "initech/api") {
		t.Fatalf("first invitation = %+v", invs[0])
	}
	if invs[2].Kind != InviteOrg || invs[2].Key != "initech" {
		t.Fatalf("organization invitation = %+v", invs[2])
	}

	// A second read is conditional: GitHub answers 304 and nothing changes.
	before := f.gh.Count("GET /user/repository_invitations")
	again, err := f.acc.Invitations(ctx)
	if err != nil || len(again) != 3 {
		t.Fatalf("second read = %+v, %v", again, err)
	}
	if f.gh.Count("GET /user/repository_invitations") != before+1 {
		t.Fatal("the second read did not ask GitHub")
	}

	if err = f.acc.AnswerInvitation(ctx, InviteRepo, "41", true); err != nil {
		t.Fatal(err)
	}
	if err = f.acc.AnswerInvitation(ctx, InviteRepo, "42", false); err != nil {
		t.Fatal(err)
	}
	if err = f.acc.AnswerInvitation(ctx, InviteOrg, "initech", false); err == nil {
		t.Fatal("declining an organization invitation must fail: GitHub has no such call")
	}
	if err = f.acc.AnswerInvitation(ctx, InviteOrg, "initech", true); err != nil {
		t.Fatal(err)
	}
	var answered []string
	f.gh.Lock(func() { answered = append(answered, f.gh.Answered...) })
	if strings.Join(answered, ",") != "accept 41,decline 42,accept initech" {
		t.Fatalf("answered = %v", answered)
	}
	if left, err := f.acc.Invitations(ctx); err != nil || len(left) != 0 {
		t.Fatalf("after answering = %+v, %v", left, err)
	}
}
