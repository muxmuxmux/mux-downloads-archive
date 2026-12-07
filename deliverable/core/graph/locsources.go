package graph

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/nyaruka/phonenumbers"

	"most/core/graph/geo"
)

// The location sources (graph.md "Where people live"): each gives candidates for where people live.

// Location source IDs of the sources that exist only to place people.
const (
	SourcePhonePlaces   = "location.phones"
	SourceSharedPlaces  = "location.shared"
	SourceProfilePlaces = "location.profiles"
)

// Certainties (graph.md "Where people live", the candidates table).
const (
	certCard          = 0.95
	certPhotoHome     = 0.6
	certPhotoArea     = 0.2
	certPhotoAreaStep = 0.05
	certPhotoAreaMax  = 0.45
	certText          = 0.6
	certProfileCity   = 0.6
	certProfileCoarse = 0.5
	certPhoneCity     = 0.3
	certPhoneRegion   = 0.35
	certPhoneCountry  = 0.4
	certShared        = 0.25
	certSharedDays    = 0.4
	certEvent         = 0.15
	certEventStep     = 0.1
	certEventMax      = 0.45
	sharedYears       = 2
	sharedKm          = 50
)

func init() {
	Sources = append(Sources,
		Source{ID: SourcePhonePlaces, Name: "Places from phone numbers", Group: "Location",
			Reads: "The phone numbers mux already holds for your people: their country code and, for North American numbers, the area code and prefix, looked up in libphonenumber's offline data on this device.",
			Gives: "Guesses of the country, region or city people live in, on the Map and their profile.",
			Class: "green", Handling: "ingest", Hosts: []string{}, Needs: "Nothing", DefaultOn: true},
		Source{ID: SourceSharedPlaces, Name: "Shared locations", Group: "Location",
			Reads: "The live and static locations people sent you in chats in the last 2 years.",
			Gives: "The cities people are often in, as a hint of where they live.",
			Class: "green", Handling: "ingest", Hosts: []string{}, Needs: "Nothing", DefaultOn: true},
		Source{ID: SourceProfilePlaces, Name: "Places on profiles", Group: "Location",
			Reads: "The location a LinkedIn identity carries, when a connector or import holds one.",
			Gives: "Cities people live in, on the Map and their profile.",
			Class: "green", Handling: "ingest", Hosts: []string{}, Needs: "Nothing", DefaultOn: true},
	)
	RegisterLocationSource(LocationSource{Kind: LocCard, Source: SourceContacts, Candidates: cardCandidates})
	RegisterLocationSource(LocationSource{Kind: LocText, Candidates: textCandidates})
	RegisterLocationSource(LocationSource{Kind: LocPhotoHome, Source: SourceGPhotos, Candidates: photoCandidates})
	RegisterLocationSource(LocationSource{Kind: LocGitHub, Source: SourceGitHub, Candidates: githubCandidates})
	RegisterLocationSource(LocationSource{Kind: LocProfile, Source: SourceProfilePlaces, Candidates: profileCandidates})
	RegisterLocationSource(LocationSource{Kind: LocPhoneArea, Source: SourcePhonePlaces, Candidates: phoneCandidates})
	RegisterLocationSource(LocationSource{Kind: LocShared, Source: SourceSharedPlaces, Candidates: sharedCandidates})
	RegisterLocationSource(LocationSource{Kind: LocCalendar, Source: SourceCalendar, Candidates: calendarCandidates})
}

// placeOfCardClaim places a card address: its city in the gazetteer, else its region or country.
func placeOfCardClaim(c *claim) (LocationPlace, string, bool) {
	if p, ok := geoOfClaim(c); ok {
		return cityPlace(p), PrecisionCity, true
	}
	if r := c.str("region"); r != "" {
		if p, ok := geo.Region(r, c.str("country")); ok {
			return regionPlace(p), PrecisionRegion, true
		}
	}
	co := c.str("country")
	if co == "" {
		// A formatted-only address in a town the gazetteer does not know still names its country.
		if f := c.str("formatted"); f != "" {
			_, co, _ = geo.LocateIn(f, "")
		}
	}
	if co != "" {
		if p, ok := geo.Country(co); ok {
			return countryPlace(p), PrecisionCountry, true
		}
	}
	return LocationPlace{}, "", false
}

