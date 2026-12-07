package tracking

import (
	"strings"
	"time"
)

// Airline is an airline `most` recognises (tracking.md "Known senders without markup").
type Airline struct {
	Code    string
	Name    string
	Domains []string
	// CheckinHours is when online check-in opens before departure; 24 unless known
	// (tracking.md "Reminders and notifications", [unverified]).
	CheckinHours int
	// Aliases are other names the airline goes by in text.
	Aliases []string
}

// Airlines are the airlines `most` recognises.
var Airlines = []Airline{
	{Code: "AC", Name: "Air Canada", Domains: []string{"aircanada.com", "aircanada.ca"}, CheckinHours: 24},
	{Code: "WS", Name: "WestJet", Domains: []string{"westjet.com"}, CheckinHours: 24},
	{Code: "PD", Name: "Porter", Domains: []string{"flyporter.com", "porterairlines.com"}, CheckinHours: 24, Aliases: []string{"porter airlines"}},
	{Code: "F8", Name: "Flair", Domains: []string{"flyflair.com"}, CheckinHours: 24, Aliases: []string{"flair airlines"}},
	{Code: "TS", Name: "Air Transat", Domains: []string{"airtransat.com"}, CheckinHours: 24},
	{Code: "UA", Name: "United", Domains: []string{"united.com"}, CheckinHours: 24, Aliases: []string{"united airlines"}},
	{Code: "DL", Name: "Delta", Domains: []string{"delta.com"}, CheckinHours: 24, Aliases: []string{"delta air lines"}},
	{Code: "AA", Name: "American Airlines", Domains: []string{"aa.com", "americanairlines.com"}, CheckinHours: 24, Aliases: []string{"american"}},
	{Code: "AS", Name: "Alaska Airlines", Domains: []string{"alaskaair.com"}, CheckinHours: 24},
	{Code: "B6", Name: "JetBlue", Domains: []string{"jetblue.com"}, CheckinHours: 24},
	{Code: "WN", Name: "Southwest", Domains: []string{"southwest.com", "luv.southwest.com"}, CheckinHours: 24, Aliases: []string{"southwest airlines"}},
	{Code: "BA", Name: "British Airways", Domains: []string{"ba.com", "britishairways.com"}, CheckinHours: 24},
	{Code: "VS", Name: "Virgin Atlantic", Domains: []string{"virginatlantic.com", "fly.virgin.com"}, CheckinHours: 24},
	{Code: "LH", Name: "Lufthansa", Domains: []string{"lufthansa.com"}, CheckinHours: 23},
	{Code: "LX", Name: "Swiss", Domains: []string{"swiss.com"}, CheckinHours: 23, Aliases: []string{"swiss international air lines"}},
	{Code: "OS", Name: "Austrian", Domains: []string{"austrian.com"}, CheckinHours: 23, Aliases: []string{"austrian airlines"}},
	{Code: "AF", Name: "Air France", Domains: []string{"airfrance.com", "airfrance.fr", "airfrance.ca"}, CheckinHours: 30},
	{Code: "KL", Name: "KLM", Domains: []string{"klm.com", "klm.nl"}, CheckinHours: 30},
	{Code: "IB", Name: "Iberia", Domains: []string{"iberia.com"}, CheckinHours: 24},
	{Code: "EI", Name: "Aer Lingus", Domains: []string{"aerlingus.com"}, CheckinHours: 24},
	{Code: "TP", Name: "TAP Air Portugal", Domains: []string{"flytap.com"}, CheckinHours: 36, Aliases: []string{"tap"}},
	{Code: "SK", Name: "SAS", Domains: []string{"flysas.com", "sas.se"}, CheckinHours: 22},
	{Code: "AY", Name: "Finnair", Domains: []string{"finnair.com"}, CheckinHours: 36},
	{Code: "LO", Name: "LOT", Domains: []string{"lot.com"}, CheckinHours: 24, Aliases: []string{"lot polish airlines"}},
	{Code: "TK", Name: "Turkish Airlines", Domains: []string{"turkishairlines.com", "thy.com"}, CheckinHours: 24},
	{Code: "FR", Name: "Ryanair", Domains: []string{"ryanair.com"}, CheckinHours: 24},
	{Code: "U2", Name: "easyJet", Domains: []string{"easyjet.com"}, CheckinHours: 24},
	{Code: "W6", Name: "Wizz Air", Domains: []string{"wizzair.com"}, CheckinHours: 24},
}

