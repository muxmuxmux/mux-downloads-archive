package graph

import (
	"context"

	"fmt"
	"most/core/store"
	"sort"
	"strings"

	"most/core/graph/geo"
)

// Where people live (graph.md "Where people live"): every location source gives candidates, each a
// place with a precision, a certainty and its evidence; the combiner turns a person's candidates
// into one place and one certainty.
//
// A source plugs in one of two ways:
//
//   - computed when asked, from the main store or graph.db: RegisterLocationSource with a
//     LocationSource whose Candidates func returns candidates for the people in the input;
//   - found once by an extractor and kept (an email signature's city): record a located_in claim
//     (LocatedInClaim) against the extractor's observation, as every extractor records claims
//     (addObservation and reconcileClaims). The claims source below reads every active located_in
//     claim as a candidate while its observation's source is on, so forgetting the source forgets
//     the places.

// Precisions, finest first.
const (
	PrecisionExact   = "exact"
	PrecisionCity    = "city"
	PrecisionRegion  = "region"
	PrecisionCountry = "country"
)

// Certainty tiers.
const (
	TierCertain = "certain"
	TierLikely  = "likely"
	TierGuess   = "guess"
)

// Candidate kinds: which kind of evidence a candidate is, one candidate per kind and place.
const (
	LocUser          = "user"           // the user's choice in the picker
	LocCard          = "card"           // a contact card address
	LocPhotoAccepted = "photo_accepted" // a photo home the user accepted
	LocPhotoHome     = "photo_home"     // "Probably lives in", from photo days
	LocPhotoArea     = "photo_area"     // "Most seen in", the city of most photo days
	LocText          = "text"           // a move they wrote about (lives_in)
	LocGitHub        = "github"         // the GitHub profile's location
	LocProfile       = "profile"        // a LinkedIn (or other) profile's location
	LocPhoneArea     = "phone_area"     // a North American area code and prefix
	LocPhoneCountry  = "phone_country"  // a phone number's country code
	LocShared        = "shared"         // live and static locations they sent
	LocCalendar      = "calendar"       // calendar events with a location they attended
	LocClaim         = "claim"          // a located_in claim from an extractor
)

// PredLocatedIn is a place an extractor found for a person. Its value holds the place's label,
// city, region, country, lat, lon and address (any may be missing), its precision and the evidence
// in words; the claim's confidence is the certainty.
const PredLocatedIn = "located_in"

func init() {
	Predicates = append(Predicates, Predicate{ID: PredLocatedIn, Label: "Lives in", Many: true, Sensitivity: "private"})
}

// LocationPlace is where a candidate puts a person.
type LocationPlace struct {
	// Label names the place as shown: "Ottawa", "Ontario", "Canada", or the address.
	Label   string  `json:"label"`
	City    string  `json:"city,omitempty"`
	Region  string  `json:"region,omitempty"`
	Country string  `json:"country,omitempty"` // ISO 3166-1 alpha-2
	Lat     float64 `json:"lat"`
	Lon     float64 `json:"lon"`
	// Address is the written address, for directions, when the place is one.
	Address string `json:"address,omitempty"`
	// ExactLat and ExactLon are the geocoded point of an exact place; Lat and Lon stay its city.
	ExactLat float64 `json:"exact_lat,omitempty"`
	ExactLon float64 `json:"exact_lon,omitempty"`

	cityID       int    // GeoNames identity, when resolved in this read
	localityOnly bool   // Contact card text consists only of its structured locality fields.
	photoCity    string // Exact Google Photos city group used by the location source.
}

// LocationCandidate is one source's answer to where a person lives.
type LocationCandidate struct {
	// Key names the candidate within its person, stable across reads: "<kind>:<place>". The
	// picker's choice stores it.
	Key      string `json:"key"`
	PersonID int64  `json:"person_id"`
	// Anchor is the identity it is about, "<network>/<native_id>", when it is about one.
	Anchor string `json:"anchor,omitempty"`
	// Source is the source registry ID whose switch gates it ("user" for the user's choice).
	Source    string        `json:"source"`
	Kind      string        `json:"kind"`
	Place     LocationPlace `json:"place"`
	Precision string        `json:"precision"`
	// Certainty is how sure the source is, 0 to 1.
	Certainty float64 `json:"certainty"`
	// Evidence says why, in words: "From their GitHub profile", "Area code 613".
	Evidence string `json:"evidence"`
	// TS is when it was last seen, 0 when not dated.
	TS int64 `json:"ts,omitempty"`
}

