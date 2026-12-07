// Package geo is Graph's on-device gazetteer (graph.md "The gazetteer"): GeoNames cities1000
// (CC-BY 4.0, see deliverable/NOTICE), compacted by deliverable/scripts/build-gazetteer.py into
// cities.tsv.gz. Matching never leaves the device.
package geo

import (
	"bufio"
	"bytes"
	"compress/gzip"
	_ "embed"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

//go:embed cities.tsv.gz
var citiesGz []byte

//go:embed countries.tsv
var countriesTSV string

// Place is one gazetteer place.
type Place struct {
	ID         int     `json:"-"`
	Name       string  `json:"name"`
	Lat        float64 `json:"lat"`
	Lon        float64 `json:"lon"`
	Country    string  `json:"country"` // ISO 3166-1 alpha-2
	Region     string  `json:"region,omitempty"`
	Population int     `json:"population"`
}

var (
	once      sync.Once
	places    []Place
	byName    nameIndex // folded name or alternate name → place indexes
	countries map[string]string
	names     map[string]string // country code → English name
)

var foldPunctuation = strings.NewReplacer("-", " ", ".", " ", "'", "")

// Fold lowercases, drops diacritics and folds spaces, so "  São  Paulo" and "sao paulo" are one.
func Fold(s string) string {
	var b strings.Builder
	for _, r := range norm.NFKD.String(s) {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return strings.Join(strings.Fields(foldPunctuation.Replace(b.String())), " ")
}

func load() {
	names0 := map[string][]int32{}
	countries = map[string]string{}
	names = map[string]string{}
	for _, line := range strings.Split(countriesTSV, "\n") {
		p := strings.Split(line, "\t")
		if len(p) < 3 {
			continue
		}
		countries[Fold(p[0])] = p[0]
		countries[Fold(p[1])] = p[0]
		countries[Fold(p[2])] = p[0]
		names[p[0]] = p[2]
	}
	for alias, code := range map[string]string{"usa": "US", "united states of america": "US", "uk": "GB", "england": "GB",
		"scotland": "GB", "wales": "GB", "great britain": "GB", "slovensko": "SK", "cesko": "CZ", "czechia": "CZ",
		"deutschland": "DE", "osterreich": "AT", "espana": "ES", "italia": "IT", "polska": "PL", "magyarorszag": "HU",
		"nederland": "NL", "schweiz": "CH", "suisse": "CH", "brasil": "BR", "mexico": "MX", "turkiye": "TR",
		"mongolia": "MN", "south korea": "KR", "korea": "KR", "russia": "RU", "uae": "AE"} {
		countries[alias] = code
	}
	zr, err := gzip.NewReader(bytes.NewReader(citiesGz))
	if err != nil {
		return
	}
	seen := map[string]bool{}
	sc := bufio.NewScanner(zr)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		p := strings.Split(sc.Text(), "\t")
		if len(p) < 7 {
			continue
		}
		lat, _ := strconv.ParseFloat(p[1], 64)
		lon, _ := strconv.ParseFloat(p[2], 64)
		pop, _ := strconv.Atoi(p[5])
		i := len(places)
		// Copies, not substrings: a substring would keep the whole line with its alternate names.
		places = append(places, Place{ID: i, Name: strings.Clone(p[0]), Lat: lat, Lon: lon, Country: intern(p[3]),
			Region: intern(p[4]), Population: pop})
		clear(seen)
		for _, n := range append([]string{p[0]}, strings.Split(p[6], "|")...) {
			k := Fold(n)
			if k == "" || seen[k] {
				continue
			}
			seen[k] = true
			names0[k] = append(names0[k], int32(i))
		}
	}
	places = slices.Clip(places)
	byName = newNameIndex(names0)
	grid = map[int32][]int32{}
	for i := range places {
		c := cellOf(places[i].Lat, places[i].Lon)
		grid[c] = append(grid[c], int32(i))
	}
	interned = nil
}

// nameIndex maps folded names to place indexes in a few flat arrays: the sorted names in one
// string, found by binary search. A Go map of the same ~200k names took several times the memory.
type nameIndex struct {
	keys   string
	keyEnd []uint32 // keys[keyEnd[i-1]:keyEnd[i]] is name i
	idEnd  []uint32 // ids[idEnd[i-1]:idEnd[i]] are name i's places
	ids    []int32
}

func newNameIndex(m map[string][]int32) nameIndex {
	sorted := make([]string, 0, len(m))
	size, count := 0, 0
	for k, v := range m {
		sorted = append(sorted, k)
		size += len(k)
		count += len(v)
	}
	slices.Sort(sorted)
	var b strings.Builder
	b.Grow(size)
	x := nameIndex{keyEnd: make([]uint32, len(sorted)), idEnd: make([]uint32, len(sorted)), ids: make([]int32, 0, count)}
	for i, k := range sorted {
		b.WriteString(k)
		x.keyEnd[i] = uint32(b.Len())
		x.ids = append(x.ids, m[k]...)
		x.idEnd[i] = uint32(len(x.ids))
	}
	x.keys = b.String()
	return x
}

func (x nameIndex) key(i int) string {
	start := uint32(0)
	if i > 0 {
		start = x.keyEnd[i-1]
	}
	return x.keys[start:x.keyEnd[i]]
}

// lookup is the places of a folded name, nil when unknown.
func (x nameIndex) lookup(k string) []int32 {
	lo, hi := 0, len(x.keyEnd)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if x.key(mid) < k {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	if lo == len(x.keyEnd) || x.key(lo) != k {
		return nil
	}
	start := uint32(0)
	if lo > 0 {
		start = x.idEnd[lo-1]
	}
	return x.ids[start:x.idEnd[lo]]
}

// interned holds one copy of each repeated short string (country codes, regions) while loading.
var interned map[string]string

func intern(s string) string {
	if interned == nil {
		interned = map[string]string{}
	}
	if v, ok := interned[s]; ok {
		return v
	}
	v := strings.Clone(s)
	interned[v] = v
	return v
}

func ensure() { once.Do(load) }

// CountryCode is the ISO code of a country name or code, "" when unknown.
func CountryCode(s string) string {
	ensure()
	return countries[Fold(s)]
}

// CountryName is the English name of a country code.
func CountryName(code string) string {
	ensure()
	return names[strings.ToUpper(code)]
}

// City matches a city name, optionally in a country (a name or code); the most populous match wins.
func City(city, country string) (Place, bool) {
	return CityInRegion(city, country, "")
}

// CityInRegion matches a city within its known country and region.
func CityInRegion(city, country, region string) (Place, bool) {
	ensure()
	cands := byName.lookup(Fold(city))
	if len(cands) == 0 {
		return Place{}, false
	}
	cc := ""
	if country != "" {
		cc = CountryCode(country)
	}
	if abbr := RegionAbbrev(region, cc); abbr != "" {
		region = abbr
	}
	region = Fold(region)
	best := -1
	for _, j := range cands {
		i := int(j)
		if cc != "" && places[i].Country != cc || region != "" && Fold(places[i].Region) != region {
			continue
		}
		if best < 0 || places[i].Population > places[best].Population {
			best = i
		}
	}
	if best < 0 {
		return Place{}, false
	}
	return places[best], true
}

// Locate matches a free-text place ("Café X, Rua Y 3, 1200-1 Lisboa, Portugal"), part by part
// from its last comma-separated part to its first. A part may carry a postal code before or after
// the city, which is dropped.
func Locate(text string) (Place, bool) {
	p, _, ok := LocateIn(text, "")
	return p, ok
}

// LocateIn is Locate within a country: the one given (a name or code), else one the text names as
// its last part. A city elsewhere never matches. It also returns that country's code, so a town the
// gazetteer does not know still says its country. The first part of a longer address with a number
// in it is the street ("12 Paris Road"), never the city, and a word taken out of a longer part
// needs at least four letters, so "St" or "Rue" is never a town.
func LocateIn(text, country string) (Place, string, bool) {
	parts := strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == '\n' || r == ';' || r == '·' })
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	cc := ""
	if country != "" {
		cc = CountryCode(country)
	}
	last := len(parts)
	for last > 0 && parts[last-1] == "" {
		last--
	}
	if last > 1 {
		if c := CountryCode(parts[last-1]); c != "" {
			if cc == "" {
				cc = c
			}
			last--
		}
	}
	streetFirst := 0
	if n := nonEmpty(parts[:last]); n > 1 && strings.IndexFunc(parts[0], unicode.IsDigit) >= 0 {
		streetFirst = 1
	}
	for i := last - 1; i >= streetFirst; i-- {
		if parts[i] == "" {
			continue
		}
		for j, cand := range candidates(parts[i]) {
			if j > 0 && utf8.RuneCountInString(Fold(cand)) < 4 {
				continue
			}
			// A part that is a region's whole name is no city; a word of it is no city either.
			if j > 0 {
				if _, ok := Region(parts[i], cc); ok {
					break
				}
			}
			if p, ok := City(cand, cc); ok && (cc == "" || p.Country == cc) {
				return p, cc, true
			}
		}
	}
	return Place{}, cc, false
}