// AirlineByCode returns an airline by IATA code, or nil.
func AirlineByCode(code string) *Airline {
	for i := range Airlines {
		if Airlines[i].Code == strings.ToUpper(code) {
			return &Airlines[i]
		}
	}
	return nil
}

// AirlineByName finds an airline by its name or alias, or nil.
func AirlineByName(name string) *Airline {
	n := strings.ToLower(strings.TrimSpace(name))
	if n == "" {
		return nil
	}
	for i := range Airlines {
		a := &Airlines[i]
		if strings.EqualFold(a.Name, n) || strings.EqualFold(a.Code, n) {
			return a
		}
		for _, al := range a.Aliases {
			if al == n {
				return a
			}
		}
	}
	for i := range Airlines {
		a := &Airlines[i]
		if len(a.Name) > 4 && containsWord(n, strings.ToLower(a.Name)) {
			return a
		}
	}
	return nil
}

func airlineOfDomain(domain string) *Airline {
	for i := range Airlines {
		for _, d := range Airlines[i].Domains {
			if domainIs(domain, d) {
				return &Airlines[i]
			}
		}
	}
	return nil
}

// CheckinWindow is how long before departure an airline's online check-in opens.
func CheckinWindow(code string) time.Duration {
	if a := AirlineByCode(code); a != nil && a.CheckinHours > 0 {
		return time.Duration(a.CheckinHours) * time.Hour
	}
	return 24 * time.Hour
}

// airport is one airport: its IANA time zone and its short name.
type airport struct {
	zone string
	name string
}