// LocationSource computes candidates when asked.
type LocationSource struct {
	// Kind is the candidates' kind, for tests and logs.
	Kind string
	// Source is the registry source that must be on for it to run; "" runs always.
	Source string
	// Candidates returns candidates for the people in the input (in.Persons), only for them.
	Candidates func(ctx context.Context, g *Graph, in *LocationInput) ([]LocationCandidate, error)
}

// LocationInput is what a location source gets: the people Graph places.
type LocationInput struct {
	// Persons are the people Graph places (graph.md "Who is placed"), by ID.
	Persons      map[int64]*Person
	people       *people
	scope        []int64
	sourceFailed bool
}

// scopedPeople adds a person/identity restriction for a single focused location read.
func (in *LocationInput) scopedPeople(column string, args []any) (string, []any) {
	if in.scope == nil {
		return "", args
	}
	for _, id := range in.scope {
		args = append(args, id)
	}
	return " AND " + column + " IN (" + placeholders(len(in.scope)) + ")", args
}

func (in *LocationInput) claimAnchors() []string {
	if in.scope == nil {
		return nil
	}
	var out []string
	for _, p := range in.Persons {
		out = append(out, p.anchors...)
	}
	return out
}

func (in *LocationInput) scopedIdentitySQL() (string, []any) {
	where, args := in.scopedPeople("pi.person_id", nil)
	if where == "" {
		return "", nil
	}
	return " AND id IN (SELECT pi.identity_id FROM most_person_identity pi WHERE 1=1" + where + ")", args
}

// PersonOf is the placed person an identity ("<network>/<native_id>") belongs to, nil for none.
func (in *LocationInput) PersonOf(anchor string) *Person {
	if in == nil || in.people == nil {
		return nil
	}
	p := in.people.byAnchor[anchor]
	if p == nil || in.Persons[p.ID] == nil {
		return nil
	}
	return p
}

var locationSources []LocationSource

// RegisterLocationSource adds a computed location source; call it from an init func.
func RegisterLocationSource(s LocationSource) {
	locationSources = append(locationSources, s)
}

// LocatedInClaim is the claim an extractor records for a place it found about the observation's
// subject. certainty is the claim's confidence; evidence says where in words ("In the signature of
// their email · 2 Dec").
func LocatedInClaim(place LocationPlace, precision string, certainty float64, evidence string) newClaim {
	v := map[string]any{"label": place.Label, "precision": precision, "evidence": evidence}
	for k, s := range map[string]string{"city": place.City, "region": place.Region, "country": place.Country, "address": place.Address} {
		if s != "" {
			v[k] = s
		}
	}
	if place.Lat != 0 || place.Lon != 0 {
		v["lat"], v["lon"] = place.Lat, place.Lon
	}
	return newClaim{Predicate: PredLocatedIn, Value: v, Method: MethodInferred, Confidence: clamp01(certainty)}
}