func nonEmpty(parts []string) int {
	n := 0
	for _, p := range parts {
		if p != "" {
			n++
		}
	}
	return n
}

// candidates are a part with digits (postal codes) dropped, and its trailing and leading words.
func candidates(part string) []string {
	var words []string
	for _, w := range strings.Fields(part) {
		if strings.IndexFunc(w, unicode.IsDigit) >= 0 {
			continue
		}
		words = append(words, w)
	}
	if len(words) == 0 {
		return nil
	}
	out := []string{strings.Join(words, " ")}
	for n := len(words) - 1; n >= 1 && n >= len(words)-3; n-- {
		out = append(out, strings.Join(words[len(words)-n:], " "), strings.Join(words[:n], " "))
	}
	return out
}

// grid lists the places in each 1° by 1° cell, so a search near a point reads only the cells
// around it.
var grid map[int32][]int32

func cellOf(lat, lon float64) int32 {
	return int32(math.Floor(lat)+90)*360 + int32(math.Floor(lon)+180)
}

// around calls f with every place within km of a point, and possibly some farther ones.
func around(lat, lon, km float64, f func(i int)) {
	dLat := km/111 + 1
	cos := math.Cos(lat * math.Pi / 180)
	if lat+dLat >= 90 || lat-dLat <= -90 || cos < 0.05 || km/(111*cos)+1 >= 180 {
		for i := range places {
			f(i)
		}
		return
	}
	dLon := km/(111*cos) + 1
	for y := math.Floor(lat - dLat); y <= math.Floor(lat+dLat); y++ {
		for x := math.Floor(lon - dLon); x <= math.Floor(lon+dLon); x++ {
			// Wrap across the antimeridian.
			wx := math.Mod(x+180+360, 360) - 180
			for _, i := range grid[cellOf(y, wx)] {
				f(int(i))
			}
		}
	}
}

