package graph

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"most/core/graph/geo"
)

// Combining a person's location candidates into one place (graph.md "Where people live").

// OpLocation is the user's choice of a person's place in the location picker.
const OpLocation = "location"

const (
	agreeKm       = 50
	coarserWeight = 0.5
	conflictCost  = 0.5
)

var precisionWeight = map[string]float64{PrecisionExact: 1, PrecisionCity: 0.9, PrecisionRegion: 0.6, PrecisionCountry: 0.4}

// PersonLocation is where a person lives: the chosen place, its certainty and tier, and every
// candidate behind it for the picker.
type PersonLocation struct {
	PersonID  int64         `json:"person_id"`
	Place     LocationPlace `json:"place"`
	Precision string        `json:"precision"`
	Certainty float64       `json:"certainty"`
	Tier      string        `json:"tier"`
	// Key, Kind, Source and Evidence are the winning candidate's.
	Key      string `json:"key"`
	Kind     string `json:"kind"`
	Source   string `json:"source"`
	Evidence string `json:"evidence"`
	// Chosen is set when the place is the user's choice; Automatic is then the combined place
	// without it.
	Chosen    bool            `json:"chosen"`
	Automatic *PersonLocation `json:"automatic,omitempty"`
	// Candidates are the person's candidates, best first, each with its combined certainty.
	Candidates []ScoredCandidate `json:"candidates"`
}

// ScoredCandidate is a candidate with its support from the others and its score.
type ScoredCandidate struct {
	LocationCandidate
	Support float64 `json:"support"`
	Tier    string  `json:"tier"`
	Score   float64 `json:"-"`
}

// locationChoice is a stored choice: the candidate key (or "custom") and the place it had.
type locationChoice struct {
	Identities []string      `json:"identities"`
	Key        string        `json:"key"` // "" for Automatic
	Place      LocationPlace `json:"place"`
	Precision  string        `json:"precision"`
	Evidence   string        `json:"evidence,omitempty"`
}

// placesAgree reports whether the coarser of two places contains the finer.
func placesAgree(a LocationPlace, ap string, b LocationPlace, bp string) bool {
	coarse := ap
	if precisionRank(bp) > precisionRank(ap) {
		coarse = bp
	}
	if a.Country != b.Country {
		return false
	}
	switch coarse {
	case PrecisionCountry:
		return true
	case PrecisionRegion:
		return a.Region != "" && geo.Fold(a.Region) == geo.Fold(b.Region)
	}
	return geo.Distance(a.Lat, a.Lon, b.Lat, b.Lon) <= agreeKm
}

// combineLocation picks a person's place from their candidates. With a card address among them,
// only card addresses can win (graph.md "Never over a real address").
func combineLocation(personID int64, cands []LocationCandidate) *PersonLocation {
	if len(cands) == 0 {
		return nil
	}
	scored := make([]ScoredCandidate, len(cands))
	hasCard := false
	for i, c := range cands {
		hasCard = hasCard || c.Kind == LocCard
		miss, cost := 1-c.Certainty, 1.0
		for j, o := range cands {
			if i == j || o.Source == c.Source {
				// One source's candidates are one piece of evidence: they neither lift nor weaken
				// each other.
				continue
			}
			if placesAgree(c.Place, c.Precision, o.Place, o.Precision) {
				w := 1.0
				if precisionRank(o.Precision) > precisionRank(c.Precision) {
					w = coarserWeight
				}
				miss *= 1 - w*o.Certainty
			} else if precisionRank(o.Precision) >= precisionRank(c.Precision) && o.Certainty >= c.Certainty {
				// Only evidence at least as sure weakens a place: a phone's country code never
				// casts doubt on a card address.
				cost *= 1 - conflictCost*o.Certainty
			}
		}
		support := clamp01((1 - miss) * cost)
		scored[i] = ScoredCandidate{LocationCandidate: c, Support: support, Tier: TierOf(support), Score: support * precisionWeight[c.Precision]}
	}
	sort.SliceStable(scored, func(i, j int) bool {
		a, b := scored[i], scored[j]
		if hasCard && (a.Kind == LocCard) != (b.Kind == LocCard) {
			return a.Kind == LocCard
		}
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		if precisionRank(a.Precision) != precisionRank(b.Precision) {
			return precisionRank(a.Precision) < precisionRank(b.Precision)
		}
		if a.Certainty != b.Certainty {
			return a.Certainty > b.Certainty
		}
		return a.Key < b.Key
	})
	best := scored[0]
	if best.Tier == TierGuess {
		for i, c := range scored[1:] {
			if c.Tier != TierGuess && (!hasCard || c.Kind == LocCard) &&
				precisionRank(c.Precision) > precisionRank(best.Precision) &&
				placesAgree(best.Place, best.Precision, c.Place, c.Precision) {
				best = c
				copy(scored[1:i+2], scored[:i+1])
				scored[0] = best
				break
			}
		}
	}
	return &PersonLocation{PersonID: personID, Place: best.Place, Precision: best.Precision, Certainty: best.Support,
		Tier: best.Tier, Key: best.Key, Kind: best.Kind, Source: best.Source, Evidence: best.Evidence, Candidates: scored}
}

