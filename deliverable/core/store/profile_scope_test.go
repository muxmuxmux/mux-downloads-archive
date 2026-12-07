package store

import (
	"context"
	"testing"
	"time"
)

// scopeFixture is one GitHub account with an initech and an acme organization, a Slack account,
// and profiles to put them in.
type scopeFixture struct {
	s                           *Store
	upAPI, upWeb, acme, own, sl int64
}

func newScopeFixture(t *testing.T) *scopeFixture {
	t.Helper()
	ctx := context.Background()
	s := openTest(t)
	_ = s.UpsertAccount(ctx, &Account{ID: "github:matus", Kind: "code", Network: GitHubNetwork, LoginID: "matus"})
	_ = s.UpsertAccount(ctx, &Account{ID: "slack:T1", Kind: "chat", Network: "slack"})
	f := &scopeFixture{s: s,
		upAPI: ghConv(t, s, "github:matus", "initech", "api", 1, true),
		upWeb: ghConv(t, s, "github:matus", "initech", "web", 2, false),
		acme:  ghConv(t, s, "github:matus", "acme", "site", 3, false),
		own:   ghConv(t, s, "github:matus", "matus", "most", 4, false),
	}
	sl, _, err := s.EnsureConversation(ctx, "slack:T1/C1", "slack:T1", "group")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SetConversationThread(ctx, sl, "group", nil); err != nil {
		t.Fatal(err)
	}
	if _, err = s.InsertItem(ctx, &Item{AccountID: "slack:T1", ConversationID: sl, Kind: "message", NativeID: "m1",
		TS: time.Now().Add(-5 * time.Minute).UnixMilli(), Summary: "hi"}, false); err != nil {
		t.Fatal(err)
	}
	f.sl = sl
	return f
}

func (f *scopeFixture) profiles(t *testing.T, names ...string) []string {
	t.Helper()
	var ids []string
	for _, n := range names {
		p, err := f.s.CreateProfile(context.Background(), n, "briefcase", "blue")
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, p.ID)
	}
	return ids
}

// in asserts the profiles each conversation is in.
func (f *scopeFixture) in(t *testing.T, want map[int64][]string) {
	t.Helper()
	ctx := context.Background()
	m, err := f.s.LoadMembership(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for id, w := range want {
		c, err := f.s.ConversationLite(ctx, id)
		if err != nil || c == nil {
			t.Fatal(err)
		}
		got := m.Of(c)
		if len(got) != len(w) {
			t.Fatalf("conversation %d in %v, want %v", id, got, w)
		}
		for i := range got {
			if got[i] != w[i] {
				t.Fatalf("conversation %d in %v, want %v", id, got, w)
			}
		}
	}
}

func (f *scopeFixture) matches(t *testing.T, profileID string) map[string]*ProfileMatch {
	t.Helper()
	ms, err := f.s.ProfileMatches(context.Background(), profileID)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]*ProfileMatch{}
	for _, pm := range ms {
		out[pm.ThreadID] = pm
	}
	return out
}

// The organization member wins its threads over a whole-account member; the account member keeps
// the rest of the account. Nothing is ambiguous.
func TestScopeOrganizationOutranksAccount(t *testing.T) {
	ctx := context.Background()
	f := newScopeFixture(t)
	ids := f.profiles(t, "Personal", "Initech")
	personal, initech := ids[0], ids[1]
	if err := f.s.SetAccountMember(ctx, personal, "github:matus", true); err != nil {
		t.Fatal(err)
	}
	if err := f.s.SetRepoMember(ctx, initech, "github:matus", "initech", "*", true); err != nil {
		t.Fatal(err)
	}
	f.in(t, map[int64][]string{f.upAPI: {initech}, f.upWeb: {initech}, f.acme: {personal}, f.own: {personal}, f.sl: {GlobalProfile}})

	up := f.matches(t, initech)
	if len(up) != 2 {
		t.Fatalf("initech matches = %d", len(up))
	}
	for _, pm := range up {
		if pm.Ambiguous || len(pm.Others) != 0 || len(pm.Outranks) != 1 || pm.Outranks[0] != personal ||
			len(pm.Scopes) != 1 || pm.Scopes[0] != "repo:github:matus/initech/*" {
			t.Fatalf("initech match = %+v", pm)
		}
	}
	pers := f.matches(t, personal)
	if len(pers) != 2 || pers[ConversationThreadID(f.upAPI)] != nil || pers[ConversationThreadID(f.acme)] == nil {
		t.Fatalf("personal matches = %+v", pers)
	}
	for _, pm := range pers {
		if pm.Ambiguous || len(pm.Outranks) != 0 || pm.Scopes[0] != "acct:github:matus" {
			t.Fatalf("personal match = %+v", pm)
		}
	}

	// A repository member outranks an organization member in turn.
	ids = f.profiles(t, "API")
	if err := f.s.SetRepoMember(ctx, ids[0], "github:matus", "initech", "api", true); err != nil {
		t.Fatal(err)
	}
	f.in(t, map[int64][]string{f.upAPI: {ids[0]}, f.upWeb: {initech}, f.acme: {personal}})
	if pm := f.matches(t, ids[0])[ConversationThreadID(f.upAPI)]; pm == nil || pm.Ambiguous || len(pm.Outranks) != 2 {
		t.Fatalf("api match = %+v", pm)
	}

	// Excluding a thread from the more specific profile hands it to the next most specific claim.
	if err := f.s.ExcludeThread(ctx, ConversationThreadID(f.upWeb), initech, true); err != nil {
		t.Fatal(err)
	}
	f.in(t, map[int64][]string{f.upWeb: {personal}})
	if pm := f.matches(t, initech)[ConversationThreadID(f.upWeb)]; pm == nil || !pm.Excluded || pm.Ambiguous {
		t.Fatalf("excluded match = %+v", pm)
	}
}