// Nearest is the nearest place to a point within maxKm.
func Nearest(lat, lon, maxKm float64) (Place, bool) {
	ensure()
	best, bestD := -1, maxKm
	around(lat, lon, maxKm, func(i int) {
		if d := Distance(lat, lon, places[i].Lat, places[i].Lon); d < bestD || d == bestD && (best < 0 || i < best) {
			best, bestD = i, d
		}
	})
	if best < 0 {
		return Place{}, false
	}
	return places[best], true
}

// Largest is the most populous place within km of a point.
func Largest(lat, lon, km float64) (Place, bool) {
	ensure()
	best := -1
	around(lat, lon, km, func(i int) {
		if Distance(lat, lon, places[i].Lat, places[i].Lon) <= km && (best < 0 || places[i].Population > places[best].Population ||
			places[i].Population == places[best].Population && i < best) {
			best = i
		}
	})
	if best < 0 {
		return Place{}, false
	}
	return places[best], true
}

// Distance is the great-circle distance in km.
func Distance(lat1, lon1, lat2, lon2 float64) float64 {
	const r = 6371.0
	rad := math.Pi / 180
	dLat := (lat2 - lat1) * rad
	dLon := (lon2 - lon1) * rad
	a := math.Sin(dLat/2)*math.Sin(dLat/2) + math.Cos(lat1*rad)*math.Cos(lat2*rad)*math.Sin(dLon/2)*math.Sin(dLon/2)
	return 2 * r * math.Asin(math.Min(1, math.Sqrt(a)))
}

// Capital is a country's most populous gazetteer place, where the map centres for the country.
func Capital(code string) (Place, bool) {
	ensure()
	best := -1
	for i := range places {
		if places[i].Country == code && (best < 0 || places[i].Population > places[best].Population) {
			best = i
		}
	}
	if best < 0 {
		return Place{}, false
	}
	return places[best], true
}
