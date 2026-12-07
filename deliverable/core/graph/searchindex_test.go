package graph

import (
	"strings"
	"testing"
)

// TestSearchIndex (graph.md "In search"): employers, places (city and country), group titles and
// named circles each list their people with the reason; stars are carried for ranking; Graph off
// has no index.
func TestSearchIndex(t *testing.T) {
	f := newFixture(t)
	ids := map[string]int64{}
	for _, n := range []string{"Ana", "Ben", "Cid", "Dan", "Eva", "Fay", "Gus"} {
		ids[n] = f.person(n, "engaged", "whatsapp/"+n, "androidcontacts/device/"+n)
	}
	f.group("Climbing", "whatsapp/Ana", "whatsapp/Ben", "whatsapp/Cid", "whatsapp/Dan")
	f.group("Climbing trip", "whatsapp/Ana", "whatsapp/Ben", "whatsapp/Cid")
	f.group("Work", "whatsapp/Dan", "whatsapp/Eva", "whatsapp/Fay", "whatsapp/Gus")
	f.group("Work lunch", "whatsapp/Eva", "whatsapp/Fay", "whatsapp/Gus")
	f.on()
	f.ingest(ContactCard{NativeID: "device/Eva", Company: "Initech"},
		ContactCard{NativeID: "device/Fay", Company: "Initech", Addresses: []CardAddress{{City: "Bratislava", Country: "Slovakia"}}})
	if err := f.g.SetStar(f.ctx, ids["Gus"], true); err != nil {
		t.Fatal(err)
	}
	idx, err := f.g.SearchIndex(f.ctx)
	if err != nil || idx == nil {
		t.Fatal(idx, err)
	}
	find := func(kind, term string) SearchTerm {
		for _, x := range idx.Terms {
			if x.Kind == kind && strings.EqualFold(x.Term, term) {
				return x
			}
		}
		t.Fatalf("no %s term %q in %+v", kind, term, idx.Terms)
		return SearchTerm{}
	}
	if org := find(TermOrg, "Initech"); len(org.People) != 2 || org.People[0].Reason != "Works at Initech" {
		t.Fatalf("org %+v", org)
	}
	if city := find(TermPlace, "Bratislava"); len(city.People) != 1 || city.People[0].ID != ids["Fay"] || city.People[0].Reason != "Lives in Bratislava" {
		t.Fatalf("city %+v", city)
	}
	if country := find(TermPlace, "Slovakia"); len(country.People) != 1 || country.People[0].Reason != "Lives in Bratislava, Slovakia" {
		t.Fatalf("country %+v", country)
	}
	if gr := find(TermGroup, "Climbing"); len(gr.People) != 4 || gr.People[0].Reason != "In the group 'Climbing'" {
		t.Fatalf("group %+v", gr)
	}
	circles := 0
	for _, x := range idx.Terms {
		if x.Kind == TermCircle {
			circles++
			if !strings.HasPrefix(x.People[0].Reason, "In the circle '") {
				t.Fatalf("circle reason %+v", x)
			}
		}
	}
	if circles == 0 {
		t.Fatalf("no circles in %+v", idx.Terms)
	}
	if !idx.Starred[ids["Gus"]] || idx.Starred[ids["Ana"]] {
		t.Fatalf("starred %+v", idx.Starred)
	}
	if err := f.g.SetState(f.ctx, StatePaused); err != nil {
		t.Fatal(err)
	}
	if idx, _ := f.g.SearchIndex(f.ctx); idx != nil {
		t.Fatal("an index while Graph is off")
	}
}