// The same organization in two profiles, or the same account, is a real conflict.
func TestScopeSameScopeTwiceIsAmbiguous(t *testing.T) {
	ctx := context.Background()
	f := newScopeFixture(t)
	ids := f.profiles(t, "Work", "Personal")
	work, personal := ids[0], ids[1]
	for _, id := range ids {
		if err := f.s.SetRepoMember(ctx, id, "github:matus", "acme", "*", true); err != nil {
			t.Fatal(err)
		}
	}
	f.in(t, map[int64][]string{f.acme: {work, personal}, f.upAPI: {GlobalProfile}})
	pm := f.matches(t, work)[ConversationThreadID(f.acme)]
	if pm == nil || !pm.Ambiguous || len(pm.Others) != 1 || pm.Others[0].ProfileID != personal ||
		len(pm.Others[0].Scopes) != 1 || pm.Others[0].Scopes[0] != "repo:github:matus/acme/*" || pm.Scopes[0] != "repo:github:matus/acme/*" {
		t.Fatalf("work acme match = %+v", pm)
	}

	// The same account in both: every thread of it is in both.
	for _, id := range ids {
		if err := f.s.SetRepoMember(ctx, id, "github:matus", "acme", "*", false); err != nil {
			t.Fatal(err)
		}
		if err := f.s.SetAccountMember(ctx, id, "github:matus", true); err != nil {
			t.Fatal(err)
		}
	}
	f.in(t, map[int64][]string{f.acme: {work, personal}, f.own: {work, personal}})
	for _, pm := range f.matches(t, personal) {
		if !pm.Ambiguous || pm.Others[0].ProfileID != work || pm.Others[0].Scopes[0] != "acct:github:matus" {
			t.Fatalf("personal match = %+v", pm)
		}
	}

	// An organization in a third profile outranks both account members for its threads.
	ids = f.profiles(t, "Acme")
	if err := f.s.SetRepoMember(ctx, ids[0], "github:matus", "acme", "*", true); err != nil {
		t.Fatal(err)
	}
	f.in(t, map[int64][]string{f.acme: {ids[0]}, f.own: {work, personal}})
}

// Scopes on different networks never overlap.
func TestScopeDifferentNetworksDoNotOverlap(t *testing.T) {
	ctx := context.Background()
	f := newScopeFixture(t)
	ids := f.profiles(t, "Work", "Personal")
	work, personal := ids[0], ids[1]
	if err := f.s.SetAccountMember(ctx, work, "slack:T1", true); err != nil {
		t.Fatal(err)
	}
	if err := f.s.SetRepoMember(ctx, personal, "github:matus", "initech", "*", true); err != nil {
		t.Fatal(err)
	}
	f.in(t, map[int64][]string{f.sl: {work}, f.upAPI: {personal}, f.acme: {GlobalProfile}})
	for _, id := range ids {
		for _, pm := range f.matches(t, id) {
			if pm.Ambiguous || len(pm.Others) != 0 || len(pm.Outranks) != 0 {
				t.Fatalf("match = %+v", pm)
			}
		}
	}
}