// cardCandidates: contact card addresses, exact where the geocoder found them.
func cardCandidates(ctx context.Context, g *Graph, in *LocationInput) ([]LocationCandidate, error) {
	claims, err := g.activeClaims(ctx, []string{PredLivesAt}, in.claimAnchors())
	if err != nil {
		return nil, err
	}
	describeEvidence(claims, in.people)
	var keys []string
	if in.scope != nil {
		keys = []string{}
		for _, c := range claims {
			if address := geocodeQuery(c); address != "" {
				keys = append(keys, AddressKey(address))
			}
		}
	}
	exact := g.geocodedPoints(ctx, keys...)
	today := g.now().In(g.loc())
	var out []LocationCandidate
	for _, c := range claims {
		p := in.PersonOf(c.subject)
		if p == nil {
			continue
		}
		place, precision, ok := placeOfCardClaim(c)
		if !ok {
			continue
		}
		place.Address = claimText(c, today)
		q := geocodeQuery(c)
		place.localityOnly = q == ""
		if !place.localityOnly {
			if pt := exact[AddressKey(q)]; pt != nil {
				place.ExactLat, place.ExactLon, precision = pt.lat, pt.lon, PrecisionExact
			}
		}
		ev := "Phone contact card"
		if len(c.evidence) > 0 {
			ev = c.evidence[0].Label
		}
		out = append(out, LocationCandidate{PersonID: p.ID, Anchor: c.subject, Source: SourceContacts, Kind: LocCard,
			Place: place, Precision: precision, Certainty: certCard, Evidence: ev, TS: c.observed})
	}
	return out, nil
}

// textCandidates: moves people wrote about (lives_in), while the source that read them is on.
func textCandidates(ctx context.Context, g *Graph, in *LocationInput) ([]LocationCandidate, error) {
	claims, err := g.activeClaims(ctx, []string{PredLivesIn}, in.claimAnchors())
	if err != nil {
		return nil, err
	}
	var out []LocationCandidate
	for _, c := range claims {
		p := in.PersonOf(c.subject)
		if p == nil || len(c.sources) == 0 || !g.SourceOn(ctx, c.sources[0]) {
			continue
		}
		pl, ok := geo.City(c.str("city"), c.str("country"))
		if !ok {
			continue
		}
		out = append(out, LocationCandidate{PersonID: p.ID, Anchor: c.subject, Source: c.sources[0], Kind: LocText,
			Place: cityPlace(pl), Precision: PrecisionCity, Certainty: max(certText, min(c.confidence, 1)),
			Evidence: "Wrote that they moved to " + pl.Name + ", " + sourceName(c.sources[0]), TS: c.observed})
	}
	return out, nil
}

// photoCandidates: the photo home (accepted or inferred) and the city most seen in.
func photoCandidates(ctx context.Context, g *Graph, in *LocationInput) ([]LocationCandidate, error) {
	var out []LocationCandidate
	for _, p := range in.Persons {
		if !p.fromPhotos() {
			continue
		}
		facts, places, err := g.photoFactsAndArea(ctx, p)
		if err != nil {
			in.sourceFailed = true
			continue
		}
		if places == nil {
			continue
		}
		for _, f := range facts {
			if f.Predicate != "photo_home" && f.Predicate != PredLivesIn {
				continue
			}
			pl, ok := places.city(f.Text)
			if !ok {
				continue
			}
			kind, cert := LocPhotoHome, certPhotoHome
			if f.Predicate == PredLivesIn {
				kind, cert = LocPhotoAccepted, 1
			}
			ev := ""
			if len(f.Sources) > 0 {
				ev = strings.TrimPrefix(f.Sources[0].Label, "Inferred: ")
				if ev != "" {
					ev = strings.ToUpper(ev[:1]) + ev[1:]
				}
			}
			place := cityPlace(pl)
			place.photoCity = f.Text
			out = append(out, LocationCandidate{PersonID: p.ID, Source: SourceGPhotos, Kind: kind, Place: place,
				Precision: PrecisionCity, Certainty: cert, Evidence: ev})
			break
		}
		area := places.area
		if area == nil || area.days == 0 {
			continue
		}
		pl, ok := places.city(area.city)
		if !ok {
			continue
		}
		days := "1 day"
		if area.days > 1 {
			days = fmt.Sprintf("%d days", area.days)
		}
		months := "1 month"
		if area.months > 1 {
			months = fmt.Sprintf("%d months", area.months)
		}
		place := cityPlace(pl)
		place.photoCity = area.city
		out = append(out, LocationCandidate{PersonID: p.ID, Source: SourceGPhotos, Kind: LocPhotoArea, Place: place,
			Precision: PrecisionCity, Certainty: min(certPhotoAreaMax, certPhotoArea+certPhotoAreaStep*float64(area.months-1)),
			Evidence: fmt.Sprintf("Most photos with you are in %s: %s across %s", pl.Name, days, months)})
	}
	return out, nil
}

