package graph

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"sort"
	"time"

	"most/core/graph/geo"
)

// The world map (graph.md "Map"): people grouped by country, region, city and person, built once
// so the app only picks a band by zoom.

// Map bands.
const (
	BandCountry = "country"
	BandRegion  = "region"
	BandCity    = "city"
	BandPerson  = "person"
)

// MapCluster is one bubble.
type MapCluster struct {
	Key   string  `json:"key"`
	Label string  `json:"label"`
	Lat   float64 `json:"lat"`
	Lon   float64 `json:"lon"`
	Count int     `json:"count"`
	// People are the persons in it, by ID (see MapResult.People).
	People []int64 `json:"people"`
}

// MapPerson is one person on the map.
type MapPerson struct {
	Person
	// Lat and Lon are the person's city centroid, for fitting a cluster on screen.
	Lat     float64    `json:"lat,omitempty"`
	Lon     float64    `json:"lon,omitempty"`
	City    string     `json:"city"`
	Country string     `json:"country"`
	Address string     `json:"address"`
	Why     []Evidence `json:"why"`
	// Inferred is set for a likely place (graph.md "Where people live"): the map marks the face
	// with a dashed ring.
	Inferred bool `json:"inferred,omitempty"`
	// Tier is certain, likely or guess; Precision exact, city, region or country; Certainty 0 to 1.
	Tier      string  `json:"tier"`
	Precision string  `json:"precision"`
	Certainty float64 `json:"certainty"`
	// Chosen is set when the place is the user's choice.
	Chosen bool `json:"chosen,omitempty"`
	// Exact is set when the person's address was geocoded (graph.md "Exact addresses"); ExactLat
	// and ExactLon are that point, which closer zooms show as a pin. Lat and Lon stay the city.
	Exact    bool    `json:"exact,omitempty"`
	ExactLat float64 `json:"exact_lat,omitempty"`
	ExactLon float64 `json:"exact_lon,omitempty"`
}

// MapResult is the map's data.
type MapResult struct {
	State  string                  `json:"state"`
	Bands  map[string][]MapCluster `json:"bands"`
	People map[string]MapPerson    `json:"people"`
	// Unplaced are people whose city the gazetteer does not know, by country.
	Unplaced []MapPerson `json:"unplaced"`
	MyCity   *City       `json:"my_city,omitempty"`
	// Geocode is the exact addresses switch and progress, for the Map's one question.
	Geocode GeocodeStatus `json:"geocode"`
	// PhotosOn is the Photos button's remembered state (graph.md "Layers"); off until turned on.
	PhotosOn bool `json:"photos_on"`
	// GuessesOn is the Guesses button's remembered state (graph.md "Map"); off until turned on.
	GuessesOn bool `json:"guesses_on"`

	markers  []MapMarker
	revision int64
	opening  bool
}

// MapPhotosOn reports whether the Map's Photos layer was last left on.
func (g *Graph) MapPhotosOn(ctx context.Context) bool {
	db, err := g.conn(true)
	if err != nil {
		return false
	}
	v, _ := metaGet(ctx, db, "map/photos")
	return v == "on"
}

// SetMapPhotosOn remembers the Map's Photos button.
func (g *Graph) SetMapPhotosOn(ctx context.Context, on bool) error {
	db, err := g.conn(true)
	if err != nil {
		return err
	}
	v := "off"
	if on {
		v = "on"
	}
	return metaSet(ctx, db, "map/photos", v)
}

type mapCache struct {
	profileID string
	at        time.Time
	gen       int64
	excluded  map[int64]bool
	full      bool
	partial   bool
	res       *MapResult
}

// Map supplies the legacy full response, including bands and the unplaced list.
func (g *Graph) Map(ctx context.Context) (*MapResult, error) {
	return g.MapInProfile(ctx, "")
}

func (g *Graph) MapInProfile(ctx context.Context, profileID string) (*MapResult, error) {
	res, err := g.readMapProjection(ctx, true, profileID)
	if err != nil || res.State != StateOn {
		return res, err
	}
	out := *res
	out.MyCity, out.PhotosOn, out.GuessesOn = g.MyCity(ctx), g.MapPhotosOn(ctx), g.MapGuessesOn(ctx)
	return &out, nil
}

// MapPeople shares the marker projection with the Map's explicit person search.
func (g *Graph) MapPeople(ctx context.Context) (map[string]MapPerson, error) {
	return g.MapPeopleInProfile(ctx, "")
}

func (g *Graph) MapPeopleInProfile(ctx context.Context, profileID string) (map[string]MapPerson, error) {
	res, err := g.readMapProjection(ctx, false, profileID)
	if err != nil {
		return nil, err
	}
	return res.People, nil
}

