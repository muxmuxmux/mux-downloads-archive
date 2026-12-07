package graph

import (
	"errors"
	"testing"
)

func TestManualConnectionsLifecycleAndExactEndpoints(t *testing.T) {
	f := newFixture(t)
	alice := f.person("Alice", "card", "androidcontacts/device/alice", "email/alice@example.com")
	bob := f.person("Bob", "card", "androidcontacts/device/bob")
	charlie := f.person("Charlie", "card", "androidcontacts/device/charlie")
	const profile = "profile-example"
	save := func(a, b, id int64, label string) {
		t.Helper()
		if err := f.g.SetManualConnection(f.ctx, profile, a, b, id, label, false); err != nil {
			t.Fatal(err)
		}
	}
	links := func(profileID string) []ManualEdge {
		t.Helper()
		rows, err := f.g.ManualConnections(f.ctx, profileID)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	save(alice, bob, 0, "Former classmates")
	initial := links(profile)
	if len(initial) != 1 || initial[0].A.ID != alice || initial[0].B.ID != bob || initial[0].Label != "Former classmates" {
		t.Fatal("missing manual connection")
	}
	id := initial[0].ID
	if len(links("other-profile")) != 0 {
		t.Fatal("the local relationship crossed profiles")
	}
	if err := f.g.SetManualConnection(f.ctx, profile, bob, alice, 0, "Duplicate", false); err == nil {
		t.Fatal("reverse duplicate accepted")
	}
	if err := f.g.SetManualConnection(f.ctx, profile, alice, charlie, id, "Invalid edit", false); err == nil {
		t.Fatal("an edit changed the other endpoint")
	}
	save(bob, alice, id, "College friends")
	f.g.Close()
	reopened, err := New(f.dir, f.st.DB)
	if err != nil {
		t.Fatal(err)
	}
	f.g = reopened
	t.Cleanup(reopened.Close)
	if edited := links(profile); len(edited) != 1 || edited[0].ID != id || edited[0].Label != "College friends" {
		t.Fatal("edit or stable connection identity lost after reopening")
	}
	if err = f.g.SetState(f.ctx, StatePaused); err != nil {
		t.Fatal(err)
	}
	if _, err = f.g.ManualConnections(f.ctx, profile); !errors.Is(err, ErrOff) {
		t.Fatal("paused Graph exposed connections")
	}
	f.on()
	if len(links(profile)) != 1 {
		t.Fatal("pausing did not retain the relationship")
	}
	move := func(personID int64) {
		t.Helper()
		if _, err := f.st.DB.Exec(`UPDATE most_person_identity SET person_id = ? WHERE identity_id =
			(SELECT id FROM most_identity WHERE network = 'email' AND native_id = 'alice@example.com')`, personID); err != nil {
			t.Fatal(err)
		}
	}
	move(charlie)
	if len(links(profile)) != 0 {
		t.Fatal("part of a split endpoint silently moved the relationship")
	}
	move(alice)
	if len(links(profile)) != 1 {
		t.Fatal("restored exact endpoint did not recover the relationship")
	}
	if err = f.g.SetManualConnection(f.ctx, profile, bob, alice, id, "", true); err != nil {
		t.Fatal(err)
	}
	if len(links(profile)) != 0 {
		t.Fatal("removed manual relationship still displayed")
	}
}

func TestManualConnectionRefusesHiddenAndSelfEndpoints(t *testing.T) {
	f := newFixture(t)
	alice := f.person("Alice", "card", "androidcontacts/device/alice")
	bob := f.person("Bob", "card", "androidcontacts/device/bob")
	self := f.person("Me", "card", "androidcontacts/device/me")
	if _, err := f.st.DB.Exec("UPDATE most_person SET is_self=1 WHERE id=?", self); err != nil {
		t.Fatal(err)
	}
	if err := f.g.HidePerson(f.ctx, bob); err != nil {
		t.Fatal(err)
	}
	for _, target := range []int64{alice, bob, self} {
		if err := f.g.SetManualConnection(f.ctx, "everything", alice, target, 0, "Friends", false); err == nil {
			t.Fatal("invalid manual destination accepted")
		}
	}
}

func TestGraphManualOverlayPreservesInferredGraph(t *testing.T) {
	f := newFixture(t)
	alice := &Person{ID: 1, Name: "Alice", tier: "card", anchors: []string{"androidcontacts/device/alice"}}
	bob := &Person{ID: 2, Name: "Bob", tier: "engaged", anchors: []string{"telegram/bob"}}
	charlie := &Person{ID: 3, Name: "Charlie", tier: "card", anchors: []string{"androidcontacts/device/charlie"}}
	dana := &Person{ID: 4, Name: "Dana", tier: "card", anchors: []string{"androidcontacts/device/dana"}}
	base := &NetworkResult{
		Nodes: []NetworkNode{
			networkNodeOf(alice, 1, 2.5),
			networkNodeOf(bob, 1, 2.5),
			networkNodeOf(charlie, UnlinkedCircle, 0),
		},
		Links: []NetworkLink{{A: 1, B: 2, Weight: 2.5}},
		Circles: []NetworkCircle{
			{ID: 1, Name: "Climbing", Count: 2},
			{ID: UnlinkedCircle, Name: "No links", Count: 1},
		},
		Total: 2,
	}
	edges := []ManualEdge{
		{A: alice, B: bob},
		{A: bob, B: charlie},
		{A: dana, B: charlie},
	}
	got, err := f.g.WithManualConnections(f.ctx, base, edges, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got.Total != 4 || len(got.Nodes) != 4 || len(got.Links) != 3 || len(got.Circles) != 1 {
		t.Fatal("manual endpoints were not projected or kept mislabelled as unlinked")
	}
	if got.Links[0].Weight != 2.5 || !got.Links[0].Manual ||
		got.Circles[0].ID != 1 || got.Circles[0].Count != 2 || got.Nodes[0].Strength != 2.5 {
		t.Fatal("manual overlay affected an inferred link, node or circle")
	}
	if got.Nodes[2].Circle != 0 || got.Nodes[3].Person.ID != dana.ID {
		t.Fatal("manual edges did not add standalone people")
	}
	if len(base.Nodes) != 3 || len(base.Links) != 1 || base.Links[0].Manual || base.Circles[1].Count != 1 {
		t.Fatal("request mutated the cached unscoped graph")
	}
}
