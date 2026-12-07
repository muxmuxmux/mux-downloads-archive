package graph

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"most/core/graph/geo"
)

// Nearby (graph.md "Nearby"): the user's city, who lives there or near, who is in town, and the
// user's own trips. City-level only: no coordinates of the user are ever stored.

const (
	nearKm       = 100.0
	inCityKm     = 50.0
	nearestKm    = 50.0
	SourceNearby = "nearby"
)

func init() {
	Sources = append(Sources, Source{ID: SourceNearby, Name: "Your city", Group: "Location",
		Reads: "The city you set for Nearby: typed, or from one coarse location read when you tap Use my location. Only the city is kept.",
		Gives: "Who lives in your city or near it, who is in town, and who lives where you are going.",
		Class: "green", Handling: "ingest", Hosts: []string{}, Needs: "Nothing; location once, only when you tap Use my location",
		DefaultOn: true, Stored: true})
	SignalKinds = append(SignalKinds,
		SignalKind{ID: KindInTown, Label: "In town", Source: SourceNearby, Actions: []string{"message", "dismiss", "hide_person"}},
		SignalKind{ID: KindTrip, Label: "Your trips", Source: SourceNearby, Actions: []string{"dismiss"}})
	RegisterMoments(inTownMoments)
}

// Kinds of Nearby cards.
const (
	KindInTown = "in_town"
	KindTrip   = "trip"
)

// City is the user's city.
type City struct {
	Name    string  `json:"name"`
	Region  string  `json:"region,omitempty"`
	Country string  `json:"country"`
	Lat     float64 `json:"lat"`
	Lon     float64 `json:"lon"`
}

func cityOf(p geo.Place) *City {
	return &City{Name: p.Name, Region: p.Region, Country: p.Country, Lat: p.Lat, Lon: p.Lon}
}

// MyCity is the user's city, nil when unset or Nearby is off.
func (g *Graph) MyCity(ctx context.Context) *City {
	if !g.SourceOn(ctx, SourceNearby) {
		return nil
	}
	db, err := g.conn(true)
	if err != nil {
		return nil
	}
	raw, _ := metaGet(ctx, db, "nearby/city")
	if raw == "" {
		return nil
	}
	var c City
	if json.Unmarshal([]byte(raw), &c) != nil || c.Name == "" {
		return nil
	}
	return &c
}

// SetMyCity sets the user's city from a name ("Lisbon", "Lisbon, Portugal") or from a point, which
// is matched to the nearest gazetteer place and then forgotten. An empty name and no point clears it.
func (g *Graph) SetMyCity(ctx context.Context, name string, lat, lon *float64) (*City, error) {
	db, err := g.conn(true)
	if err != nil {
		return nil, err
	}
	g.dropMoments()
	var p geo.Place
	var ok bool
	switch {
	case lat != nil && lon != nil:
		p, ok = geo.Nearest(*lat, *lon, nearestKm)
		if !ok {
			return nil, fmt.Errorf("no city within %d km of where you are", int(nearestKm))
		}
	case strings.TrimSpace(name) != "":
		p, ok = geo.Locate(name)
		if !ok {
			return nil, fmt.Errorf("no city called %q", strings.TrimSpace(name))
		}
	default:
		_, err = db.ExecContext(ctx, `DELETE FROM g_meta WHERE key = 'nearby/city'`)
		return nil, err
	}
	c := cityOf(p)
	b, _ := json.Marshal(c)
	return c, metaSet(ctx, db, "nearby/city", string(b))
}

// SearchCities lists gazetteer cities for the city picker.
func SearchCities(query string, limit int) []City {
	out := []City{}
	if p, ok := geo.Locate(query); ok {
		out = append(out, *cityOf(p))
	}
	return out
}

// home is one person's geocoded address.
type home struct {
	person  *Person
	place   geo.Place
	address string
	why     []Evidence
	// query is the street address to geocode, "" when the card holds only a city.
	query string
}

// homes geocodes every shown person's card addresses.
func (g *Graph) homes(ctx context.Context, hidden map[string]bool) ([]home, *people, error) {
	claims, err := g.activeClaims(ctx, []string{PredLivesAt}, nil)
	if err != nil || len(claims) == 0 {
		return nil, nil, err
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
		return nil, nil, err
	}
	describeEvidence(claims, ps)
	today := g.now().In(g.loc())
	var out []home
	for _, c := range claims {
		p := ps.byAnchor[c.subject]
		if !p.shown(hidden) {
			continue
		}
		pl, ok := geoOfClaim(c)
		if !ok {
			continue
		}
		out = append(out, home{person: p, place: pl, address: claimText(c, today), why: c.evidence, query: geocodeQuery(c)})
	}
	return out, ps, nil
}