// PlaceOfText matches free text ("Ottawa, ON", "Bratislava, Slovakia", "Ontario", "Canada") to a
// place: a city when the gazetteer knows one, else a region, else a country.
func PlaceOfText(text string) (LocationPlace, string, bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return LocationPlace{}, "", false
	}
	parts := strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == '\n' || r == ';' || r == '·' || r == '/' || r == '|' })
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	// "City, ST": a US state or Canadian province code narrows the city to its country.
	if len(parts) == 2 {
		if region := geo.RegionAbbrev(parts[1], ""); region != "" && len(parts[1]) == 2 {
			for _, cc := range []string{"US", "CA"} {
				if geo.RegionAbbrev(parts[1], cc) == "" {
					continue
				}
				if p, ok := geo.City(parts[0], cc); ok && geo.Fold(p.Region) == geo.Fold(geo.RegionAbbrev(parts[1], cc)) {
					return cityPlace(p), PrecisionCity, true
				}
			}
		}
	}
	country := ""
	if len(parts) > 1 && geo.CountryCode(parts[len(parts)-1]) != "" {
		country = parts[len(parts)-1]
	}
	// A city: a whole part (postal codes dropped), last part first, else its first or last words
	// when they are a real name, not a short word like "the".
	for i := len(parts) - 1; i >= 0; i-- {
		words := placeWords(parts[i])
		if len(words) == 0 || notAPlace[geo.Fold(strings.Join(words, " "))] {
			continue
		}
		whole := strings.Join(words, " ")
		if geo.CountryCode(whole) != "" && i == len(parts)-1 {
			continue
		}
		try := []string{whole}
		for n := len(words) - 1; n >= 1; n-- {
			try = append(try, strings.Join(words[:n], " "), strings.Join(words[len(words)-n:], " "))
		}
		for j, cand := range try {
			if j > 0 && (len([]rune(cand)) < 4 || notAPlace[geo.Fold(cand)]) {
				continue
			}
			// A part that is a region's whole name is the region, not a village named after one of
			// its words ("British Columbia" is not Columbia, Ontario).
			if j == 1 {
				if r, ok := geo.Region(whole, country); ok {
					return regionPlace(r), PrecisionRegion, true
				}
			}
			p, ok := geo.City(cand, country)
			if !ok {
				continue
			}
			// A region of that name elsewhere with far more people is the region ("Ontario"), but
			// a city in its own namesake region stays the city ("Lisbon").
			if r, ok := geo.Region(cand, country); ok && j == 0 && geo.Fold(p.Region) != geo.Fold(r.Region) && r.Population > 3*p.Population {
				return regionPlace(r), PrecisionRegion, true
			}
			return cityPlace(p), PrecisionCity, true
		}
	}
	// A region, in the country named after it when there is one.
	for _, part := range parts {
		if part == "" || geo.CountryCode(part) != "" {
			continue
		}
		if p, ok := geo.Region(part, country); ok {
			return regionPlace(p), PrecisionRegion, true
		}
	}
	for i := len(parts) - 1; i >= 0; i-- {
		if p, ok := geo.Country(parts[i]); ok {
			return countryPlace(p), PrecisionCountry, true
		}
	}
	return LocationPlace{}, "", false
}

// notAPlace are words profiles write for a location that are no place.
var notAPlace = map[string]bool{"earth": true, "planet earth": true, "world": true, "worldwide": true, "internet": true,
	"the internet": true, "remote": true, "home": true, "everywhere": true, "anywhere": true, "nowhere": true, "cloud": true,
	"localhost": true, "online": true, "the": true, "here": true, "global": true}

// placeWords are a part's words without the ones holding digits (postal codes, street numbers).
func placeWords(part string) []string {
	var words []string
	for _, w := range strings.Fields(part) {
		if strings.IndexFunc(w, func(r rune) bool { return r >= '0' && r <= '9' }) >= 0 {
			continue
		}
		words = append(words, w)
	}
	return words
}

func cityPlace(p geo.Place) LocationPlace {
	return LocationPlace{Label: p.Name, City: p.Name, Region: p.Region, Country: p.Country, Lat: p.Lat, Lon: p.Lon, cityID: p.ID}
}

func regionPlace(p geo.Place) LocationPlace {
	return LocationPlace{Label: p.Name, Region: p.Region, Country: p.Country, Lat: p.Lat, Lon: p.Lon}
}

func countryPlace(p geo.Place) LocationPlace {
	return LocationPlace{Label: p.Name, Country: p.Country, Lat: p.Lat, Lon: p.Lon}
}

// placeKey is a candidate key's place part: the precision and the folded place.
func placeKey(precision string, p LocationPlace) string {
	switch precision {
	case PrecisionCountry:
		return "country/" + p.Country
	case PrecisionRegion:
		return "region/" + p.Country + "/" + geo.Fold(p.Region)
	case PrecisionExact:
		return fmt.Sprintf("exact/%.4f/%.4f", p.ExactLat, p.ExactLon)
	}
	return fmt.Sprintf("city/%s/%s", p.Country, geo.Fold(p.City))
}

// candidateKey is a candidate's key.
func candidateKey(kind, precision string, p LocationPlace) string {
	return kind + ":" + placeKey(precision, p)
}

// TierOf reads a certainty as a tier.
func TierOf(certainty float64) string {
	switch {
	case certainty >= 0.85:
		return TierCertain
	case certainty >= 0.5:
		return TierLikely
	}
	return TierGuess
}

func clamp01(f float64) float64 {
	return min(1, max(0, f))
}

