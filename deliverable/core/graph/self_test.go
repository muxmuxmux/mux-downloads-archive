package graph

import (
	"testing"

	mpeople "most/core/people"
	"most/core/store"
)

// An address the user marks as their own is not a node of the Graph network; unmarking brings it
// back (people.md "Marking yourself", graph.md).
func TestMarkedSelfLeavesNetwork(t *testing.T) {
	f := newFixture(t)
	ctx := f.ctx
	if err := f.st.UpsertAccount(ctx, &store.Account{ID: "gmail:alice@example.com", Kind: "email", Network: "gmail", LoginID: "alice@example.com"}); err != nil {
		t.Fatal(err)
	}
	ident := func(addr, name string) int64 {
		id, _, err := f.st.EnsureIdentity(ctx, "gmail", addr, "")
		if err != nil {
			t.Fatal(err)
		}
		_ = f.st.SetIdentityName(ctx, id, name)
		if err = f.st.AddIdentityKey(ctx, id, "email", addr); err != nil {
			t.Fatal(err)
		}
		if err = f.st.AddIdentitySource(ctx, id, "gmail:alice@example.com", "email", "", 0); err != nil {
			t.Fatal(err)
		}
		return id
	}
	ident("alice@example.com", "Alice")
	alias := ident("alice.alias@example.com", "Alice Alias")
	ident("bob@example.com", "Bob")
	e := mpeople.NewEngine(f.st)
	if _, err := e.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	f.on()
	names := func() map[string]bool {
		t.Helper()
		f.g.MainChanged()
		res, err := f.g.NetworkWith(ctx, 0, true)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, n := range res.Nodes {
			out[n.Person.Name] = true
		}
		return out
	}
	if n := names(); !n["Alice Alias"] || !n["Bob"] || n["Alice"] {
		t.Fatalf("before marking: %v", n)
	}
	if _, err := e.MarkSelf(ctx, nil, []int64{alias}); err != nil {
		t.Fatal(err)
	}
	if n := names(); n["Alice Alias"] || !n["Bob"] {
		t.Fatalf("after marking: %v", n)
	}
	if _, err := e.UnmarkSelf(ctx, []int64{alias}); err != nil {
		t.Fatal(err)
	}
	if n := names(); !n["Alice Alias"] {
		t.Fatalf("after unmarking: %v", n)
	}
}