// profileCandidate places a profile's location text.
func profileCandidate(p *Person, anchor, source, kind, text, evidence string) (LocationCandidate, bool) {
	place, precision, ok := PlaceOfText(text)
	if !ok {
		return LocationCandidate{}, false
	}
	cert := certProfileCity
	if precision != PrecisionCity {
		cert = certProfileCoarse
	}
	return LocationCandidate{PersonID: p.ID, Anchor: anchor, Source: source, Kind: kind, Place: place, Precision: precision,
		Certainty: cert, Evidence: fmt.Sprintf("%s: “%s”", evidence, strings.TrimSpace(text))}, true
}

// githubCandidates: the location on GitHub profiles.
func githubCandidates(ctx context.Context, g *Graph, in *LocationInput) ([]LocationCandidate, error) {
	where, args := in.scopedIdentitySQL()
	rows, err := g.main.QueryContext(ctx, `SELECT native_id, json_extract(extra, '$.github.location') FROM most_identity
		WHERE network = 'github' AND COALESCE(json_extract(extra, '$.github.location'), '') <> ''`+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LocationCandidate
	for rows.Next() {
		var native, loc string
		if rows.Scan(&native, &loc) != nil {
			continue
		}
		anchor := "github/" + native
		if p := in.PersonOf(anchor); p != nil {
			if c, ok := profileCandidate(p, anchor, SourceGitHub, LocGitHub, loc, "From their GitHub profile"); ok {
				out = append(out, c)
			}
		}
	}
	return out, rows.Err()
}

// profileCandidates: a location other identities carry (LinkedIn, X), when a connector or import keeps
// one: in the identity's extras, or as the profile.location fact a connector reported for it.
func profileCandidates(ctx context.Context, g *Graph, in *LocationInput) ([]LocationCandidate, error) {
	where, args := in.scopedIdentitySQL()
	rows, err := g.main.QueryContext(ctx, `SELECT DISTINCT network, native_id, loc FROM (
		SELECT id, network, native_id, json_extract(extra, '$.location') AS loc FROM most_identity
			WHERE json_valid(extra) AND COALESCE(json_extract(extra, '$.location'), '') <> ''
		UNION ALL
		SELECT i.id, i.network, i.native_id, f.value FROM most_identity i
			JOIN most_provider_record r ON r.identity_id = i.id AND r.kind = 'identity'
			JOIN most_provider_fact f ON f.stream_id = r.stream_id AND f.native_key = r.native_key
			WHERE f.predicate = 'profile.location' AND f.value <> '')
		WHERE network <> 'github'`+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LocationCandidate
	for rows.Next() {
		var network, native string
		var loc any
		if rows.Scan(&network, &native, &loc) != nil {
			continue
		}
		text, _ := loc.(string)
		anchor := network + "/" + native
		if p := in.PersonOf(anchor); p != nil && text != "" {
			name := networkLabel[network]
			if name == "" {
				name = strings.ToUpper(network[:1]) + network[1:]
			}
			if c, ok := profileCandidate(p, anchor, SourceProfilePlaces, LocProfile, text, "From their "+name+" profile"); ok {
				out = append(out, c)
			}
		}
	}
	return out, rows.Err()
}

// phoneGuess starts the evidence of every place guessed from a phone number (graph.md "Where
// people live"), so a map card or Lives in row says plainly where the guess came from.
const phoneGuess = "Guessed from phone number: "

// nonGeographic are phone number types that say nothing about where someone lives.
var nonGeographic = map[phonenumbers.PhoneNumberType]bool{phonenumbers.TOLL_FREE: true, phonenumbers.PREMIUM_RATE: true,
	phonenumbers.SHARED_COST: true, phonenumbers.VOIP: true, phonenumbers.PERSONAL_NUMBER: true, phonenumbers.UAN: true,
	phonenumbers.VOICEMAIL: true, phonenumbers.PAGER: true}

// PhonePlaces are the places a phone number (E.164) suggests: its country, and the city or region
// of its prefix when libphonenumber's offline data names one (graph.md "Where people live").
func PhonePlaces(number string) []LocationCandidate {
	n, err := phonenumbers.Parse(number, "")
	if err != nil || !phonenumbers.IsValidNumber(n) {
		return nil
	}
	if nonGeographic[phonenumbers.GetNumberType(n)] {
		return nil
	}
	cc := phonenumbers.GetRegionCodeForNumber(n)
	country, ok := geo.Country(cc)
	if !ok {
		return nil
	}
	nanp := n.GetCountryCode() == 1
	nsn := phonenumbers.GetNationalSignificantNumber(n)
	area := ""
	if nanp && len(nsn) >= 3 {
		area = nsn[:3]
	}
	countryEv := fmt.Sprintf(phoneGuess+"country code +%d", n.GetCountryCode())
	if area != "" {
		countryEv = phoneGuess + "area code " + area + ", in " + country.Name
	}
	out := []LocationCandidate{{Source: SourcePhonePlaces, Kind: LocPhoneCountry, Place: countryPlace(country),
		Precision: PrecisionCountry, Certainty: certPhoneCountry, Evidence: countryEv}}
	text, _ := phonenumbers.GetGeocodingForNumber(n, "en")
	text = strings.TrimSpace(text)
	if text == "" || geo.CountryCode(text) == cc {
		return out
	}
	ev := phoneGuess + "prefix in " + text
	if area != "" {
		ev = phoneGuess + "area code " + area
	}
	city, region, _ := strings.Cut(text, ", ")
	if region != "" {
		// "Ottawa, ON": the city, in that state or province.
		if full := geo.RegionAbbrev(region, cc); full != "" {
			region = full
		}
		if p, ok := geo.City(city, cc); ok && (geo.Fold(p.Region) == geo.Fold(region) || !nanp) {
			return append(out, LocationCandidate{Source: SourcePhonePlaces, Kind: LocPhoneArea, Place: cityPlace(p),
				Precision: PrecisionCity, Certainty: certPhoneCity, Evidence: ev})
		}
		if p, ok := geo.Region(region, cc); ok {
			return append(out, LocationCandidate{Source: SourcePhonePlaces, Kind: LocPhoneArea, Place: regionPlace(p),
				Precision: PrecisionRegion, Certainty: certPhoneRegion, Evidence: ev})
		}
		return out
	}
	if p, ok := geo.Region(text, cc); ok {
		return append(out, LocationCandidate{Source: SourcePhonePlaces, Kind: LocPhoneArea, Place: regionPlace(p),
			Precision: PrecisionRegion, Certainty: certPhoneRegion, Evidence: ev})
	}
	if p, ok := geo.City(text, cc); ok {
		return append(out, LocationCandidate{Source: SourcePhonePlaces, Kind: LocPhoneArea, Place: cityPlace(p),
			Precision: PrecisionCity, Certainty: certPhoneCity, Evidence: ev})
	}
	return out
}

// phoneCandidates: every placed person's phone numbers.
func phoneCandidates(ctx context.Context, g *Graph, in *LocationInput) ([]LocationCandidate, error) {
	where, args := in.scopedPeople("pi.person_id", nil)
	rows, err := g.main.QueryContext(ctx, `SELECT DISTINCT pi.person_id, k.value FROM most_identity_key k
		JOIN most_person_identity pi ON pi.identity_id = k.identity_id WHERE k.type = 'phone'`+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LocationCandidate
	for rows.Next() {
		var pid int64
		var number string
		if rows.Scan(&pid, &number) != nil || in.Persons[pid] == nil {
			continue
		}
		for _, c := range PhonePlaces(number) {
			c.PersonID = pid
			out = append(out, c)
		}
	}
	return out, rows.Err()
}

// geoURI reads "geo:48.14,17.10;u=35" into a point.
func geoURI(s string) (float64, float64, bool) {
	s, ok := strings.CutPrefix(strings.TrimSpace(s), "geo:")
	if !ok {
		return 0, 0, false
	}
	s, _, _ = strings.Cut(s, ";")
	a, b, ok := strings.Cut(s, ",")
	if !ok {
		return 0, 0, false
	}
	b, _, _ = strings.Cut(b, ",")
	lat, err1 := strconv.ParseFloat(a, 64)
	lon, err2 := strconv.ParseFloat(b, 64)
	if err1 != nil || err2 != nil || math.Abs(lat) > 90 || math.Abs(lon) > 180 || (lat == 0 && lon == 0) {
		return 0, 0, false
	}
	return lat, lon, true
}

// sharedCandidates: live and static locations people sent, by city.
func sharedCandidates(ctx context.Context, g *Graph, in *LocationInput) ([]LocationCandidate, error) {
	since := g.now().AddDate(-sharedYears, 0, 0).UnixMilli()
	where, args := in.scopedPeople("pi.person_id", []any{since})
	rows, err := g.main.QueryContext(ctx, `SELECT pi.person_id, it.ts, it.payload FROM most_item it
		JOIN most_person_identity pi ON pi.identity_id = it.sender_identity_id
		WHERE it.from_me = 0 AND it.ts >= ? AND it.relation_type = '' AND it.payload LIKE '%m.location%'`+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type acc struct {
		place geo.Place
		days  map[string]bool
		last  int64
	}
	by := map[int64]map[int]*acc{}
	loc := g.loc()
	for rows.Next() {
		var pid, ts int64
		var payload string
		if rows.Scan(&pid, &ts, &payload) != nil || in.Persons[pid] == nil {
			continue
		}
		var c struct {
			MsgType string `json:"msgtype"`
			GeoURI  string `json:"geo_uri"`
		}
		if json.Unmarshal([]byte(payload), &c) != nil || c.MsgType != "m.location" {
			continue
		}
		lat, lon, ok := geoURI(c.GeoURI)
		if !ok {
			continue
		}
		pl, ok := geo.Nearest(lat, lon, sharedKm)
		if !ok {
			continue
		}
		if by[pid] == nil {
			by[pid] = map[int]*acc{}
		}
		a := by[pid][pl.ID]
		if a == nil {
			a = &acc{place: pl, days: map[string]bool{}}
			by[pid][pl.ID] = a
		}
		a.days[time.UnixMilli(ts).In(loc).Format("2006-01-02")] = true
		a.last = max(a.last, ts)
	}
	var out []LocationCandidate
	for pid, m := range by {
		for _, a := range m {
			cert, ev := certShared, fmt.Sprintf("Shared a location in %s · %s", a.place.Name, time.UnixMilli(a.last).In(loc).Format("2 Jan 2006"))
			if len(a.days) >= 2 {
				cert, ev = certSharedDays, fmt.Sprintf("Shared locations in %s on %d days", a.place.Name, len(a.days))
			}
			out = append(out, LocationCandidate{PersonID: pid, Source: SourceSharedPlaces, Kind: LocShared, Place: cityPlace(a.place),
				Precision: PrecisionCity, Certainty: cert, Evidence: ev, TS: a.last})
		}
	}
	return out, rows.Err()
}

// calendarCandidates: phone calendar events with a location the person attended with the user.
func calendarCandidates(ctx context.Context, g *Graph, in *LocationInput) ([]LocationCandidate, error) {
	where, args := in.scopedPeople("pi.person_id", nil)
	rows, err := g.main.QueryContext(ctx, `SELECT DISTINCT it.id, it.payload, pi.person_id FROM most_item it
		JOIN most_item_identity ii ON ii.item_id = it.id JOIN most_person_identity pi ON pi.identity_id = ii.identity_id
		WHERE it.kind = 'event' AND it.relation_type = '' AND ii.role IN ('host', 'attendee')
			AND COALESCE(json_extract(it.payload, '$.location'), '') <> ''`+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type acc struct {
		place  LocationPlace
		events map[int64]bool
	}
	by := map[int64]map[string]*acc{}
	placed := map[int64]*LocationPlace{}
	for rows.Next() {
		var item, pid int64
		var payload string
		if rows.Scan(&item, &payload, &pid) != nil || in.Persons[pid] == nil {
			continue
		}
		var e struct {
			Location   string `json:"location"`
			Cancelled  bool   `json:"cancelled"`
			SelfStatus string `json:"self_status"`
		}
		if json.Unmarshal([]byte(payload), &e) != nil || e.Cancelled || e.SelfStatus == "declined" {
			continue
		}
		pl, ok := placed[item]
		if !ok {
			if p, prec, found := PlaceOfText(e.Location); found && prec == PrecisionCity {
				pl = &p
			}
			placed[item] = pl
		}
		if pl == nil {
			continue
		}
		if by[pid] == nil {
			by[pid] = map[string]*acc{}
		}
		k := placeKey(PrecisionCity, *pl)
		a := by[pid][k]
		if a == nil {
			a = &acc{place: *pl, events: map[int64]bool{}}
			by[pid][k] = a
		}
		a.events[item] = true
	}
	var out []LocationCandidate
	for pid, m := range by {
		for _, a := range m {
			n := len(a.events)
			ev := "At an event with you in " + a.place.City
			if n > 1 {
				ev = fmt.Sprintf("At %d events with you in %s", n, a.place.City)
			}
			out = append(out, LocationCandidate{PersonID: pid, Source: SourceCalendar, Kind: LocCalendar, Place: a.place,
				Precision: PrecisionCity, Certainty: min(certEventMax, certEvent+certEventStep*float64(n-1)), Evidence: ev})
		}
	}
	return out, rows.Err()
}