// placeablePersons uses the same known-person admission as Graph before resolving map places.
func (g *Graph) placeablePersons(ctx context.Context, hidden map[string]bool, scope ...int64) (*LocationInput, error) {
	ps, err := g.loadPeople(ctx, scope, nil)
	if err != nil {
		return nil, err
	}
	known, err := store.New(g.main).GraphKnownPeople(ctx, "", g.SourceOn(ctx, SourceGitHub))
	if err != nil {
		return nil, err
	}
	in := &LocationInput{Persons: map[int64]*Person{}, people: ps, scope: scope}
	for id, p := range ps.byID {
		if known[id] && !p.self && !p.hidden(hidden) {
			in.Persons[id] = p
		}
	}
	return in, nil
}

// locationCandidates gathers every source's candidates for the input's people, by person, best
// first by certainty. A candidate of the same key from two reads keeps the higher certainty.
func (g *Graph) locationCandidates(ctx context.Context, in *LocationInput) map[int64][]LocationCandidate {
	return g.locationCandidatesForFocus(ctx, in, nil)
}

func (g *Graph) locationCandidatesForFocus(ctx context.Context, in *LocationInput, focus *[]LocationCandidate) map[int64][]LocationCandidate {
	in.sourceFailed = false
	out := map[int64][]LocationCandidate{}
	seen := map[string]int{}
	for _, s := range locationSources {
		if s.Source != "" && !g.SourceOn(ctx, s.Source) {
			continue
		}
		cs, err := s.Candidates(ctx, g, in)
		if err != nil {
			in.sourceFailed = true
		}
		for _, c := range cs {
			if in.Persons[c.PersonID] == nil || c.Precision == "" {
				continue
			}
			c.Certainty = clamp01(c.Certainty)
			if c.Key == "" {
				c.Key = candidateKey(c.Kind, c.Precision, c.Place)
			}
			if focus != nil {
				*focus = append(*focus, c)
			}
			k := fmt.Sprint(c.PersonID) + "\x00" + c.Key
			if i, ok := seen[k]; ok {
				list := out[c.PersonID]
				if c.Certainty > list[i].Certainty {
					list[i] = c
				}
				continue
			}
			seen[k] = len(out[c.PersonID])
			out[c.PersonID] = append(out[c.PersonID], c)
		}
	}
	for _, list := range out {
		sort.SliceStable(list, func(i, j int) bool { return list[i].Certainty > list[j].Certainty })
	}
	return out
}

// The located_in claims of extractors, as candidates.
func init() {
	RegisterLocationSource(LocationSource{Kind: LocClaim, Candidates: func(ctx context.Context, g *Graph, in *LocationInput) ([]LocationCandidate, error) {
		claims, err := g.activeClaims(ctx, []string{PredLocatedIn}, in.claimAnchors())
		if err != nil {
			return nil, err
		}
		var out []LocationCandidate
		for _, c := range claims {
			p := in.PersonOf(c.subject)
			if p == nil || len(c.sources) == 0 || !g.SourceOn(ctx, c.sources[0]) {
				continue
			}
			place := LocationPlace{Label: c.str("label"), City: c.str("city"), Region: c.str("region"), Country: c.str("country"),
				Address: c.str("address")}
			place.Lat, _ = c.value["lat"].(float64)
			place.Lon, _ = c.value["lon"].(float64)
			precision := c.str("precision")
			if place.Lat == 0 && place.Lon == 0 {
				// No point: place the text.
				text := place.Label
				if place.City != "" {
					text = strings.Join([]string{place.City, place.Region, place.Country}, ", ")
				}
				pl, prec, ok := PlaceOfText(text)
				if !ok {
					continue
				}
				pl.Address = place.Address
				place = pl
				if precision == "" || precision == PrecisionExact || precisionRank(prec) > precisionRank(precision) {
					precision = prec
				}
			}
			if precision == "" {
				precision = PrecisionCity
			}
			ev := c.str("evidence")
			if ev == "" {
				ev = sourceName(c.sources[0])
			}
			out = append(out, LocationCandidate{PersonID: p.ID, Anchor: c.subject, Source: c.sources[0], Kind: LocClaim + "." + c.sources[0],
				Place: place, Precision: precision, Certainty: c.confidence, Evidence: ev, TS: c.observed})
		}
		return out, nil
	}})
}

// precisionRank orders precisions, finest 0.
func precisionRank(p string) int {
	switch p {
	case PrecisionExact:
		return 0
	case PrecisionCity:
		return 1
	case PrecisionRegion:
		return 2
	}
	return 3
}
