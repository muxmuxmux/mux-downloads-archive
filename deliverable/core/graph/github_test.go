package graph

import (
	"encoding/json"
	"fmt"
	"testing"

	"most/core/sources/github"
	"most/core/store"
)

func (f *fixture) githubAccount(login string) string {
	f.t.Helper()
	account := "github:" + login
	if err := f.st.UpsertAccount(f.ctx, &store.Account{ID: account, Network: "github", Kind: "code", LoginID: login}); err != nil {
		f.t.Fatal(err)
	}
	return account
}

type ghActor struct {
	login, kind, review string
	mine                bool
}

func (f *fixture) githubThread(account, kind string, number int, actors ...ghActor) int64 {
	f.t.Helper()
	ref := store.GitHubThreadRef{AccountID: account, Owner: "example-org", Repo: "api", Type: kind, Number: number}
	conv, _, err := f.st.EnsureConversation(f.ctx, ref.NativeID(), account, "thread")
	if err != nil {
		f.t.Fatal(err)
	}
	for i, actor := range actors {
		id, _, err := f.st.EnsureIdentity(f.ctx, "github", actor.login, "")
		if err != nil {
			f.t.Fatal(err)
		}
		payload, _ := json.Marshal(github.Payload{ThreadType: kind, Type: actor.kind, Author: actor.login, ReviewState: actor.review, Body: "Fixture"})
		item := &store.Item{AccountID: account, ConversationID: conv, NativeID: fmt.Sprintf("%s/%d", ref.NativeID(), i),
			SenderIdentityID: &id, Kind: "github", TS: int64(i + 1), FromMe: actor.mine, Payload: payload}
		if _, err = f.st.InsertItem(f.ctx, item, false); err != nil {
			f.t.Fatal(err)
		}
	}
	return conv
}

