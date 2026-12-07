package graph

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// The Graph page's filters' facts: networks (no address books), tier, star, city; circles with
// names; everyone by default.
func TestNetworkFilterFacts(t *testing.T) {
	f := newFixture(t)
	alice := f.person("Alice", "engaged", "whatsapp/alice", "telegram/1", "androidcontacts/device/a")
	f.person("Bob", "engaged", "whatsapp/bob")
	f.person("Carol", "card", "whatsapp/carol", "email/carol@example.com")
	f.group("Book club", "whatsapp/alice", "whatsapp/bob", "whatsapp/carol")
	f.on()
	f.ingest(ContactCard{NativeID: "device/a", Addresses: []CardAddress{{City: "Ottawa", Country: "Canada"}}})
	if err := f.g.SetStar(f.ctx, alice, true); err != nil {
		t.Fatal(err)
	}
	res, err := f.g.Network(f.ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Nodes) != 3 || res.Total != 3 {
		t.Fatalf("everyone by default: %d of %d", len(res.Nodes), res.Total)
	}
	by := map[string]NetworkNode{}
	for _, n := range res.Nodes {
		by[n.Person.Name] = n
	}
	a := by["Alice"]
	if strings.Join(a.Networks, ",") != "telegram,whatsapp" || !a.Starred || a.City != "Ottawa" || a.Country != "CA" || a.Tier != "engaged" {
		t.Fatalf("alice %+v", a)
	}
	if c := by["Carol"]; c.Tier != "card" || strings.Join(c.Networks, ",") != "email,whatsapp" {
		t.Fatalf("carol %+v", c)
	}
	if len(res.Circles) != 1 || res.Circles[0].Name != "Book club" || res.Circles[0].Count != 3 {
		t.Fatalf("circles %+v", res.Circles)
	}
}

func TestGraphCircleSizeRegroupsAndRenamesWithoutChangingLinks(t *testing.T) {
	f := newFixture(t)
	people := []string{"whatsapp/Alice", "whatsapp/Bob", "whatsapp/Carol", "whatsapp/Dan", "whatsapp/Erin", "whatsapp/Faye"}
	for _, identity := range people {
		f.person(strings.TrimPrefix(identity, "whatsapp/"), "engaged", identity)
	}
	f.person("Grace", "card", "whatsapp/Grace")
	f.group("Book Club", people[:3]...)
	f.group("Music Club", people[3:]...)
	f.group("Neighborhood", people...)
	f.on()

	result := func(size int, unlinked bool) *NetworkResult {
		t.Helper()
		r, err := f.g.NetworkWithCircleSize(f.ctx, 0, unlinked, "", size)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	names := func(r *NetworkResult) []string {
		out := make([]string, len(r.Circles))
		for i, circle := range r.Circles {
			out[i] = circle.Name
		}
		return out
	}
	balanced := result(0, false)
	if got := names(balanced); !slices.Equal(got, []string{"Book Club", "Music Club"}) {
		t.Fatalf("balanced circles %v", got)
	}
	larger := result(20, false)
	if got := names(larger); !slices.Equal(got, []string{"Neighborhood"}) || larger.Circles[0].Count != 6 ||
		larger.Circles[0].NameSource.Kind != "group" {
		t.Fatalf("larger circles %+v", larger.Circles)
	}
	smaller := result(-20, false)
	if got := names(smaller); len(got) != 6 || got[0] != "Alice's circle" || smaller.Circles[0].NameSource.Kind != "person" {
		t.Fatalf("smaller circles %+v", smaller.Circles)
	}
	for _, variant := range []*NetworkResult{larger, smaller} {
		if variant.Total != balanced.Total || !slices.Equal(variant.Links, balanced.Links) ||
			len(variant.Nodes) != len(balanced.Nodes) {
			t.Fatalf("size changed the people or links")
		}
		for i, node := range variant.Nodes {
			if node.Person.ID != balanced.Nodes[i].Person.ID || node.Strength != balanced.Nodes[i].Strength {
				t.Fatalf("size changed person order or strength")
			}
		}
	}
	expanded := result(20, true)
	if got := names(expanded); !slices.Equal(got, []string{"Neighborhood", "No links"}) {
		t.Fatalf("including unlinked contacts changed the groups: %v", got)
	}
	defaults, err := f.g.Network(f.ctx, 0)
	if err != nil || !slices.Equal(names(defaults), names(balanced)) || !slices.Equal(names(result(20, false)), names(larger)) {
		t.Fatalf("request variants contaminated the graph cache: %v", err)
	}
	f.g.MainChanged()
	for size, previous := range map[int]*NetworkResult{-20: smaller, 0: balanced, 20: larger} {
		if next := result(size, false); !reflect.DeepEqual(next.Circles, previous.Circles) || !reflect.DeepEqual(next.Nodes, previous.Nodes) {
			t.Fatalf("same-evidence refresh changed circle size %d: %+v", size, next.Circles)
		}
	}
	if _, err := f.g.NetworkWithCircleSize(f.ctx, 0, false, "", 21); err == nil {
		t.Fatal("invalid circle size accepted")
	}
}

// A dense weighted graph has several plausible grouping scales, from individual contacts
// to connected neighbourhoods. Check the full slider rather than assuming every step must split.
func TestCircleSizeFindsMultipleScalesInDenseGraph(t *testing.T) {
	const count = 64
	nodes := make([]int64, count)
	for i := range nodes {
		nodes[i] = int64(i) + 1
	}
	edges := make(map[pair]*edge)
	for i, a := range nodes {
		for j := i + 1; j < len(nodes); j++ {
			b := nodes[j]
			weight := .25
			switch distance := i ^ j; {
			case distance < 4:
				weight = 8
			case distance < 8:
				weight = 4
			case distance < 16:
				weight = 2
			case distance < 32:
				weight = 1
			}
			edges[pairOf(a, b)] = &edge{a: a, b: b, weight: weight}
		}
	}
	var byStep []int
	counts := map[int]bool{}
	for size := -circleSizeLimit; size <= circleSizeLimit; size++ {
		membership, err := communities(t.Context(), nodes, edges, circleResolution(size))
		if err != nil {
			t.Fatal(err)
		}
		if len(membership) != count {
			t.Fatalf("size %d assigned %d of %d people", size, len(membership), count)
		}
		unique := map[int64]bool{}
		for _, id := range nodes {
			unique[membership[id]] = true
		}
		byStep = append(byStep, len(unique))
		counts[len(unique)] = true
	}
	if byStep[0] != count || byStep[len(byStep)-1] != 1 || len(counts) < 6 {
		t.Fatalf("expected meaningfully different circle sizes across the range, got %v", byStep)
	}
	t.Logf("dense graph group counts across 41 positions: %v", byStep)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := communities(ctx, nodes, edges, circleResolution(0)); !errors.Is(err, context.Canceled) {
		t.Fatalf("obsolete grouping did not cancel: %v", err)
	}
}
