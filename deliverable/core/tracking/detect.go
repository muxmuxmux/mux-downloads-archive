package tracking

import (
	"regexp"
	"strings"
	"unicode"
)

var (
	airlineNumRes = func() map[string]*regexp.Regexp {
		m := map[string]*regexp.Regexp{}
		for _, a := range Airlines {
			m[a.Code] = regexp.MustCompile(`\b` + a.Code + `\s?(\d{1,4})\b`)
		}
		return m
	}()
	flightWordNumRe = regexp.MustCompile(`(?i)\bflight\s*#?\s*(\d{1,4})\b`)
	// airlineNameNumRes find "WestJet 655" and "Air Canada flight 856".
	airlineNameNumRes = func() map[string]*regexp.Regexp {
		m := map[string]*regexp.Regexp{}
		for _, a := range Airlines {
			names := []string{regexp.QuoteMeta(a.Name)}
			for _, al := range a.Aliases {
				if len(al) > 4 {
					names = append(names, regexp.QuoteMeta(al))
				}
			}
			m[a.Code] = regexp.MustCompile(`(?i)\b(?:` + strings.Join(names, "|") + `)\s+(?:flight\s+)?#?(\d{1,4})\b`)
		}
		return m
	}()
)

// Detect finds the deliveries, flights and bookings one message speaks of. Markup and rules
// findings about the same thing are one finding, the markup's fields winning.
func Detect(in Input) []Finding {
	markup := fromMarkup(Markup(in.HTML), &in)
	var rules []Finding
	rules = append(rules, deliveryRules(&in)...)
	fl := flightRules(&in)
	if len(fl) == 0 {
		fl = pnrOnly(&in)
	}
	rules = append(rules, fl...)
	rules = append(rules, rentalRules(&in)...)
	rules = append(rules, rideRules(&in)...)
	rules = append(rules, orderRules(&in)...)
	rules = append(rules, priceWatchRules(&in)...)
	rules = append(rules, listingRules(&in)...)
	out := markup
	for _, r := range rules {
		merged := false
		for i := range out {
			if sameThing(&out[i], &r) {
				fillFrom(&out[i].Details, &r.Details)
				if out[i].Line == "" {
					out[i].Line = r.Line
				}
				merged = true
				break
			}
		}
		if !merged {
			// Markup about a kind wins over rules about the same kind without shared keys:
			// a markup flight email's rules would only add noise.
			if hasKind(markup, r.Kind) && len(markup) > 0 {
				continue
			}
			out = append(out, r)
		}
	}
	for i := range out {
		if out[i].Line == "" {
			out[i].Line = StatusLabel(out[i].Kind, out[i].Status)
		}
	}
	return out
}

func hasKind(fs []Finding, kind string) bool {
	for _, f := range fs {
		if f.Kind == kind {
			return true
		}
	}
	return false
}

func sameThing(a, b *Finding) bool {
	if a.Kind != b.Kind {
		return false
	}
	if a.Kind == KindFlight && a.Airline != "" && a.Airline == b.Airline && a.Number == b.Number && a.Number != "" && (a.Date == "" || b.Date == "") {
		return true
	}
	ka := a.Keys()
	strongA, strongB := len(ka) > 0 && ka[0].Strong(), len(b.Keys()) > 0 && b.Keys()[0].Strong()
	for _, x := range b.Keys() {
		for _, y := range ka {
			// A shared booking code joins two findings only when one of them names no flight.
			if x == y && (x.Strong() || !strongA || !strongB) {
				return true
			}
		}
	}
	return false
}

// fillFrom copies into d the fields of o that d lacks.
func fillFrom(d, o *Details) {
	if d.Status == "" {
		d.Status = o.Status
	}
	set := func(dst *string, v string) {
		if *dst == "" {
			*dst = v
		}
	}
	set(&d.Store, o.Store)
	set(&d.StoreKey, o.StoreKey)
	set(&d.Item, o.Item)
	set(&d.Order, o.Order)
	set(&d.Date, o.Date)
	set(&d.Number, o.Number)
	set(&d.PNR, o.PNR)
	set(&d.Baggage, o.Baggage)
	set(&d.From.Terminal, o.From.Terminal)
	set(&d.From.Gate, o.From.Gate)
	set(&d.From.Code, o.From.Code)
	set(&d.To.Code, o.To.Code)
	if len(d.Parcels) == 0 {
		d.Parcels = o.Parcels
	}
	if len(d.Seats) == 0 {
		d.Seats = o.Seats
	}
	if len(d.Passengers) == 0 {
		d.Passengers = o.Passengers
	}
	if d.ExpectedTS == 0 {
		d.ExpectedTS, d.ExpectedEnd = o.ExpectedTS, o.ExpectedEnd
		d.ExpectedDate, d.ExpectedEndDate, d.ExpectedWindow = o.ExpectedDate, o.ExpectedEndDate, o.ExpectedWindow
	}
	if d.Depart.Local == "" {
		d.Depart = o.Depart
	}
	if d.Arrive.Local == "" {
		d.Arrive = o.Arrive
	}
}