// geoOfClaim matches an address claim to the gazetteer: its city (in its country), else its
// formatted text, within the card's country when it has one.
func geoOfClaim(c *claim) (geo.Place, bool) {
	if city := c.str("city"); city != "" {
		if p, ok := geo.City(city, c.str("country")); ok {
			return p, true
		}
		if p, ok := geo.City(city, ""); ok && c.str("country") == "" {
			return p, true
		}
	}
	if f := c.str("formatted"); f != "" {
		p, _, ok := geo.LocateIn(f, c.str("country"))
		return p, ok
	}
	return geo.Place{}, false
}

// NearbyPerson is one person in Nearby, with where they live.
type NearbyPerson struct {
	Person  Person     `json:"person"`
	Address string     `json:"address"`
	City    string     `json:"city"`
	Km      int        `json:"km"`
	Why     []Evidence `json:"why"`
}

// NearbyResult is the Nearby screen.
type NearbyResult struct {
	State  string         `json:"state"`
	City   *City          `json:"city,omitempty"`
	Here   []NearbyPerson `json:"here"`
	Near   []NearbyPerson `json:"near"`
	InTown []Card         `json:"in_town"`
	Trips  []Card         `json:"trips"`
}

// Nearby builds the Nearby screen.
func (g *Graph) Nearby(ctx context.Context) (*NearbyResult, error) {
	res := &NearbyResult{State: g.State(), Here: []NearbyPerson{}, Near: []NearbyPerson{}, InTown: []Card{}, Trips: []Card{}}
	if res.State != StateOn {
		return res, nil
	}
	res.City = g.MyCity(ctx)
	if res.City == nil {
		return res, nil
	}
	hidden, err := g.hiddenAnchors(ctx)
	if err != nil {
		return nil, err
	}
	hs, _, err := g.homes(ctx, hidden)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, h := range hs {
		km := geo.Distance(res.City.Lat, res.City.Lon, h.place.Lat, h.place.Lon)
		if km > nearKm {
			continue
		}
		key := h.person.anchor()
		if seen[key] {
			continue
		}
		seen[key] = true
		np := NearbyPerson{Person: *h.person, Address: h.address, City: h.place.Name, Km: int(km + 0.5), Why: h.why}
		if km <= inCityKm && h.place.Name == res.City.Name || km < 15 {
			res.Here = append(res.Here, np)
		} else {
			res.Near = append(res.Near, np)
		}
	}
	sort.SliceStable(res.Here, func(i, j int) bool { return res.Here[i].Person.Name < res.Here[j].Person.Name })
	sort.SliceStable(res.Near, func(i, j int) bool { return res.Near[i].Km < res.Near[j].Km })
	loc := g.loc()
	now := g.now().In(loc)
	day0 := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	inTown, trips, err := g.nearbyCards(ctx, day0, now, hidden)
	if err != nil {
		return nil, err
	}
	res.InTown, res.Trips = inTown, trips
	return res, nil
}

