package graph

import (
	"context"
	"sort"
	"strings"
)

// Places (graph.md "Places"): who lives where, from the addresses on contact cards. Nothing is
// geocoded.

// PlacePerson is one person living in a place.
type PlacePerson struct {
	Person  Person     `json:"person"`
	Address string     `json:"address"`
	Why     []Evidence `json:"why"`
}

// Place is one city (or a country alone) with its people.
type Place struct {
	Key     string        `json:"key"`
	City    string        `json:"city"`
	Region  string        `json:"region,omitempty"`
	Country string        `json:"country,omitempty"`
	People  []PlacePerson `json:"people"`
	// Lat and Lon are the gazetteer's, when the city matched it (graph.md "The gazetteer").
	Lat     float64 `json:"lat,omitempty"`
	Lon     float64 `json:"lon,omitempty"`
	Matched bool    `json:"matched"`
}

// PlacesResult is the Places screen.
type PlacesResult struct {
	State  string  `json:"state"`
	Places []Place `json:"places"`
}

func fold(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

// Places lists the places people live, filtered by a query over city, region and country.
func (g *Graph) Places(ctx context.Context, query string) (*PlacesResult, error) {
	res := &PlacesResult{State: g.State(), Places: []Place{}}
	if res.State != StateOn || !g.SourceOn(ctx, SourceContacts) {
		return res, nil
	}
	claims, err := g.activeClaims(ctx, []string{PredLivesAt}, nil)
	if err != nil || len(claims) == 0 {
		return res, err
	}
	nets := map[string]bool{}
	for _, c := range claims {
		n, _, _ := strings.Cut(c.subject, "/")
		nets[n] = true
	}
	var netList []string
	for n := range nets {
		netList = append(netList, n)
	}
	ps, err := g.loadPeople(ctx, nil, netList)
	if err != nil {
		return nil, err
	}
	hidden, err := g.hiddenAnchors(ctx)
	if err != nil {
		return nil, err
	}
	describeEvidence(claims, ps)
	q := fold(query)
	today := g.now().In(g.loc())
	byKey := map[string]*Place{}
	listed := map[string]bool{} // place key + person
	var order []*Place
	for _, c := range claims {
		p := ps.byAnchor[c.subject]
		if !p.shown(hidden) {
			continue
		}
		city, region, country := strings.TrimSpace(c.str("city")), strings.TrimSpace(c.str("region")), strings.TrimSpace(c.str("country"))
		if city == "" && country == "" {
			continue
		}
		if q != "" && !strings.Contains(fold(city), q) && !strings.Contains(fold(region), q) && !strings.Contains(fold(country), q) {
			continue
		}
		key := fold(city) + "|" + fold(country)
		pl := byKey[key]
		if pl == nil {
			pl = &Place{Key: key, City: city, Region: region, Country: country}
			if city == "" {
				pl.City = country
			} else if gp, ok := geoOfClaim(c); ok {
				pl.Lat, pl.Lon, pl.Matched = gp.Lat, gp.Lon, true
			}
			byKey[key] = pl
			order = append(order, pl)
		}
		lk := key + "|" + p.anchor()
		if listed[lk] {
			continue
		}
		listed[lk] = true
		pl.People = append(pl.People, PlacePerson{Person: *p, Address: claimText(c, today), Why: c.evidence})
	}
	sort.SliceStable(order, func(i, j int) bool {
		if len(order[i].People) != len(order[j].People) {
			return len(order[i].People) > len(order[j].People)
		}
		return fold(order[i].City) < fold(order[j].City)
	})
	for _, pl := range order {
		sort.SliceStable(pl.People, func(i, j int) bool { return pl.People[i].Person.Name < pl.People[j].Person.Name })
		res.Places = append(res.Places, *pl)
	}
	return res, nil
}