// candidateWords are what a message must contain, case-insensitively, to be read in full.
var candidateWords = []string{
	"order", "ship", "deliver", "track", "parcel", "package", "colis", "livraison", "commande",
	"flight", "boarding", "itinerary", "booking", "reservation", "confirmation", "e-ticket", "eticket",
	"check-in", "check in", "pnr", "record locator", "hotel", "rental", "pick-up", "pickup", "ticket",
	"schema.org", "arriving", "out for", "in transit", "dispatched", "gate", "departure", "rental", "pick-up",
	"uber", "lyft", "taxi", "your ride", "your driver", "refund", "return", "receipt", "invoice", "payment", "price drop",
}

// Candidate is a quick check on a message's subject, sender and text: whether it may speak of a
// delivery or a booking, so the rest are never parsed in full (tracking.md "Backfill").
func Candidate(subject, text, from string) bool {
	_, domain, _ := strings.Cut(strings.ToLower(from), "@")
	if domain != "" && (storeOfDomain(domain) != nil || carrierOfDomain(domain) != nil || airlineOfDomain(domain) != nil || IsTravelAgency(domain) || rentalOfDomain(domain) != nil || rideOfDomain(domain) != nil || shopOfDomain(domain) != nil ||
		domainIs(domain, "kijiji.ca") || domainIs(domain, "craigslist.org") || domainIs(domain, "keepa.com") || domainIs(domain, "camelcamelcamel.com")) {
		return true
	}
	l := strings.ToLower(subject + "\n" + firstChars(text, 4000))
	for _, w := range candidateWords {
		if strings.Contains(l, w) {
			return true
		}
	}
	return false
}

// tollFreeCodes are the North American toll-free area codes.
var tollFreeCodes = map[string]bool{"800": true, "833": true, "844": true, "855": true, "866": true, "877": true, "888": true}

// TollFree reports a North American toll-free number: +1 and a toll-free area code, or the ten
// digits without the country code.
func TollFree(phone string) bool {
	var d strings.Builder
	for _, r := range phone {
		if r >= '0' && r <= '9' {
			d.WriteRune(r)
		}
	}
	s := d.String()
	if len(s) == 11 && s[0] == '1' {
		s = s[1:]
	}
	return len(s) == 10 && tollFreeCodes[s[:3]]
}

// carrierShortCodes are carriers' own SMS short codes (tracking.md "Texts"). UPS's is in its SMS
// terms; FedEx's and Amazon's are [unverified].
var carrierShortCodes = map[string]string{"69877": "ups", "463339": "fedex", "262966": "amazon"}

// SMSCarrier is the carrier a text's sender is, by its short code; "" for none.
func SMSCarrier(handle string) string {
	return carrierShortCodes[strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(handle), "+"))]
}

// SMSSenderTrusted reports whether a text's sender counts as authenticated (tracking.md "The
// authentication gate"): a short code (3 to 6 digits), a North American toll-free number, or an
// alphanumeric or business sender ID, never another phone number. phone is the sender's phone number
// when it has one.
func SMSSenderTrusted(handle, phone string) bool {
	if TollFree(phone) || phone == "" && TollFree(handle) {
		return true
	}
	digits := 0
	for _, r := range phone {
		if r >= '0' && r <= '9' {
			digits++
		}
	}
	if digits >= 7 {
		return false
	}
	h := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(handle), "+"))
	if h == "" {
		return false
	}
	allDigits := true
	letters := false
	for _, r := range h {
		switch {
		case r >= '0' && r <= '9':
		case unicode.IsLetter(r):
			allDigits = false
			letters = true
		case r == ' ' || r == '-' || r == '(' || r == ')' || r == '.':
		default:
			allDigits = false
		}
	}
	if allDigits {
		n := 0
		for _, r := range h {
			if r >= '0' && r <= '9' {
				n++
			}
		}
		return n >= 3 && n <= 6
	}
	return letters
}

// StatusLabel is a status's words ("Out for delivery").
func StatusLabel(kind, status string) string {
	switch status {
	case StageOrdered:
		if kind == KindOrder {
			return "Placed"
		}
		return "Ordered"
	case StageShipped:
		return "Shipped"
	case StageInTransit:
		return "In transit"
	case StageOutForDelivery:
		return "Out for delivery"
	case StageDelivered:
		return "Delivered"
	case StageException:
		return "Exception"
	case StagePickup:
		return "Ready for pickup"
	case StatusCancelled:
		return "Cancelled"
	case FlightScheduled:
		return "Scheduled"
	case FlightOnTime:
		return "On time"
	case FlightDelayed:
		return "Delayed"
	case FlightBoarding:
		return "Boarding"
	case FlightDeparted:
		return "Departed"
	case FlightLanded:
		return "Landed"
	case StatusConfirmed:
		return "Confirmed"
	case StatusCompleted:
		return "Completed"
	case RideArriving:
		return "Arriving"
	case ReturnStarted:
		return "Return started"
	case ReturnLabel:
		return "Return label"
	case ReturnReceived:
		return "Return received"
	case Refunded:
		return "Refunded"
	case Replacement:
		return "Replacement"
	case PriceDropped:
		return "Price drop"
	}
	return ""
}