// nearbyCards are the coming week's in-town and trip cards from the phone calendar.
func (g *Graph) nearbyCards(ctx context.Context, day0, now time.Time, hidden map[string]bool) ([]Card, []Card, error) {
	inTown, trips := []Card{}, []Card{}
	my := g.MyCity(ctx)
	if my == nil || !g.SourceOn(ctx, SourceCalendar) {
		return inTown, trips, nil
	}
	evs, byItem, ps, err := g.upcomingEvents(ctx, day0, now)
	if err != nil {
		return nil, nil, err
	}
	hs, _, err := g.homes(ctx, hidden)
	if err != nil {
		return nil, nil, err
	}
	homeOf := map[int64][]home{}
	for _, h := range hs {
		homeOf[h.person.ID] = append(homeOf[h.person.ID], h)
	}
	loc := now.Location()
	seenTrip := map[string]bool{}
	for _, e := range evs {
		if e.p.Location == "" {
			continue
		}
		pl, ok := geo.Locate(e.p.Location)
		if !ok {
			continue
		}
		start := time.UnixMilli(e.ts).In(loc)
		when := dayWord(day0, start)
		cal := "Phone calendar"
		if e.p.Calendar != "" {
			cal = fmt.Sprintf("Phone calendar '%s'", e.p.Calendar)
		}
		evWhy := Evidence{Source: SourceCalendar, Label: cal, Note: fmt.Sprintf("%s at %s", titleOf(e), e.p.Location)}
		dist := geo.Distance(my.Lat, my.Lon, pl.Lat, pl.Lon)
		if dist <= inCityKm {
			// People attending here whose home is elsewhere are in town.
			for _, pid := range byItem[e.itemID] {
				p := ps.byID[pid]
				if !p.shown(hidden) {
					continue
				}
				hh := homeOf[pid]
				if len(hh) == 0 {
					continue
				}
				away := true
				for _, h := range hh {
					if geo.Distance(my.Lat, my.Lon, h.place.Lat, h.place.Lon) <= nearKm {
						away = false
					}
				}
				if !away {
					continue
				}
				why := []Evidence{evWhy}
				why = append(why, Evidence{Source: SourceContacts, Label: "Lives in " + hh[0].place.Name, Note: hh[0].address})
				inTown = append(inTown, Card{Key: fmt.Sprintf("%s:%s:%s", KindInTown, p.anchor(), start.Format(time.DateOnly)),
					Kind: KindInTown, Day: start.Format(time.DateOnly), TS: e.ts, Person: p, Title: p.Name,
					Line: fmt.Sprintf("In %s %s", my.Name, when), Detail: titleOf(e), Source: "From your phone calendar",
					Why: why, Actions: []string{"message", "dismiss", "hide_person"}})
			}
			continue
		}
		if dist <= nearKm {
			continue
		}
		// A trip: who lives there.
		key := fmt.Sprintf("%s:%s:%s", KindTrip, geo.Fold(pl.Name), start.Format(time.DateOnly))
		if seenTrip[key] {
			continue
		}
		seenTrip[key] = true
		var there []Person
		got := map[int64]bool{}
		for _, h := range hs {
			if !got[h.person.ID] && geo.Distance(pl.Lat, pl.Lon, h.place.Lat, h.place.Lon) <= nearKm {
				got[h.person.ID] = true
				there = append(there, *h.person)
			}
		}
		line := fmt.Sprintf("%s %s", pl.Name, when)
		detail := "Nobody you know lives there yet"
		if len(there) > 0 {
			sort.SliceStable(there, func(i, j int) bool { return there[i].Name < there[j].Name })
			verb := "live"
			if len(there) == 1 {
				verb = "lives"
			}
			detail = names(there) + " " + verb + " there"
		}
		c := Card{Key: key, Kind: KindTrip, Day: start.Format(time.DateOnly), TS: e.ts, People: there, Title: titleOf(e),
			Line: line, Detail: detail, Source: "From your phone calendar", Why: []Evidence{evWhy}, Actions: []string{"dismiss"}}
		if len(there) > 0 {
			c.Person = &there[0]
		}
		trips = append(trips, c)
	}
	return inTown, trips, nil
}

func titleOf(e upcomingEvent) string {
	if e.p.Title != "" {
		return e.p.Title
	}
	return e.title
}

// dayWord says a day relative to today: "today", "tomorrow", "on Thursday".
func dayWord(day0, t time.Time) string {
	switch dayOffset(day0, t.UnixMilli(), t.Location()) {
	case 0:
		return "today"
	case 1:
		return "tomorrow"
	}
	return "on " + t.Weekday().String()
}

// inTownMoments: being in town today lifts the person's row (graph.md "Inbox lifts").
func inTownMoments(ctx context.Context, g *Graph, day0 time.Time, hidden map[string]bool) ([]Moment, error) {
	inTown, _, err := g.nearbyCards(ctx, day0, g.now().In(day0.Location()), hidden)
	if err != nil {
		return nil, err
	}
	var out []Moment
	for _, c := range inTown {
		if c.Day != day0.Format(time.DateOnly) {
			continue
		}
		out = append(out, Moment{PersonID: c.Person.ID, Key: c.Key, Kind: KindInTown, TS: c.TS, Line: c.Line,
			Source: c.Source, Why: c.Why, Lift: true, Actions: []string{"dismiss"}})
	}
	return out, nil
}