// airports are the airports whose local times `most` can place (tracking.md "Flight").
var airports = map[string]airport{
	// Canada.
	"YYZ": {"America/Toronto", "Toronto Pearson"}, "YTZ": {"America/Toronto", "Toronto Billy Bishop"},
	"YOW": {"America/Toronto", "Ottawa"}, "YUL": {"America/Toronto", "Montréal"}, "YQB": {"America/Toronto", "Québec City"},
	"YHZ": {"America/Halifax", "Halifax"}, "YYT": {"America/St_Johns", "St. John's"}, "YQM": {"America/Moncton", "Moncton"},
	"YFC": {"America/Moncton", "Fredericton"}, "YSJ": {"America/Moncton", "Saint John"}, "YYG": {"America/Halifax", "Charlottetown"},
	"YWG": {"America/Winnipeg", "Winnipeg"}, "YQR": {"America/Regina", "Regina"}, "YXE": {"America/Regina", "Saskatoon"},
	"YYC": {"America/Edmonton", "Calgary"}, "YEG": {"America/Edmonton", "Edmonton"}, "YVR": {"America/Vancouver", "Vancouver"},
	"YYJ": {"America/Vancouver", "Victoria"}, "YLW": {"America/Vancouver", "Kelowna"}, "YXU": {"America/Toronto", "London ON"},
	"YKF": {"America/Toronto", "Waterloo"}, "YHM": {"America/Toronto", "Hamilton"}, "YQT": {"America/Toronto", "Thunder Bay"},
	"YXY": {"America/Whitehorse", "Whitehorse"}, "YZF": {"America/Yellowknife", "Yellowknife"},
	// United States.
	"JFK": {"America/New_York", "New York JFK"}, "LGA": {"America/New_York", "New York LaGuardia"}, "EWR": {"America/New_York", "Newark"},
	"BOS": {"America/New_York", "Boston"}, "PHL": {"America/New_York", "Philadelphia"}, "DCA": {"America/New_York", "Washington National"},
	"IAD": {"America/New_York", "Washington Dulles"}, "BWI": {"America/New_York", "Baltimore"}, "ATL": {"America/New_York", "Atlanta"},
	"MIA": {"America/New_York", "Miami"}, "FLL": {"America/New_York", "Fort Lauderdale"}, "MCO": {"America/New_York", "Orlando"},
	"TPA": {"America/New_York", "Tampa"}, "CLT": {"America/New_York", "Charlotte"}, "DTW": {"America/Detroit", "Detroit"},
	"PIT": {"America/New_York", "Pittsburgh"}, "CLE": {"America/New_York", "Cleveland"}, "RDU": {"America/New_York", "Raleigh-Durham"},
	"ORD": {"America/Chicago", "Chicago O'Hare"}, "MDW": {"America/Chicago", "Chicago Midway"}, "MSP": {"America/Chicago", "Minneapolis"},
	"DFW": {"America/Chicago", "Dallas/Fort Worth"}, "IAH": {"America/Chicago", "Houston"}, "AUS": {"America/Chicago", "Austin"},
	"MSY": {"America/Chicago", "New Orleans"}, "STL": {"America/Chicago", "St. Louis"}, "DEN": {"America/Denver", "Denver"},
	"PHX": {"America/Phoenix", "Phoenix"}, "SLC": {"America/Denver", "Salt Lake City"}, "LAS": {"America/Los_Angeles", "Las Vegas"},
	"LAX": {"America/Los_Angeles", "Los Angeles"}, "SFO": {"America/Los_Angeles", "San Francisco"}, "SJC": {"America/Los_Angeles", "San José"},
	"SAN": {"America/Los_Angeles", "San Diego"}, "SEA": {"America/Los_Angeles", "Seattle"}, "PDX": {"America/Los_Angeles", "Portland"},
	"HNL": {"Pacific/Honolulu", "Honolulu"}, "ANC": {"America/Anchorage", "Anchorage"},
	// Mexico and the Caribbean.
	"CUN": {"America/Cancun", "Cancún"}, "MEX": {"America/Mexico_City", "Mexico City"}, "PVR": {"America/Mexico_City", "Puerto Vallarta"},
	"SJD": {"America/Mazatlan", "Los Cabos"}, "PUJ": {"America/Santo_Domingo", "Punta Cana"}, "MBJ": {"America/Jamaica", "Montego Bay"},
	"HAV": {"America/Havana", "Havana"}, "VRA": {"America/Havana", "Varadero"},
	// Europe.
	"LHR": {"Europe/London", "London Heathrow"}, "LGW": {"Europe/London", "London Gatwick"}, "STN": {"Europe/London", "London Stansted"},
	"LTN": {"Europe/London", "London Luton"}, "MAN": {"Europe/London", "Manchester"}, "EDI": {"Europe/London", "Edinburgh"},
	"GLA": {"Europe/London", "Glasgow"}, "DUB": {"Europe/Dublin", "Dublin"}, "SNN": {"Europe/Dublin", "Shannon"},
	"CDG": {"Europe/Paris", "Paris Charles de Gaulle"}, "ORY": {"Europe/Paris", "Paris Orly"}, "NCE": {"Europe/Paris", "Nice"},
	"LYS": {"Europe/Paris", "Lyon"}, "AMS": {"Europe/Amsterdam", "Amsterdam"}, "BRU": {"Europe/Brussels", "Brussels"},
	"FRA": {"Europe/Berlin", "Frankfurt"}, "MUC": {"Europe/Berlin", "Munich"}, "BER": {"Europe/Berlin", "Berlin"},
	"DUS": {"Europe/Berlin", "Düsseldorf"}, "HAM": {"Europe/Berlin", "Hamburg"}, "ZRH": {"Europe/Zurich", "Zürich"},
	"GVA": {"Europe/Zurich", "Geneva"}, "VIE": {"Europe/Vienna", "Vienna"}, "PRG": {"Europe/Prague", "Prague"},
	"BTS": {"Europe/Bratislava", "Bratislava"}, "KSC": {"Europe/Bratislava", "Košice"}, "BUD": {"Europe/Budapest", "Budapest"},
	"WAW": {"Europe/Warsaw", "Warsaw"}, "KRK": {"Europe/Warsaw", "Kraków"}, "CPH": {"Europe/Copenhagen", "Copenhagen"},
	"ARN": {"Europe/Stockholm", "Stockholm"}, "OSL": {"Europe/Oslo", "Oslo"}, "HEL": {"Europe/Helsinki", "Helsinki"},
	"KEF": {"Atlantic/Reykjavik", "Reykjavík"}, "MAD": {"Europe/Madrid", "Madrid"}, "BCN": {"Europe/Madrid", "Barcelona"},
	"PMI": {"Europe/Madrid", "Palma"}, "AGP": {"Europe/Madrid", "Málaga"}, "LIS": {"Europe/Lisbon", "Lisbon"},
	"OPO": {"Europe/Lisbon", "Porto"}, "FCO": {"Europe/Rome", "Rome"}, "MXP": {"Europe/Rome", "Milan Malpensa"},
	"VCE": {"Europe/Rome", "Venice"}, "ATH": {"Europe/Athens", "Athens"}, "IST": {"Europe/Istanbul", "Istanbul"},
	"SAW": {"Europe/Istanbul", "Istanbul Sabiha Gökçen"},
	// Elsewhere.
	"DXB": {"Asia/Dubai", "Dubai"}, "DOH": {"Asia/Qatar", "Doha"}, "TLV": {"Asia/Jerusalem", "Tel Aviv"},
	"HND": {"Asia/Tokyo", "Tokyo Haneda"}, "NRT": {"Asia/Tokyo", "Tokyo Narita"}, "ICN": {"Asia/Seoul", "Seoul Incheon"},
	"HKG": {"Asia/Hong_Kong", "Hong Kong"}, "SIN": {"Asia/Singapore", "Singapore"}, "PEK": {"Asia/Shanghai", "Beijing"},
	"PVG": {"Asia/Shanghai", "Shanghai Pudong"}, "DEL": {"Asia/Kolkata", "Delhi"}, "BOM": {"Asia/Kolkata", "Mumbai"},
	"SYD": {"Australia/Sydney", "Sydney"}, "MEL": {"Australia/Melbourne", "Melbourne"}, "AKL": {"Pacific/Auckland", "Auckland"},
	"GRU": {"America/Sao_Paulo", "São Paulo"}, "EZE": {"America/Argentina/Buenos_Aires", "Buenos Aires"},
	"BOG": {"America/Bogota", "Bogotá"}, "LIM": {"America/Lima", "Lima"}, "SCL": {"America/Santiago", "Santiago"},
}

