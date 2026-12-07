package mailparticipants

import (
	"reflect"
	"testing"
)

var (
	alice = Address{Name: "Alice", Addr: "alice@example.com"}
	bob   = Address{Name: "Bob", Addr: "Bob@Example.com"}
	carol = Address{Name: "Carol", Addr: "carol@example.org"}
	dave  = Address{Name: "Dave", Addr: "dave@example.net"}
	me    = Address{Name: "Me", Addr: "me@example.com"}
	alias = Address{Name: "Me", Addr: "me.alias@example.com"}
)

func isSelf(addr string) bool { return addr == "me@example.com" || addr == "me.alias@example.com" }

func TestOfRolesAndDedup(t *testing.T) {
	got := Of(Message{From: alice, To: []Address{me, bob, {Addr: " "}}, Cc: []Address{bob, carol},
		Bcc: []Address{dave}}, isSelf)
	want := []Participant{
		{Key: "alice@example.com", Addr: "alice@example.com", Name: "Alice", Role: RoleFrom},
		{Key: SelfKey, Addr: "me@example.com", Name: "Me", Role: RoleTo, Self: true},
		{Key: "bob@example.com", Addr: "Bob@Example.com", Name: "Bob", Role: RoleTo},
		{Key: "carol@example.org", Addr: "carol@example.org", Name: "Carol", Role: RoleCc},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unknown Bcc must not count:\n got %+v\nwant %+v", got, want)
	}
	known := Of(Message{From: me, To: []Address{alice}, Bcc: []Address{dave}, BccKnown: true}, isSelf)
	if len(known) != 3 || known[2].Role != RoleBcc {
		t.Fatalf("known Bcc: %+v", known)
	}
	if known[0].Visible() || !known[1].Visible() {
		t.Fatalf("the user is hidden as From, others are shown: %+v", known)
	}
	if !(Participant{Self: true, Role: RoleCc}).Visible() || !(Participant{Self: true, Role: RoleBcc}).Visible() {
		t.Fatal("the user is shown as Cc or Bcc")
	}
}

func TestReplySwapIsNoChange(t *testing.T) {
	th := Compute([]Message{
		{ID: 1, From: alice, To: []Address{me}, Cc: []Address{bob}},
		{ID: 2, From: me, To: []Address{alice}, Cc: []Address{bob}},
		{ID: 3, From: alice, To: []Address{alias}, Cc: []Address{bob}},
	}, isSelf)
	if th.First != 1 || len(th.Points) != 0 {
		t.Fatalf("swapping From and To or replying from an alias is not a change: %+v", th.Points)
	}
}

func TestChangesComparedToBaselineAndMarkedOnce(t *testing.T) {
	th := Compute([]Message{
		{ID: 1, From: alice, To: []Address{me, bob}},
		{ID: 2, From: bob, To: []Address{alice, me}},                       // same
		{ID: 3, From: alice, To: []Address{me}, Cc: []Address{bob, carol}}, // Bob moved, Carol added
		{ID: 4, From: carol, To: []Address{alice, me}, Cc: []Address{bob}}, // Carol replies from Cc: no change
		{ID: 5, From: alice, To: []Address{me}, Cc: []Address{carol}},      // Bob removed
		{ID: 6, From: alice, To: []Address{me, bob}},                       // back to baseline
	}, isSelf)
	if _, ok := th.Points[2]; ok {
		t.Fatal("an unchanged reply has no chips")
	}
	if _, ok := th.Points[4]; ok {
		t.Fatal("a change is marked only on the first bubble where it happens")
	}
	want3 := Point{Changes: []Change{
		{Kind: Moved, Addr: "Bob@Example.com", Name: "Bob", Role: RoleCc, From: RoleTo},
		{Kind: Added, Addr: "carol@example.org", Name: "Carol", Role: RoleCc},
	}}
	if got := th.Points[3]; !reflect.DeepEqual(got, want3) {
		t.Fatalf("message 3:\n got %+v\nwant %+v", got, want3)
	}
	// Compared to the baseline, not to message 4: Bob is removed, Carol is still added.
	want5 := Point{Changes: []Change{
		{Kind: Added, Addr: "carol@example.org", Name: "Carol", Role: RoleCc},
		{Kind: Removed, Addr: "Bob@Example.com", Name: "Bob", Role: RoleTo},
	}}
	if got := th.Points[5]; !reflect.DeepEqual(got, want5) {
		t.Fatalf("message 5:\n got %+v\nwant %+v", got, want5)
	}
	if got := th.Points[6]; !got.Restored || len(got.Changes) != 0 {
		t.Fatalf("message 6 returns to the original participants: %+v", got)
	}
}

func TestUnknownBccAndSelfAreNotRemoved(t *testing.T) {
	th := Compute([]Message{
		{ID: 1, From: me, To: []Address{alice}, Bcc: []Address{dave}, BccKnown: true},
		{ID: 2, From: alice, To: []Address{me}},
		{ID: 3, From: alice, To: []Address{bob}}, // the user got a blind copy
	}, isSelf)
	if len(th.Points) != 1 {
		t.Fatalf("only Bob's arrival changes the thread: %+v", th.Points)
	}
	// Dave's unknown Bcc and the user's blind copy are not removals; Alice as From is no move.
	want := Point{Changes: []Change{{Kind: Added, Addr: "Bob@Example.com", Name: "Bob", Role: RoleTo}}}
	if got := th.Points[3]; !reflect.DeepEqual(got, want) {
		t.Fatalf("message 3:\n got %+v\nwant %+v", got, want)
	}
}

func TestSelfRoleChange(t *testing.T) {
	th := Compute([]Message{
		{ID: 1, From: alice, To: []Address{me}},
		{ID: 2, From: alice, To: []Address{bob}, Cc: []Address{me}},
	}, isSelf)
	want := Point{Changes: []Change{
		{Kind: Added, Addr: "Bob@Example.com", Name: "Bob", Role: RoleTo},
		{Kind: Moved, Addr: "me@example.com", Name: "Me", Self: true, Role: RoleCc, From: RoleTo},
	}}
	if got := th.Points[2]; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

func TestRoster(t *testing.T) {
	th := Compute([]Message{
		{ID: 1, From: alice, To: []Address{me}, Cc: []Address{bob}},
		{ID: 2, From: me, To: []Address{alice}, Cc: []Address{bob, carol}, Bcc: []Address{dave}, BccKnown: true},
		{ID: 3, From: bob, To: []Address{alice}, Cc: []Address{me}},
	}, isSelf)
	want := []RosterEntry{
		{Addr: "alice@example.com", Name: "Alice", Roles: []Role{RoleFrom, RoleTo}, Baseline: true},
		{Addr: "me@example.com", Name: "Me", Roles: []Role{RoleCc}, Self: true, Baseline: true},
		{Addr: "Bob@Example.com", Name: "Bob", Roles: []Role{RoleFrom, RoleCc}, Baseline: true},
		{Addr: "carol@example.org", Name: "Carol", Roles: []Role{RoleCc}},
		{Addr: "dave@example.net", Name: "Dave", Roles: []Role{RoleBcc}},
	}
	if !reflect.DeepEqual(th.Roster, want) {
		t.Fatalf("roster:\n got %+v\nwant %+v", th.Roster, want)
	}
	noCc := Compute([]Message{{ID: 1, From: alice, To: []Address{me}}}, isSelf)
	for _, e := range noCc.Roster {
		if e.Self {
			t.Fatalf("the user is listed only after being Cc or Bcc: %+v", noCc.Roster)
		}
	}
}
