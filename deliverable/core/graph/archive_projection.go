package graph

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"

	"most/core/store"
)

const archiveEvidence = "Imported Mux archive"

type archiveNamespace struct {
	archive, origin string
}

type archiveIdentity struct {
	namespace archiveNamespace
	id        int64
}

type archiveGraphRow struct {
	rowID   int64
	profile string
	archiveNamespace
	kind string
	data string
}

type archiveProjection struct {
	people    map[int64]*Person
	profiles  map[int64][]string
	links     map[pair]bool
	locations map[int64]*PersonLocation
}

func (g *Graph) archiveProjection(ctx context.Context, profileID string, hidden map[string]bool, excluded map[int64]bool) (*archiveProjection, error) {
	if profileID == "" {
		profileID = store.GlobalProfile
	}
	rows, err := g.main.QueryContext(ctx, `
		SELECT r.id,a.profile_id,r.archive_id,r.origin,r.record_type,r.data
		FROM most_current_archive_graph r JOIN most_current_archive a ON a.id=r.archive_id
		WHERE (? OR a.profile_id=?)
		AND (a.profile_id=? OR EXISTS(SELECT 1 FROM most_profile p WHERE p.id=a.profile_id))
		AND (r.record_type='graph_entities'
			OR r.record_type='graph_claims' AND json_extract(r.data,'$.predicate') IN
				('friend','family','knows','connection','relationship','located_in','lives_in','lives_at')
			OR r.record_type='graph_edits' AND json_extract(r.data,'$.kind') IN (?,?))
		ORDER BY a.imported_ts,r.id`, profileID == store.EverythingProfile, profileID, store.GlobalProfile, manualConnectionOpKind, OpLocation)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var entities, facts []archiveGraphRow
	for rows.Next() {
		var row archiveGraphRow
		if err := rows.Scan(&row.rowID, &row.profile, &row.archive, &row.origin, &row.kind, &row.data); err != nil {
			return nil, err
		}
		if row.kind == "graph_entities" {
			entities = append(entities, row)
		} else {
			facts = append(facts, row)
		}
	}
	if err := rows.Err(); err != nil || len(entities)+len(facts) == 0 {
		return nil, err
	}
	ps, err := g.loadPeople(ctx, nil, nil)
	if err != nil {
		return nil, err
	}
	scope, err := store.New(g.main).GraphKnownPeople(ctx, profileID, g.SourceOn(ctx, SourceGitHub))
	if err != nil {
		return nil, err
	}
	out := &archiveProjection{people: map[int64]*Person{}, profiles: map[int64][]string{}, links: map[pair]bool{}, locations: map[int64]*PersonLocation{}}
	byID := map[archiveIdentity]*Person{}
	byAnchor := map[archiveNamespace]map[string]*Person{}
	detached := map[[2]string]*Person{}
	for _, row := range entities {
		var entity struct {
			ID          int64  `json:"id"`
			Kind        string `json:"kind"`
			Key         string `json:"key"`
			Label       string `json:"label"`
			DisplayName string `json:"display_name"`
		}
		if json.Unmarshal([]byte(row.data), &entity) != nil || entity.ID <= 0 || entity.Kind != EntityIdentity {
			continue
		}
		anchor := strings.TrimSpace(entity.Key)
		network, native, exact := strings.Cut(anchor, "/")
		exact = exact && network != "" && native != ""
		if !exact {
			anchor = ""
		}
		p := ps.byAnchor[anchor]
		if hidden[anchor] || p != nil && (p.self || p.hidden(hidden) || excluded[p.ID]) {
			continue
		}
		if p == nil || !scope[p.ID] {
			name := strings.TrimSpace(entity.DisplayName)
			if name == "" {
				name = strings.TrimSpace(entity.Label)
			}
			key := [2]string{row.profile, anchor}
			p = detached[key]
			if anchor == "" || p == nil {
				if name == "" {
					continue
				}
				p = &Person{ID: -2 * row.rowID, Name: name, Archived: true, tier: "directory"}
				// An archived anchor can drive the display badge, but is never written to Store.
				if anchor != "" {
					p.anchors = []string{anchor}
					detached[key] = p
				}
			}
		}
		byID[archiveIdentity{row.archiveNamespace, entity.ID}] = p
		if anchor != "" {
			if byAnchor[row.archiveNamespace] == nil {
				byAnchor[row.archiveNamespace] = map[string]*Person{}
			}
			byAnchor[row.archiveNamespace][anchor] = p
		}
		out.people[p.ID] = p
		if !slices.Contains(out.profiles[p.ID], row.profile) {
			out.profiles[p.ID] = append(out.profiles[p.ID], row.profile)
		}
	}
	if err := out.readFacts(facts, byID, byAnchor, func(row archiveGraphRow, anchor string) (*Person, error) {
		if hidden[anchor] {
			return nil, nil
		}
		if p := ps.byAnchor[anchor]; p != nil {
			if p.self || p.hidden(hidden) || excluded[p.ID] {
				return nil, nil
			}
			if scope[p.ID] {
				return p, nil
			}
		}
		if p := detached[[2]string{row.profile, anchor}]; p != nil {
			return p, nil
		}
		// Current archive contacts use the root archive's identity namespace. Carried
		// Graph edits cannot borrow a same-key contact from the outer archive.
		if row.origin != "" {
			return nil, nil
		}
		network, native, exact := strings.Cut(anchor, "/")
		if !exact || network == "" || native == "" {
			return nil, nil
		}
		var id int64
		var name string
		err := g.main.QueryRowContext(ctx, `
			SELECT min(c.id),min(c.name) FROM most_current_archive_identity i
			JOIN most_current_archive_contact c ON c.archive_id=i.archive_id AND c.id=i.contact_id
			WHERE i.archive_id=? AND i.network=? AND i.native_id=? AND c.name<>''
			HAVING count(DISTINCT c.id)=1`, row.archive, network, native).Scan(&id, &name)
		if err == sql.ErrNoRows {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return &Person{ID: -2*id - 1, Name: name, Archived: true, tier: "directory", anchors: []string{anchor}}, nil
	}); err != nil {
		return nil, err
	}
	return out, nil
}

func (p *archiveProjection) readFacts(rows []archiveGraphRow, byID map[archiveIdentity]*Person, byAnchor map[archiveNamespace]map[string]*Person,
	fallback func(archiveGraphRow, string) (*Person, error)) error {
	type editKey struct {
		archiveNamespace
		id int64
	}
	type relationship struct{ a, b *Person }
	manual := map[editKey]relationship{}
	type locationKey struct {
		archiveNamespace
		person int64
	}
	type savedLocation struct {
		order int
		loc   *PersonLocation
	}
	choices := map[locationKey]savedLocation{}
	for order, row := range rows {
		var fact struct {
			ID         int64           `json:"id"`
			Subject    int64           `json:"subject"`
			Object     int64           `json:"object"`
			Predicate  string          `json:"predicate"`
			Status     string          `json:"status"`
			ValidTo    *int64          `json:"valid_to"`
			Confidence float64         `json:"confidence"`
			Kind       string          `json:"kind"`
			Value      json.RawMessage `json:"value"`
			Args       json.RawMessage `json:"args"`
		}
		if json.Unmarshal([]byte(row.data), &fact) != nil {
			continue
		}
		if row.kind == "graph_claims" {
			a := byID[archiveIdentity{row.archiveNamespace, fact.Subject}]
			if fact.Status != StatusActive || fact.ValidTo != nil || a == nil {
				continue
			}
			switch fact.Predicate {
			case "friend", "family", "knows", "connection", "relationship":
				b := byID[archiveIdentity{row.archiveNamespace, fact.Object}]
				if b != nil && a.ID != b.ID {
					p.links[pairOf(a.ID, b.ID)] = true
				}
			case PredLocatedIn, PredLivesAt, PredLivesIn:
				var place archivePlace
				if decodeArchiveValue(fact.Value, &place) {
					if loc := place.location(a.ID, false, fact.Confidence); loc != nil {
						p.locations[a.ID] = loc
					}
				}
			}
			continue
		}
		resolve := func(anchors []string) (*Person, error) {
			var first *Person
			for _, anchor := range anchors {
				byKey := byAnchor[row.archiveNamespace]
				if byKey == nil {
					byKey = map[string]*Person{}
					byAnchor[row.archiveNamespace] = byKey
				}
				person, checked := byKey[anchor]
				if !checked {
					var err error
					person, err = fallback(row, anchor)
					if err != nil {
						return nil, err
					}
					byKey[anchor] = person
				}
				if person == nil || first != nil && first.ID != person.ID {
					return nil, nil
				}
				first = person
			}
			return first, nil
		}
		project := func(person *Person) {
			p.people[person.ID] = person
			if !slices.Contains(p.profiles[person.ID], row.profile) {
				p.profiles[person.ID] = append(p.profiles[person.ID], row.profile)
			}
		}
		switch fact.Kind {
		case manualConnectionOpKind:
			var op manualConnectionOp
			if !decodeArchiveValue(fact.Args, &op) {
				continue
			}
			id := op.ID
			if id == 0 {
				id = fact.ID
			}
			key := editKey{row.archiveNamespace, id}
			if op.Removed {
				delete(manual, key)
				continue
			}
			a, err := resolve(op.A)
			if err != nil {
				return err
			}
			b, err := resolve(op.B)
			if err != nil {
				return err
			}
			if a != nil && b != nil && a.ID != b.ID {
				manual[key] = relationship{a, b}
				project(a)
				project(b)
			}
		case OpLocation:
			var op locationChoice
			if !decodeArchiveValue(fact.Args, &op) {
				continue
			}
			a, err := resolve(op.Identities)
			if err != nil {
				return err
			}
			if a != nil {
				place := archivePlace{Label: op.Place.Label, City: op.Place.City, Region: op.Place.Region,
					Country: op.Place.Country, Precision: op.Precision, Lat: &op.Place.Lat, Lon: &op.Place.Lon}
				key := locationKey{row.archiveNamespace, a.ID}
				delete(choices, key)
				if op.Key != "" {
					if loc := place.location(a.ID, true, 1); loc != nil {
						choices[key] = savedLocation{order, loc}
						project(a)
					}
				}
			}
		}
	}
	for _, e := range manual {
		p.links[pairOf(e.a.ID, e.b.ID)] = true
	}
	// The latest retained choice wins even when more than one snapshot matched a live person.
	chosen := map[int64]savedLocation{}
	for key, loc := range choices {
		prior, found := chosen[key.person]
		if loc.loc != nil && (!found || loc.order > prior.order) {
			chosen[key.person] = loc
		}
	}
	for id, loc := range chosen {
		p.locations[id] = loc.loc
	}
	return nil
}

func decodeArchiveValue(raw json.RawMessage, target any) bool {
	if len(raw) > 0 && raw[0] == '"' {
		var value string
		if json.Unmarshal(raw, &value) != nil {
			return false
		}
		raw = json.RawMessage(value)
	}
	return json.Unmarshal(raw, target) == nil
}

type archivePlace struct {
	Label     string   `json:"label"`
	City      string   `json:"city"`
	Region    string   `json:"region"`
	Country   string   `json:"country"`
	Formatted string   `json:"formatted"`
	Precision string   `json:"precision"`
	Lat       *float64 `json:"lat"`
	Lon       *float64 `json:"lon"`
}

func (a archivePlace) location(personID int64, chosen bool, certainty float64) *PersonLocation {
	precision := a.Precision
	if precision == "" {
		precision = PrecisionCity
	}
	place := LocationPlace{Label: a.Label, City: a.City, Region: a.Region, Country: a.Country}
	if precision == PrecisionExact || a.Lat == nil || a.Lon == nil || !validMapPoint(*a.Lat, *a.Lon) {
		text := strings.Trim(strings.Join([]string{a.City, a.Region, a.Country}, ", "), ", ")
		if text == "" {
			text = a.Label
		}
		if text == "" {
			text = a.Formatted
		}
		var ok bool
		place, precision, ok = PlaceOfText(text)
		if !ok {
			return nil
		}
	} else {
		place.Lat, place.Lon = *a.Lat, *a.Lon
	}
	if place.Label == "" {
		place.Label = strings.Join(slices.DeleteFunc([]string{place.City, place.Region, place.Country}, func(s string) bool { return s == "" }), ", ")
	}
	if place.Label == "" || !validMapPoint(place.Lat, place.Lon) {
		return nil
	}
	tier := TierLikely
	if chosen {
		tier = TierCertain
	}
	return &PersonLocation{PersonID: personID, Place: place, Precision: precision, Certainty: clamp01(certainty),
		Tier: tier, Kind: LocClaim, Source: "mux_archive", Evidence: archiveEvidence, Chosen: chosen}
}

func withArchiveNetwork(n *network, archive *archiveProjection) *network {
	if archive == nil || len(archive.people) == 0 {
		return n
	}
	out := *n
	out.persons = maps.Clone(n.persons)
	out.edges = maps.Clone(n.edges)
	out.adj = maps.Clone(n.adj)
	for id, p := range archive.people {
		if out.persons[id] == nil {
			out.persons[id] = p
		}
	}
	for k := range archive.links {
		if out.edges[k] != nil {
			continue
		}
		e := &edge{a: k.a, b: k.b, kinds: map[string]*EdgeKind{}, archived: true}
		e.add("mux_archive", 1, 1, archiveEvidence)
		out.edges[k] = e
		out.adj[k.a] = append(slices.Clone(out.adj[k.a]), e)
		out.adj[k.b] = append(slices.Clone(out.adj[k.b]), e)
	}
	return &out
}

func (g *Graph) FocusArchiveMapPerson(ctx context.Context, id int64, profileID string) (*Person, []PersonMapPlace, error) {
	people, err := g.MapPeopleInProfile(ctx, profileID)
	if err != nil {
		return nil, nil, err
	}
	p, ok := people[strconv.FormatInt(id, 10)]
	if !ok || len(p.Why) == 0 || p.Why[0].Source != "mux_archive" {
		return nil, []PersonMapPlace{}, nil
	}
	return &p.Person, []PersonMapPlace{{ID: "mux_archive", Label: p.City, City: p.City, Country: p.Country,
		Lat: p.Lat, Lon: p.Lon, Precision: p.Precision, Tier: p.Tier, Source: "mux_archive", Evidence: archiveEvidence,
		Primary: true, Approximate: true}}, nil
}
