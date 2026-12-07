package geo

import (
	"strings"
	"sync"
)

// Regions and countries as places (graph.md "Where people live"): a place coarser than a city.

// regionAbbrev are the two-letter postal codes of the US states and Canadian provinces and
// territories, as phone prefix data and addresses write them ("Ottawa, ON").
var regionAbbrev = map[string]map[string]string{
	"US": {"AL": "Alabama", "AK": "Alaska", "AZ": "Arizona", "AR": "Arkansas", "CA": "California", "CO": "Colorado",
		"CT": "Connecticut", "DE": "Delaware", "DC": "District of Columbia", "FL": "Florida", "GA": "Georgia", "HI": "Hawaii",
		"ID": "Idaho", "IL": "Illinois", "IN": "Indiana", "IA": "Iowa", "KS": "Kansas", "KY": "Kentucky", "LA": "Louisiana",
		"ME": "Maine", "MD": "Maryland", "MA": "Massachusetts", "MI": "Michigan", "MN": "Minnesota", "MS": "Mississippi",
		"MO": "Missouri", "MT": "Montana", "NE": "Nebraska", "NV": "Nevada", "NH": "New Hampshire", "NJ": "New Jersey",
		"NM": "New Mexico", "NY": "New York", "NC": "North Carolina", "ND": "North Dakota", "OH": "Ohio", "OK": "Oklahoma",
		"OR": "Oregon", "PA": "Pennsylvania", "RI": "Rhode Island", "SC": "South Carolina", "SD": "South Dakota",
		"TN": "Tennessee", "TX": "Texas", "UT": "Utah", "VT": "Vermont", "VA": "Virginia", "WA": "Washington",
		"WV": "West Virginia", "WI": "Wisconsin", "WY": "Wyoming"},
	"CA": {"AB": "Alberta", "BC": "British Columbia", "MB": "Manitoba", "NB": "New Brunswick", "NL": "Newfoundland and Labrador",
		"NS": "Nova Scotia", "NT": "Northwest Territories", "NU": "Nunavut", "ON": "Ontario", "PE": "Prince Edward Island",
		"QC": "Quebec", "SK": "Saskatchewan", "YT": "Yukon"},
}

// RegionAbbrev expands a US state's or Canadian province's two-letter code ("ON") to its name, ""
// when it is not one. country ("US", "CA") may be "" to try both, the US first.
func RegionAbbrev(code, country string) string {
	code = strings.ToUpper(strings.TrimSpace(code))
	for _, cc := range []string{"US", "CA"} {
		if country != "" && country != cc {
			continue
		}
		if n := regionAbbrev[cc][code]; n != "" {
			return n
		}
	}
	return ""
}

// Region finds a first-level division by name (or a US or Canadian two-letter code) in a country
// when one is given (a name or code); without one, the country with the most people in a region of
// that name wins. The place is the population-weighted centre of the region's places, named after
// the region.
func Region(name, country string) (Place, bool) {
	ensure()
	cc := ""
	if country != "" {
		if cc = CountryCode(country); cc == "" {
			return Place{}, false
		}
	}
	if len(strings.TrimSpace(name)) == 2 {
		if full := RegionAbbrev(name, cc); full != "" {
			name = full
		}
	}
	want := Fold(name)
	if want == "" {
		return Place{}, false
	}
	regionOnce.Do(indexRegions)
	p, ok := regions[regionKey{want, cc}]
	return p, ok
}

type regionKey struct{ name, country string }

var (
	regionOnce sync.Once
	regions    map[regionKey]Place
)

// indexRegions aggregates the bundled cities once in gazetteer order.
func indexRegions() {
	type acc struct {
		lat, lon, pop float64
		region        string
	}
	byRegion := map[regionKey]acc{}
	for _, p := range places {
		name := Fold(p.Region)
		if name == "" {
			continue
		}
		key := regionKey{name, p.Country}
		a := byRegion[key]
		if a.region == "" {
			a.region = p.Region
		}
		w := float64(max(p.Population, 1))
		a.lat += p.Lat * w
		a.lon += p.Lon * w
		a.pop += w
		byRegion[key] = a
	}
	regions = make(map[regionKey]Place, len(byRegion))
	for key, a := range byRegion {
		p := Place{ID: -1, Name: a.region, Lat: a.lat / a.pop, Lon: a.lon / a.pop,
			Country: key.country, Region: a.region, Population: int(a.pop)}
		regions[key] = p
		anyCountry := regionKey{name: key.name}
		best, ok := regions[anyCountry]
		if !ok || p.Population > best.Population || (p.Population == best.Population && p.Country < best.Country) {
			regions[anyCountry] = p
		}
	}
}

// Country is a country as a place: at its most populous gazetteer place, named after the country.
func Country(name string) (Place, bool) {
	code := CountryCode(name)
	if code == "" {
		return Place{}, false
	}
	p, ok := Capital(code)
	if !ok {
		return Place{}, false
	}
	return Place{ID: -1, Name: CountryName(code), Lat: p.Lat, Lon: p.Lon, Country: code}, true
}