// A one-shot reader can accept a newer generation. Marker pages instead tell their caller to
// restart traversal so cached and rebuilt pages never mix.
func (g *Graph) readMapProjection(ctx context.Context, full bool, profileID string) (*MapResult, error) {
	const maxAttempts = 3
	for attempt := 1; ; attempt++ {
		res, err := g.mapProjection(ctx, full, nil, 0, profileID)
		if !errors.Is(err, errMapProjectionChanged) || attempt == maxAttempts {
			return res, err
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
}

func (g *Graph) mapProjection(ctx context.Context, full bool, opening *MapMarkerBounds, continuingRevision int64, profileID string) (*MapResult, error) {
	res := &MapResult{State: g.State(), Bands: map[string][]MapCluster{}, People: map[string]MapPerson{}, Unplaced: []MapPerson{}}
	if res.State != StateOn {
		return res, nil
	}
	g.mapMu.Lock()
	defer g.mapMu.Unlock()
	gen := g.gen.Load()
	excluded := g.DiscoveryHidden(ctx)
	var openingRevision int64
	if c := g.mapC; c != nil && c.profileID == profileID && c.gen == gen && maps.Equal(c.excluded, excluded) && g.now().Sub(c.at) < 10*time.Minute &&
		(!c.partial || continuingRevision == c.res.revision) {
		if (!c.res.opening && (!full || c.full)) || (c.res.opening && opening != nil && opening.hasVisible(c.res.markers)) {
			if g.gen.Load() != gen || g.State() != StateOn {
				return nil, errMapProjectionChanged
			}
			return c.res, nil
		}
		if c.res.opening {
			openingRevision = c.res.revision
		}
	}
	hidden, err := g.hiddenAnchors(ctx)
	if err != nil {
		return nil, err
	}
	in, err := g.placeablePersons(ctx, hidden)
	if err != nil {
		return nil, err
	}
	archive, err := g.archiveProjection(ctx, profileID, hidden, excluded)
	if err != nil {
		return nil, err
	}
	res.revision = 1
	if openingRevision != 0 {
		res.revision = openingRevision
	} else if g.mapC != nil {
		res.revision = g.mapC.res.revision + 1
	}
	if opening != nil && openingRevision == 0 && len(in.Persons) > openingMapScope && (archive == nil || len(archive.locations) == 0) {
		markers, err := g.openingMapMarkers(ctx, in, excluded, opening)
		if err != nil {
			return nil, err
		}
		if len(markers) != 0 {
			if g.gen.Load() != gen || g.State() != StateOn {
				return nil, errMapProjectionChanged
			}
			res.markers, res.opening = markers, true
			g.mapC = &mapCache{profileID: profileID, at: g.now(), gen: gen, excluded: excluded, partial: in.sourceFailed, res: res}
			return res, nil
		}
	}
	locs, err := g.resolveLocations(ctx, in)
	if err != nil {
		return nil, err
	}
	if archive != nil {
		for id, place := range archive.locations {
			if locs[id] == nil {
				locs[id] = place
				in.Persons[id] = archive.people[id]
			}
		}
	}
	type acc struct {
		label    string
		lat, lon float64
		n        int
		people   []int64
		seen     map[int64]bool
	}
	bands := map[string]map[string]*acc{BandCountry: {}, BandRegion: {}, BandCity: {}, BandPerson: {}}
	add := func(band, key, label string, lat, lon float64, pid int64) {
		a := bands[band][key]
		if a == nil {
			a = &acc{label: label, seen: map[int64]bool{}}
			bands[band][key] = a
		}
		if a.seen[pid] {
			return
		}
		a.seen[pid] = true
		a.lat += lat
		a.lon += lon
		a.n++
		a.people = append(a.people, pid)
	}
	ids := make([]int64, 0, len(locs))
	for id := range locs {
		if !excluded[id] {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, pid := range ids {
		l := locs[pid]
		p := in.Persons[pid]
		pl := l.Place
		mp := mapPersonAt(p, l)
		res.People[fmt.Sprint(pid)] = mp
		res.markers = append(res.markers, markerFromPerson(mp))
		if !full {
			continue
		}
		country := geo.CountryName(pl.Country)
		if country == "" {
			country = pl.Country
		}
		add(BandCountry, pl.Country, country, pl.Lat, pl.Lon, pid)
		if l.Precision == PrecisionCountry {
			// A country place has no region or city: it stays at the country's point.
			add(BandRegion, pl.Country+"/", country, pl.Lat, pl.Lon, pid)
			add(BandCity, fmt.Sprintf("%s/%.3f/%.3f", pl.Country, pl.Lat, pl.Lon), country, pl.Lat, pl.Lon, pid)
			add(BandPerson, fmt.Sprintf("%d@%s", pid, country), p.Name, pl.Lat, pl.Lon, pid)
			continue
		}
		region := pl.Region
		if region == "" {
			region = country
		}
		add(BandRegion, pl.Country+"/"+region, region, pl.Lat, pl.Lon, pid)
		add(BandCity, fmt.Sprintf("%s/%.3f/%.3f", pl.Country, pl.Lat, pl.Lon), pl.Label, pl.Lat, pl.Lon, pid)
		add(BandPerson, fmt.Sprintf("%d@%s", pid, pl.Label), p.Name, pl.Lat, pl.Lon, pid)
	}
	if full {
		for band, m := range bands {
			list := make([]MapCluster, 0, len(m))
			for key, a := range m {
				// The ring shows the first people by name (graph.md "Clusters are pictures").
				sort.SliceStable(a.people, func(i, j int) bool {
					pi, pj := res.People[fmt.Sprint(a.people[i])], res.People[fmt.Sprint(a.people[j])]
					if pi.Name != pj.Name {
						return pi.Name < pj.Name
					}
					return a.people[i] < a.people[j]
				})
				list = append(list, MapCluster{Key: band + ":" + key, Label: a.label, Lat: a.lat / float64(a.n), Lon: a.lon / float64(a.n),
					Count: a.n, People: a.people})
			}
			sort.Slice(list, func(i, j int) bool {
				if list[i].Count != list[j].Count {
					return list[i].Count > list[j].Count
				}
				return list[i].Key < list[j].Key
			})
			res.Bands[band] = list
		}
		// People whose city did not match: listed by country text from their card.
		claims, err := g.activeClaims(ctx, []string{PredLivesAt}, nil)
		if err == nil {
			placed := map[int64]bool{}
			for id := range locs {
				placed[id] = true
			}
			ids := g.personsOfAnchors(ctx, func() []string {
				var a []string
				for _, c := range claims {
					a = append(a, c.subject)
				}
				return dedupe(a)
			}())
			ps, _ := g.loadPeople(ctx, ids, nil)
			today := g.now().In(g.loc())
			seen := map[int64]bool{}
			for _, c := range claims {
				if ps == nil {
					break
				}
				p := ps.byAnchor[c.subject]
				if p == nil || excluded[p.ID] || placed[p.ID] || seen[p.ID] || !p.shown(hidden) {
					continue
				}
				seen[p.ID] = true
				res.Unplaced = append(res.Unplaced, MapPerson{Person: *p, City: c.str("city"), Country: c.str("country"), Address: claimText(c, today)})
			}
		}
		res.Geocode = g.GeocodeState(ctx)
	}
	if g.gen.Load() != gen || g.State() != StateOn {
		return nil, errMapProjectionChanged
	}
	g.mapC = &mapCache{profileID: profileID, at: g.now(), gen: gen, excluded: excluded, full: full, partial: in.sourceFailed, res: res}
	return res, nil
}

func mapPersonAt(p *Person, l *PersonLocation) MapPerson {
	pl := l.Place
	mp := MapPerson{Person: *p, Lat: pl.Lat, Lon: pl.Lon, City: pl.Label, Country: pl.Country, Address: pl.Address,
		Why: []Evidence{{Source: l.Source, Label: l.Evidence}}, Inferred: l.Tier == TierLikely, Tier: l.Tier,
		Precision: l.Precision, Certainty: l.Certainty, Chosen: l.Chosen}
	if l.Precision == PrecisionExact {
		mp.Exact, mp.ExactLat, mp.ExactLon = true, pl.ExactLat, pl.ExactLon
	}
	return mp
}

// MapPlace is a search answer: where to centre the map.
type MapPlace struct {
	Name    string  `json:"name"`
	Country string  `json:"country"`
	Lat     float64 `json:"lat"`
	Lon     float64 `json:"lon"`
	// Zoom is the band to show: 4 for a country, 9 for a city.
	Zoom int `json:"zoom"`
}

// SearchMap finds a country or a city.
func SearchMap(query string) (*MapPlace, bool) {
	if code := geo.CountryCode(query); code != "" {
		// A country: the mean of its most populous places.
		if p, ok := geo.Capital(code); ok {
			return &MapPlace{Name: geo.CountryName(code), Country: code, Lat: p.Lat, Lon: p.Lon, Zoom: 4}, true
		}
	}
	if p, ok := geo.Locate(query); ok {
		return &MapPlace{Name: p.Name, Country: p.Country, Lat: p.Lat, Lon: p.Lon, Zoom: 9}, true
	}
	return nil, false
}

// PersonLifeEvents are a person's facts, pointers, visits, trips and events, newest first.
func (g *Graph) PersonLifeEvents(ctx context.Context, personID int64) ([]Moment, error) {
	out := []Moment{}
	if g.State() != StateOn {
		return out, nil
	}
	ps, err := g.loadPeople(ctx, []int64{personID}, nil)
	if err != nil {
		return nil, err
	}
	p := ps.byID[personID]
	hidden, err := g.hiddenAnchors(ctx)
	if err != nil {
		return nil, err
	}
	if p == nil || p.hidden(hidden) {
		return out, nil
	}
	states, err := g.signalStates(ctx)
	if err != nil {
		return nil, err
	}
	nowMS := g.now().UnixMilli()
	facts, err := g.factMoments(ctx, 0, p.anchors, hidden)
	if err != nil {
		return nil, err
	}
	for _, m := range facts {
		if s, ok := states[m.Key]; ok && s.hides(nowMS, 0) {
			continue
		}
		out = append(out, m)
	}
	loc := g.loc()
	now := g.now().In(loc)
	day0 := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	var cards []Card
	if g.SourceOn(ctx, SourceNearby) {
		inTown, trips, err := g.nearbyCards(ctx, day0, now, hidden)
		if err != nil {
			return nil, err
		}
		cards = append(cards, inTown...)
		for _, t := range trips {
			t.Line = "You'll be in " + t.Line
			cards = append(cards, t)
		}
	}
	if g.SourceOn(ctx, SourceCalendar) {
		evs, err := g.eventCards(ctx, day0, now, hidden)
		if err != nil {
			return nil, err
		}
		for _, e := range evs {
			e.Line = "Going to " + e.Title + " · " + dayWord(day0, time.UnixMilli(e.TS).In(loc))
			cards = append(cards, e)
		}
	}
	if feed, err := g.feedEventCards(ctx, day0, hidden); err == nil {
		for _, e := range feed {
			e.Line = "Going to " + e.Title + " · " + dayWord(day0, time.UnixMilli(e.TS).In(loc))
			cards = append(cards, e)
		}
	}
	for _, c := range cards {
		mine := c.Person != nil && c.Person.ID == personID
		for _, q := range c.People {
			mine = mine || q.ID == personID
		}
		if !mine {
			continue
		}
		if s, ok := states[c.Key]; ok && s.hides(nowMS, 0) {
			continue
		}
		out = append(out, Moment{PersonID: personID, Key: c.Key, Kind: c.Kind, TS: c.TS, Line: c.Line, Source: c.Source, Why: c.Why,
			PointerURL: c.PointerURL, ConversationID: c.ConversationID, Actions: []string{"dismiss"}})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].TS > out[j].TS })
	return out, nil
}

// KeepInfo is the profile's Keep in touch section.
type KeepInfo struct {
	Keep
	// Rhythm says how often they talk: "You usually talk every 2 weeks; last 4 months ago".
	Rhythm string `json:"rhythm,omitempty"`
	// Due is true when the person is fading or due; DueLine says so.
	Due     bool   `json:"due"`
	DueLine string `json:"due_line,omitempty"`
	Key     string `json:"key,omitempty"`
	LastTS  int64  `json:"last_ts,omitempty"`
}

// PersonKeepInfo is a person's Keep in touch section.
func (g *Graph) PersonKeepInfo(ctx context.Context, personID int64) (*KeepInfo, error) {
	k, err := g.PersonKeep(ctx, personID)
	if err != nil {
		return nil, err
	}
	info := &KeepInfo{Keep: k}
	excluded := g.DiscoveryHidden(ctx)
	if g.State() != StateOn || !g.SourceOn(ctx, SourceHistory) || excluded[personID] {
		return info, nil
	}
	all, err := g.rhythms(ctx)
	if err != nil {
		return nil, err
	}
	r := all[personID]
	if r == nil {
		return info, nil
	}
	now := g.now().In(g.loc())
	silence := now.Sub(time.UnixMilli(r.LastTS))
	info.LastTS = r.LastTS
	if r.Sessions >= 2 {
		info.Rhythm = fmt.Sprintf("You usually talk %s; last %s ago", every(r.Rhythm), span(silence))
	} else {
		info.Rhythm = fmt.Sprintf("Last talked %s ago", span(silence))
	}
	states, err := g.signalStates(ctx)
	if err != nil {
		return nil, err
	}
	hidden, err := g.hiddenAnchors(ctx)
	if err != nil {
		return nil, err
	}
	cands, _, _, err := g.reconnectCandidates(ctx, now, hidden, states, excluded)
	if err != nil {
		return nil, err
	}
	for _, c := range cands {
		if c.p.ID == personID {
			day0 := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
			card := reconnectCard(c, now, day0, nil)
			info.Due, info.Key = true, card.Key
			info.DueLine = "Drifting apart: " + card.Line
			if c.keep.CadenceDays > 0 {
				info.DueLine = "Time to get in touch: " + card.Line
			}
		}
	}
	return info, nil
}