func TestGitHubOnlySharedAuthoredThreadsAffectGraphAndMap(t *testing.T) {
	f := newFixture(t)
	work, home := f.githubAccount("alex"), f.githubAccount("sam")
	bob := f.person("Bob Example", "directory", "github/bob")
	carol := f.person("Carol Example", "directory", "github/carol")
	stranger := f.person("Stranger Example", "engaged", "github/stranger")
	f.githubThread(work, "pull", 2, ghActor{"bob", "opening", "", false}, ghActor{"carol", "comment", "", false}, ghActor{"alex", "review", "APPROVED", true})
	f.githubThread(work, "issue", 3, ghActor{"stranger", "opening", "", false})
	f.githubThread(home, "issue", 3, ghActor{"stranger", "comment", "", false}, ghActor{"alex", "comment", "", true})
	f.githubThread(work, "discussion", 4, ghActor{"stranger", "comment", "", false}, ghActor{"alex", "comment", "", true})
	var strangerIdentity int64
	if err := f.st.DB.QueryRow(`SELECT id FROM most_identity WHERE network='github' AND native_id='stranger'`).Scan(&strangerIdentity); err != nil {
		t.Fatal(err)
	}
	if err := f.st.AddIdentitySource(f.ctx, strangerIdentity, work, store.OriginDirectory, "collaborator", 0); err != nil {
		t.Fatal(err)
	}
	if err := f.st.AddIdentitySource(f.ctx, strangerIdentity, home, store.OriginDirectory, "team", 0); err != nil {
		t.Fatal(err)
	}
	if people, err := f.st.ReconcileGitHubDiscussions(f.ctx, work); err != nil || people != 2 {
		t.Fatalf("reconciled %d shared participants: %v", people, err)
	}
	for account, expected := range map[string]string{work: "observed", home: "team"} {
		var relation string
		err := f.st.DB.QueryRow(`SELECT relation FROM most_identity_source WHERE identity_id=? AND account_id=? AND origin='directory'`,
			strangerIdentity, account).Scan(&relation)
		if err != nil || relation != expected {
			t.Fatalf("historical evidence for %s = %q, want %q: %v", account, relation, expected, err)
		}
	}
	f.on()
	n, err := f.g.networkOf(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n.persons[bob] == nil || n.persons[carol] == nil || n.persons[stranger] != nil {
		t.Fatalf("wrong people admitted: %+v", n.persons)
	}
	if edge := n.edges[pairOf(bob, carol)]; edge == nil || edge.kinds[EdgeGHThread] == nil || edge.kinds[EdgeGHThread].Evidence[0] != "example-org/api#2" {
		t.Fatalf("shared pull request edge: %+v", edge)
	}
	places, err := f.g.placeablePersons(f.ctx, nil)
	if err != nil || places.Persons[bob] == nil || places.Persons[carol] == nil || places.Persons[stranger] != nil {
		t.Fatalf("Map did not match Graph: %v %+v", err, places)
	}
	secs, err := f.g.GitHub(f.ctx, bob)
	if err != nil || len(secs) != 1 || secs[0].Relation != store.GitHubDiscussionRelation || len(secs[0].Together) != 1 || secs[0].Together[0].Repo != "example-org/api" {
		t.Fatalf("GitHub profile: %+v %v", secs, err)
	}
	if err := f.g.SetSourceOn(f.ctx, SourceGitHub, false); err != nil {
		t.Fatal(err)
	}
	n, err = f.g.networkOf(f.ctx)
	if err != nil || n.persons[bob] != nil || len(n.edges) != 0 {
		t.Fatalf("GitHub source off: %+v %v", n, err)
	}
}

func TestGraphProfileDoesNotBorrowGitHubParticipationFromAnotherAccount(t *testing.T) {
	f := newFixture(t)
	work, home := f.githubAccount("alex"), f.githubAccount("sam")
	bob := f.person("Bob Example", "directory", "github/bob")
	f.githubThread(work, "pull", 8, ghActor{"bob", "opening", "", false}, ghActor{"alex", "comment", "", true})
	var bobIdentity int64
	if err := f.st.DB.QueryRow(`SELECT id FROM most_identity WHERE network='github' AND native_id='bob'`).Scan(&bobIdentity); err != nil {
		t.Fatal(err)
	}
	if err := f.st.AddIdentitySource(f.ctx, bobIdentity, home, store.OriginSearch, "", 0); err != nil {
		t.Fatal(err)
	}
	for name, account := range map[string]string{"Work": work, "Home": home} {
		profile, err := f.st.CreateProfile(f.ctx, name, "", "")
		if err != nil {
			t.Fatal(err)
		}
		if err := f.st.SetAccountMember(f.ctx, profile.ID, account, true); err != nil {
			t.Fatal(err)
		}
		f.on()
		result, err := f.g.NetworkWithProfile(f.ctx, 1, true, profile.ID)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, node := range result.Nodes {
			found = found || node.Person.ID == bob
		}
		if found != (name == "Work") {
			t.Fatalf("profile %s borrowed or lost participation: %+v", name, result.Nodes)
		}
	}
}

func TestGraphAndMapKeepLinkedInConnectionsButExcludeLiveObservations(t *testing.T) {
	f := newFixture(t)
	account := "linkedin:fixture"
	if err := f.st.UpsertAccount(f.ctx, &store.Account{ID: account, Kind: "chat", Network: "linkedin"}); err != nil {
		t.Fatal(err)
	}
	confirmed := f.person("Confirmed Example", "directory", "linkedin/owner/fixture/confirmed")
	discovered := f.person("Discovered Example", "directory", "linkedin/untouched")
	for _, item := range []struct{ native, account, origin, relation string }{
		{"owner/fixture/confirmed", store.FileImportAccountID(account), store.OriginDirectory, "connection"},
		{"untouched", account, store.OriginSearch, ""},
	} {
		var identity int64
		if err := f.st.DB.QueryRow(`SELECT id FROM most_identity WHERE network='linkedin' AND native_id=?`, item.native).Scan(&identity); err != nil {
			t.Fatal(err)
		}
		if err := f.st.AddIdentitySource(f.ctx, identity, item.account, item.origin, item.relation, 0); err != nil {
			t.Fatal(err)
		}
	}
	f.on()
	n, err := f.g.networkOf(f.ctx)
	if err != nil || n.persons[confirmed] == nil || n.persons[discovered] != nil {
		t.Fatalf("Graph admission %v %+v", err, n)
	}
	in, err := f.g.placeablePersons(f.ctx, nil)
	if err != nil || in.Persons[confirmed] == nil || in.Persons[discovered] != nil {
		t.Fatalf("Map admission %v %+v", err, in)
	}
}
