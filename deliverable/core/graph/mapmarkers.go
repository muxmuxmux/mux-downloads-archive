package graph

import (
	"context"
	"errors"
	"sort"
)

var errMapProjectionChanged = errors.New("map projection changed")

// MapSettings contains the independent, inexpensive settings needed to open the viewport.
type MapSettings struct {
	State     string        `json:"state"`
	MyCity    *City         `json:"my_city,omitempty"`
	Geocode   GeocodeStatus `json:"geocode"`
	PhotosOn  bool          `json:"photos_on"`
	GuessesOn bool          `json:"guesses_on"`
}

func (g *Graph) MapSettings(ctx context.Context) MapSettings {
	out := MapSettings{State: g.State()}
	if out.State == StateOn {
		out.MyCity, out.PhotosOn, out.GuessesOn = g.MyCity(ctx), g.MapPhotosOn(ctx), g.MapGuessesOn(ctx)
		out.Geocode = g.mapGeocodePreferences(ctx)
	}
	return out
}

// MapMarker carries only display fields for the interactive map, including its gated point.
type MapMarker struct {
	ID        int64   `json:"id"`
	Name      string  `json:"name"`
	Avatar    string  `json:"avatar,omitempty"`
	Archived  bool    `json:"archived,omitempty"`
	Lat       float64 `json:"lat"`
	Lon       float64 `json:"lon"`
	City      string  `json:"city,omitempty"`
	Country   string  `json:"country,omitempty"`
	Inferred  bool    `json:"inferred,omitempty"`
	Tier      string  `json:"tier"`
	Precision string  `json:"precision"`
	Exact     bool    `json:"exact,omitempty"`
	ExactLat  float64 `json:"exact_lat,omitempty"`
	ExactLon  float64 `json:"exact_lon,omitempty"`
}

func markerFromPerson(p MapPerson) MapMarker {
	return MapMarker{ID: p.ID, Name: p.Name, Avatar: p.Avatar, Archived: p.Archived, Lat: p.Lat, Lon: p.Lon,
		City: p.City, Country: p.Country, Inferred: p.Inferred, Tier: p.Tier, Precision: p.Precision,
		Exact: p.Exact, ExactLat: p.ExactLat, ExactLon: p.ExactLon}
}

type MapMarkerBounds struct {
	South          float64 `json:"south"`
	North          float64 `json:"north"`
	West           float64 `json:"west"`
	East           float64 `json:"east"`
	Exact          bool    `json:"exact"`
	IncludeGuesses bool    `json:"include_guesses"`
}

func (b MapMarkerBounds) contains(m MapMarker) bool {
	lat, lon := m.Lat, m.Lon
	if b.Exact && m.Exact {
		lat, lon = m.ExactLat, m.ExactLon
	}
	if lat < b.South || lat > b.North {
		return false
	}
	if b.West > b.East {
		return lon >= b.West || lon <= b.East
	}
	return lon >= b.West && lon <= b.East
}

func (b MapMarkerBounds) visible(m MapMarker) bool {
	return (b.IncludeGuesses || m.Tier != TierGuess) && b.contains(m)
}

func (b MapMarkerBounds) hasVisible(markers []MapMarker) bool {
	for _, marker := range markers {
		if b.visible(marker) {
			return true
		}
	}
	return false
}

const openingMapScope = 128

// openingMapMarkers resolves a small set of people by the same rules as the full map. Card and
// chosen places near the opening viewport give the scope a head start on finding visible people.
func (g *Graph) openingMapMarkers(ctx context.Context, in *LocationInput, excluded map[int64]bool, bounds *MapMarkerBounds) ([]MapMarker, error) {
	ids := make([]int64, 0, len(in.Persons))
	for id := range in.Persons {
		if !excluded[id] {
			ids = append(ids, id)
		}
	}
	if len(ids) <= openingMapScope {
		return nil, nil
	}
	priority := map[int64]bool{}
	prioritize := func(anchor string, place LocationPlace) {
		if person := in.PersonOf(anchor); person != nil && bounds.contains(MapMarker{Lat: place.Lat, Lon: place.Lon}) {
			priority[person.ID] = true
		}
	}
	if g.SourceOn(ctx, SourceContacts) {
		claims, _ := g.activeClaims(ctx, []string{PredLivesAt}, nil)
		for _, c := range claims {
			if place, _, ok := placeOfCardClaim(c); ok {
				prioritize(c.subject, place)
			}
		}
	}
	choices, _ := g.locationChoices(ctx)
	for anchor, choice := range choices {
		if choice.Key != "" {
			prioritize(anchor, choice.Place)
		}
	}
	sort.Slice(ids, func(i, j int) bool {
		if priority[ids[i]] != priority[ids[j]] {
			return priority[ids[i]]
		}
		return ids[i] < ids[j]
	})
	ids = ids[:openingMapScope]
	scope := &LocationInput{Persons: make(map[int64]*Person, len(ids)), people: in.people, scope: ids}
	for _, id := range ids {
		scope.Persons[id] = in.Persons[id]
	}
	locations, err := g.resolveLocations(ctx, scope)
	in.sourceFailed = scope.sourceFailed
	if err != nil {
		return nil, err
	}
	markers := make([]MapMarker, 0, len(locations))
	for _, id := range ids {
		if location := locations[id]; location != nil {
			marker := markerFromPerson(mapPersonAt(scope.Persons[id], location))
			if bounds.visible(marker) {
				markers = append(markers, marker)
			}
		}
	}
	return markers, nil
}

type MapMarkerQuery struct {
	ProfileID string           `json:"profile_id"`
	Bounds    *MapMarkerBounds `json:"bounds,omitempty"`
	Revision  int64            `json:"revision"`
	Offset    int              `json:"offset"`
	Limit     int              `json:"limit"`
}

type MapMarkerPage struct {
	State    string      `json:"state"`
	Revision int64       `json:"revision"`
	Next     *int        `json:"next"`
	Restart  bool        `json:"restart,omitempty"`
	Markers  []MapMarker `json:"markers"`
}

// MapMarkers pages a single generation of the existing map cache. The optional opening
// viewport batch is a preview; its IDs also occur in the full, ID-ordered traversal.
func (g *Graph) MapMarkers(ctx context.Context, q MapMarkerQuery) (MapMarkerPage, error) {
	var opening *MapMarkerBounds
	if q.Revision == 0 && q.Offset == 0 {
		opening = q.Bounds
	}
	res, err := g.mapProjection(ctx, false, opening, q.Revision, q.ProfileID)
	if errors.Is(err, errMapProjectionChanged) {
		return MapMarkerPage{Restart: true}, nil
	}
	if err != nil {
		return MapMarkerPage{}, err
	}
	page := MapMarkerPage{State: res.State, Revision: res.revision, Markers: []MapMarker{}}
	if res.State != StateOn {
		return page, nil
	}
	if q.Revision != 0 && q.Revision != res.revision {
		page.Restart = true
		return page, nil
	}
	limit := min(q.Limit, 1024)
	if limit <= 0 {
		limit = 128
	}
	if opening != nil && (res.opening || len(res.markers) > limit) {
		for _, marker := range res.markers {
			if opening.visible(marker) {
				page.Markers = append(page.Markers, marker)
				if len(page.Markers) == limit {
					break
				}
			}
		}
		if len(page.Markers) > 0 {
			next := 0
			page.Next = &next
			return page, nil
		}
	}
	start := min(max(q.Offset, 0), len(res.markers))
	end := min(start+limit, len(res.markers))
	page.Markers = res.markers[start:end]
	if end < len(res.markers) {
		page.Next = &end
	}
	return page, nil
}
