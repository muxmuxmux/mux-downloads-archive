package people

import (
	"testing"
)

// clusterOf returns the cluster that holds a person, or nil.
func clusterOf(cs []*Cluster, person int64) *Cluster {
	for _, c := range cs {
		for _, p := range c.PersonIDs {
			if p == person {
				return c
			}
		}
	}
	return nil
}

func samePersons(got []int64, want ...int64) bool {
	if len(got) != len(want) {
		return false
	}
	in := map[int64]bool{}
	for _, p := range got {
		in[p] = true
	}
	for _, p := range want {
		if !in[p] {
			return false
		}
	}
	return true
}

func TestClustersJoinTransitivePairs(t *testing.T) {
	f := newFixture(t)
	// Two Gmail senders on one network are never paired with each other, but both pair with the
	// WhatsApp contact, so all three are one cluster.
	gA := f.chatIdent("gmail:me", "gmail", "news@shop.example", "Alice", "email:news@shop.example")
	gB := f.chatIdent("gmail:me", "gmail", "orders@shop.example", "Alice", "email:orders@shop.example")
	wa := f.chatIdent("whatsapp:me", "whatsapp", "16135550101", "Alice Stone", "phone:+16135550101")
	bobTG := f.chatIdent("telegram:me", "telegram", "300", "Bob Lane")
	bobMS := f.chatIdent("messenger:me", "messenger", "301", "Bob")
	f.recompute()

	cs := f.e.Clusters()
	if len(cs) != 2 {
		t.Fatalf("clusters = %d: %+v", len(cs), cs)
	}
	alice := clusterOf(cs, f.personOf(gA))
	if alice == nil || !samePersons(alice.PersonIDs, f.personOf(gA), f.personOf(gB), f.personOf(wa)) {
		t.Fatalf("Alice cluster = %+v", alice)
	}
	if len(alice.Pairs) != 2 {
		t.Errorf("Alice pairs = %d, want 2 (the Gmail senders are not paired directly)", len(alice.Pairs))
	}
	if len(alice.Reasons) != 1 || alice.Reasons[0] != "Similar names" {
		t.Errorf("reasons = %v", alice.Reasons)
	}
	bob := clusterOf(cs, f.personOf(bobTG))
	if bob == nil || !samePersons(bob.PersonIDs, f.personOf(bobTG), f.personOf(bobMS)) {
		t.Fatalf("Bob cluster = %+v", bob)
	}
	f.recompute()
	if again := clusterOf(f.e.Clusters(), f.personOf(gA)); again == nil || again.ID != alice.ID {
		t.Error("cluster IDs must survive recomputation")
	}

	views, err := f.e.ClusterViews(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range views {
		if v.ID != alice.ID {
			continue
		}
		// The WhatsApp contact is in the most pairs, so it anchors the card and names it.
		if len(v.Persons) != 3 || v.Persons[0].ID != f.personOf(wa) || v.Title != "Alice Stone" {
			t.Errorf("view = %q %+v", v.Title, v.Persons)
		}
		if len(v.Details) != len(v.Persons) || v.Details[0].PersonID != v.Persons[0].ID {
			t.Errorf("details = %+v", v.Details)
		}
	}
}

func TestMergeClusterRemovesMerged(t *testing.T) {
	f := newFixture(t)
	gA := f.chatIdent("gmail:me", "gmail", "news@shop.example", "Alice", "email:news@shop.example")
	gB := f.chatIdent("gmail:me", "gmail", "orders@shop.example", "Alice", "email:orders@shop.example")
	wa := f.chatIdent("whatsapp:me", "whatsapp", "16135550101", "Alice Stone", "phone:+16135550101")
	tg := f.chatIdent("telegram:me", "telegram", "300", "Alice")
	f.recompute()
	c := clusterOf(f.e.Clusters(), f.personOf(gA))
	if c == nil || len(c.PersonIDs) != 4 {
		t.Fatalf("cluster = %+v", c)
	}

	// Merge the first Gmail sender with WhatsApp; the second sender and Telegram stay.
	merged, _, err := f.e.MergeCluster(f.ctx, []int64{f.personOf(gA), f.personOf(wa)}, []int64{f.personOf(gB), f.personOf(tg)})
	if err != nil {
		t.Fatal(err)
	}
	if f.personOf(gA) != merged || f.personOf(wa) != merged {
		t.Fatalf("not merged: %v", f.groups())
	}
	f.recompute()
	cs := f.e.Clusters()
	if clusterOf(cs, merged) != nil {
		t.Fatalf("the merged person must leave the card: %+v", cs)
	}
	rest := clusterOf(cs, f.personOf(tg))
	if rest == nil || !samePersons(rest.PersonIDs, f.personOf(gB), f.personOf(tg)) {
		t.Fatalf("the rest must stay a card: %+v", cs)
	}

	// Fewer than two chosen is refused.
	if _, _, err = f.e.MergeCluster(f.ctx, []int64{f.personOf(gB)}, []int64{f.personOf(tg)}); err == nil {
		t.Error("merging one member succeeded")
	}
}

func TestDismissClusterRejectsTheRest(t *testing.T) {
	f := newFixture(t)
	gA := f.chatIdent("gmail:me", "gmail", "news@shop.example", "Alice", "email:news@shop.example")
	gB := f.chatIdent("gmail:me", "gmail", "orders@shop.example", "Alice", "email:orders@shop.example")
	wa := f.chatIdent("whatsapp:me", "whatsapp", "16135550101", "Alice Stone", "phone:+16135550101")
	bob := f.chatIdent("telegram:me", "telegram", "300", "Bob Lane")
	f.chatIdent("messenger:me", "messenger", "301", "Bob")
	f.recompute()

	members := []int64{f.personOf(gA), f.personOf(gB), f.personOf(wa)}
	if _, err := f.e.DismissCluster(f.ctx, members); err != nil {
		t.Fatal(err)
	}
	f.recompute()
	cs := f.e.Clusters()
	for _, p := range members {
		if clusterOf(cs, p) != nil {
			t.Fatalf("dismissed member %d still suggested: %+v", p, cs)
		}
	}
	if clusterOf(cs, f.personOf(bob)) == nil {
		t.Error("another cluster must not be dismissed")
	}
	// The rejections are remembered: replaying the op log on a fresh engine keeps them.
	e2 := NewEngine(f.s)
	if _, err := e2.Recompute(f.ctx); err != nil {
		t.Fatal(err)
	}
	for _, p := range members {
		if clusterOf(e2.Clusters(), p) != nil {
			t.Fatal("dismissal not remembered")
		}
	}
	// A later manual merge still wins over the dismissal.
	if _, _, err := f.e.Merge(f.ctx, []int64{f.personOf(gA), f.personOf(wa)}, nil); err != nil {
		t.Fatal(err)
	}
	if f.personOf(gA) != f.personOf(wa) {
		t.Error("manual merge after dismiss failed")
	}
}