// applyChoice makes the user's stored choice the person's place, keeping the combined one as
// Automatic.
func applyChoice(personID int64, auto *PersonLocation, ch *locationChoice) *PersonLocation {
	if ch == nil || ch.Key == "" {
		return auto
	}
	place, precision, evidence, kind, source := ch.Place, ch.Precision, ch.Evidence, LocUser, "user"
	key := ch.Key
	if auto != nil {
		for _, c := range auto.Candidates {
			if c.Key == ch.Key {
				place, precision, evidence, kind, source = c.Place, c.Precision, c.Evidence, c.Kind, c.Source
			}
		}
	}
	if precision == "" {
		return auto
	}
	// A saved choice is still the user's home, but a street point is allowed only while
	// a current contact-card candidate has that geocode. Its city remains available.
	if precision == PrecisionExact && kind != LocCard {
		precision = coarsePrecision(place)
		place.ExactLat, place.ExactLon = 0, 0
		key = candidateKey(LocUser, precision, place)
	}
	if evidence == "" {
		evidence = "You chose it"
	}
	out := &PersonLocation{PersonID: personID, Place: place, Precision: precision, Certainty: 1, Tier: TierCertain, Key: key,
		Kind: kind, Source: source, Evidence: evidence, Chosen: true, Automatic: auto}
	if auto != nil {
		out.Candidates = auto.Candidates
	}
	return out
}

func coarsePrecision(p LocationPlace) string {
	switch {
	case p.City != "":
		return PrecisionCity
	case p.Region != "":
		return PrecisionRegion
	default:
		return PrecisionCountry
	}
}

// locationChoices replays the location ops: the newest choice per identity.
func (g *Graph) locationChoices(ctx context.Context) (map[string]*locationChoice, error) {
	db, err := g.conn(false)
	if err != nil {
		return map[string]*locationChoice{}, nil
	}
	rows, err := db.QueryContext(ctx, `SELECT args FROM g_user_op WHERE kind = ? ORDER BY op_id`, OpLocation)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]*locationChoice{}
	for rows.Next() {
		var args string
		if err = rows.Scan(&args); err != nil {
			return nil, err
		}
		var ch locationChoice
		if json.Unmarshal([]byte(args), &ch) != nil {
			continue
		}
		for _, a := range ch.Identities {
			c := ch
			out[a] = &c
		}
	}
	return out, rows.Err()
}

// choiceOf is a person's newest choice over their identities.
func choiceOf(p *Person, choices map[string]*locationChoice, order map[*locationChoice]int) *locationChoice {
	var best *locationChoice
	for _, a := range p.anchors {
		if c := choices[a]; c != nil && (best == nil || order[c] > order[best]) {
			best = c
		}
	}
	return best
}

// locations works out where every placed person lives; people with no place are left out.
func (g *Graph) locations(ctx context.Context, hidden map[string]bool) (map[int64]*PersonLocation, *LocationInput, error) {
	in, err := g.placeablePersons(ctx, hidden)
	if err != nil {
		return nil, nil, err
	}
	out, err := g.resolveLocations(ctx, in)
	return out, in, err
}

func (g *Graph) resolveLocations(ctx context.Context, in *LocationInput) (map[int64]*PersonLocation, error) {
	cands := g.locationCandidates(ctx, in)
	choices, err := g.locationChoices(ctx)
	if err != nil {
		return nil, err
	}
	order := g.choiceOrder(ctx, choices)
	out := map[int64]*PersonLocation{}
	for id, p := range in.Persons {
		loc := applyChoice(id, combineLocation(id, cands[id]), choiceOf(p, choices, order))
		if loc != nil {
			out[id] = loc
		}
	}
	return out, nil
}