// AirportZone is an airport's time zone, or nil when it is not in the table.
func AirportZone(code string) *time.Location {
	a, ok := airports[strings.ToUpper(code)]
	if !ok {
		return nil
	}
	loc, err := time.LoadLocation(a.zone)
	if err != nil {
		return nil
	}
	return loc
}

// AirportName is an airport's short name, or "".
func AirportName(code string) string { return airports[strings.ToUpper(code)].name }

// knownAirport reports whether a code is in the table.
func knownAirport(code string) bool { _, ok := airports[code]; return ok }

// TravelAgencies are booking sites and apps whose emails carry other airlines' flights.
var TravelAgencies = []string{"expedia.com", "expedia.ca", "booking.com", "kayak.com", "kayak.ca", "hopper.com", "flighthub.com",
	"priceline.com", "trip.com", "skyscanner.net", "skyscanner.ca", "orbitz.com", "travelocity.com", "edreams.com", "kiwi.com",
	"cheapoair.com", "justfly.com", "aeroplan.com", "tripit.com", "airbnb.com", "airbnb.ca", "hotels.com", "agoda.com", "google.com"}

// IsTravelAgency reports a booking site's domain.
func IsTravelAgency(domain string) bool {
	for _, d := range TravelAgencies {
		if domainIs(domain, d) {
			return true
		}
	}
	return false
}

// AirportCity is an airport's city: its short name without the airport's own name ("London" for
// "London Heathrow"), or "".
func AirportCity(code string) string {
	n := AirportName(code)
	for _, suffix := range []string{" Heathrow", " Gatwick", " Stansted", " Luton", " Pearson", " Billy Bishop", " JFK", " LaGuardia",
		" O'Hare", " Midway", " Charles de Gaulle", " Orly", " Malpensa", " Haneda", " Narita", " Incheon", " Pudong", " Sabiha Gökçen", " Dulles", " National"} {
		n = strings.TrimSuffix(n, suffix)
	}
	return n
}