// choiceOrder ranks choices by their op's position in the log, newest highest.
func (g *Graph) choiceOrder(ctx context.Context, choices map[string]*locationChoice) map[*locationChoice]int {
	order := map[*locationChoice]int{}
	db, err := g.conn(false)
	if err != nil {
		return order
	}
	rows, err := db.QueryContext(ctx, `SELECT op_id, args FROM g_user_op WHERE kind = ? ORDER BY op_id`, OpLocation)
	if err != nil {
		return order
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var args string
		if rows.Scan(&id, &args) != nil {
			continue
		}
		var ch locationChoice
		if json.Unmarshal([]byte(args), &ch) != nil {
			continue
		}
		for _, a := range ch.Identities {
			if c := choices[a]; c != nil {
				order[c] = max(order[c], int(id))
			}
		}
	}
	return order
}

// PersonLocation is where one person lives, with every candidate, for the profile and its picker.
// It is nil (null) for a person Graph does not place or has no place for.
func (g *Graph) PersonLocation(ctx context.Context, personID int64) (*PersonLocation, error) {
	if g.State() != StateOn {
		return nil, nil
	}
	hidden, err := g.hiddenAnchors(ctx)
	if err != nil {
		return nil, err
	}
	all, _, err := g.locations(ctx, hidden)
	if err != nil {
		return nil, err
	}
	return all[personID], nil
}

// LocationPick is the picker's answer: a candidate's key, Automatic, or a custom place by search
// text or by a point picked on the Map.
type LocationPick struct {
	PersonID  int64    `json:"person_id"`
	Automatic bool     `json:"automatic,omitempty"`
	Key       string   `json:"key,omitempty"`
	Query     string   `json:"query,omitempty"`
	Lat       *float64 `json:"lat,omitempty"`
	Lon       *float64 `json:"lon,omitempty"`
}

// SetPersonLocation stores the user's choice of a person's place (graph.md "The user's word wins").
func (g *Graph) SetPersonLocation(ctx context.Context, pick LocationPick) (*PersonLocation, error) {
	ps, err := g.loadPeople(ctx, []int64{pick.PersonID}, nil)
	if err != nil {
		return nil, err
	}
	p := ps.byID[pick.PersonID]
	if p == nil {
		return nil, errUnknown("person", fmt.Sprint(pick.PersonID))
	}
	ch := locationChoice{Identities: p.anchors}
	switch {
	case pick.Automatic:
	case pick.Key != "":
		cur, err := g.PersonLocation(ctx, pick.PersonID)
		if err != nil {
			return nil, err
		}
		var found *ScoredCandidate
		if cur != nil {
			for i := range cur.Candidates {
				if cur.Candidates[i].Key == pick.Key {
					found = &cur.Candidates[i]
				}
			}
		}
		if found == nil {
			return nil, errUnknown("place", pick.Key)
		}
		ch.Key, ch.Place, ch.Precision, ch.Evidence = found.Key, found.Place, found.Precision, found.Evidence
	case pick.Query != "":
		pl, prec, ok := PlaceOfText(pick.Query)
		if !ok {
			return nil, errUnknown("place", pick.Query)
		}
		ch.Key, ch.Place, ch.Precision = "custom:"+placeKey(prec, pl), pl, prec
	case pick.Lat != nil && pick.Lon != nil:
		pl, prec, ok := placeOfPoint(*pick.Lat, *pick.Lon)
		if !ok {
			return nil, errUnknown("place", "")
		}
		ch.Key, ch.Place, ch.Precision = "custom:"+placeKey(prec, pl), pl, prec
	default:
		return nil, errUnknown("place", "")
	}
	if err = g.appendOp(ctx, OpLocation, ch); err != nil {
		return nil, err
	}
	g.gen.Add(1)
	return g.PersonLocation(ctx, pick.PersonID)
}

// placeOfPoint is the nearest gazetteer city to a point (within 50 km), else the country of the
// nearest place within 500 km.
func placeOfPoint(lat, lon float64) (LocationPlace, string, bool) {
	if p, ok := geo.Nearest(lat, lon, agreeKm); ok {
		return cityPlace(p), PrecisionCity, true
	}
	if p, ok := geo.Nearest(lat, lon, 500); ok {
		if c, ok := geo.Country(p.Country); ok {
			return countryPlace(c), PrecisionCountry, true
		}
	}
	return LocationPlace{}, "", false
}

// MapGuessesOn reports whether the Map shows guesses (graph.md "Map"): on until turned off.
func (g *Graph) MapGuessesOn(ctx context.Context) bool {
	db, err := g.conn(true)
	if err != nil {
		return true
	}
	v, _ := metaGet(ctx, db, "map/guesses")
	return v != "off"
}

// SetMapGuessesOn remembers the Map's Guesses button.
func (g *Graph) SetMapGuessesOn(ctx context.Context, on bool) error {
	db, err := g.conn(true)
	if err != nil {
		return err
	}
	v := "off"
	if on {
		v = "on"
	}
	return metaSet(ctx, db, "map/guesses", v)
}
