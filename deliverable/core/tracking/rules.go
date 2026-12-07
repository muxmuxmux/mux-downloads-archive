package tracking

import (
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Heuristic detection for emails and texts without markup (tracking.md "Known senders without
// markup").

var (
	flightNumRe   = regexp.MustCompile(`^([A-Z][A-Z0-9]|[A-Z0-9][A-Z])\s?(\d{1,4})$`)
	amazonOrderRe = regexp.MustCompile(`\b(\d{3}-\d{7}-\d{7})\b`)
	// subjectOrderRe is a known shop's subject naming its order bare: "Your order 1180012345 is
	// confirmed!", "Your Example.ca order 1180012345 has shipped!".
	subjectOrderRe = regexp.MustCompile(`(?i)\border\s+#?\s?(\d{6,14})\b`)
	orderNumRe     = regexp.MustCompile(`(?i)\border\s*(?:#|number|no\.?|num\.?|id)\s*[:#]?\s*([A-Z0-9][A-Z0-9-]{4,19})\b`)
	quotedItemRe   = regexp.MustCompile(`(?i)^(?:shipped|delivered|ordered|out for delivery|arriving[^:]*|delivery update|now arriving[^:]*):\s*[“"]([^”"]{2,})[”"]?(?:\s+and\s+(\d+)\s+more\s+items?)?`)
	itemLineRe     = regexp.MustCompile(`(?im)^\s*(?:item|ordered|product)\s*:\s*(.{3,80})$`)
	pnrRe          = regexp.MustCompile(`(?i:\b(?:booking\s+(?:reference|ref\.?|code|number)|confirmation\s+(?:code|number|#)|record\s+locator|reservation\s+(?:code|number)|pnr|airline\s+confirmation)(?:\s+(?:is|number|code))?)\s*[:#-]?\s*([A-Z0-9]{6})\b`)
	seatRe         = regexp.MustCompile(`(?i)\bseats?\s*:?\s*(\d{1,2}[A-K])\b`)
	terminalRe     = regexp.MustCompile(`(?i)\bterminal\s*:?\s*([0-9A-Z]{1,3})\b`)
	gateRe         = regexp.MustCompile(`(?i)\bgate\s*:?\s*([A-Z]?\d{1,3}[A-Z]?)\b`)
	passengerRe    = regexp.MustCompile(`(?im)^\s*(?:passenger|traveller|traveler)(?:\s+name)?s?\s*:\s*([A-Za-z][A-Za-z .,'\-]{2,60})$`)
	baggageRe      = regexp.MustCompile(`(?i)\b(\d\s+(?:checked\s+)?bags?(?:\s+checked)?|(?:baggage|bags?)\s*:\s*[^\n]{2,40})`)
	routeRe        = regexp.MustCompile(`\b([A-Z]{3})\s*(?:→|->|–|-|—|to|>)\s*([A-Z]{3})\b`)
	parenCodeRe    = regexp.MustCompile(`\(([A-Z]{3})\)`)
	referenceRe    = regexp.MustCompile(`(?i)\breference\s*(?:number|no\.?|#)?\s*(?:\(s\))?\s*[:#]?\s*#?([A-Z0-9][A-Z0-9-]{3,29})\b`)
	shipperRe      = regexp.MustCompile(`(?im)^\s*(?:shipper|shipped by|shipped from|sender|from)\s*:?\s*\n?\s*([^\n:]{2,60})$`)
	arrivingRe     = regexp.MustCompile(`(?i)\b(?:arriving|arrives|estimated delivery(?: date)?|expected delivery(?: date)?|delivery estimate|delivery by|guaranteed delivery)\s*:?\s*(?:on\s+|by\s+)?(today|tomorrow|[^\n.]{3,40})`)
)

// stageOfText reads the delivery stage a piece of text states; "" when none.
func stageOfText(s string) string {
	l := strings.ToLower(s)
	has := func(ws ...string) bool {
		for _, w := range ws {
			if strings.Contains(l, w) {
				return true
			}
		}
		return false
	}
	switch {
	case has("delivery exception", "delivery attempt", "attempted delivery", "unable to deliver", "couldn't deliver",
		"could not deliver", "held at", "returned to sender", "return to sender", "delivery failed", "delayed"):
		return StageException
	case has("ready for pickup", "available for pickup", "ready for pick up", "ready to pick up"):
		return StagePickup
	case has("out for delivery", "arriving today", "will be delivered today", "scheduled for delivery today",
		"scheduled to be delivered today", "delivery is scheduled for today"):
		return StageOutForDelivery
	case has("was delivered", "been delivered", "delivered:", "package delivered", "parcel delivered",
		"order delivered", "your delivery is complete", "is delivered"):
		return StageDelivered
	// "Delivered to" and "delivered today" also appear in notices about a delivery still to come
	// ("will be delivered to your address", "scheduled"); those are not Delivered.
	case has("delivered today", "delivered to") &&
		!has("will be delivered", "to be delivered", "scheduled", "estimated delivery", "expected delivery"):
		return StageDelivered
	case has("in transit", "on its way", "on the way", "on their way", "en route"):
		return StageInTransit
	case has("has shipped", "shipped:", "have shipped", "was shipped", "been shipped", "dispatched", "your shipment", "label created", "shipping confirmation", "shipped"):
		return StageShipped
	case has("order confirmation", "thanks for your order", "thank you for your order", "order received", "ordered:",
		"we've received your order", "we received your order", "order placed", "order confirmed"):
		return StageOrdered
	}
	if strings.HasPrefix(l, "delivered") {
		return StageDelivered
	}
	return ""
}

// deliveryRules finds a delivery in a message without markup.
func deliveryRules(in *Input) []Finding {
	text := in.Subject + "\n" + in.Text
	domain := strings.ToLower(in.Domain)
	if domain == "" {
		if _, d, ok := strings.Cut(strings.ToLower(in.From), "@"); ok {
			domain = d
		}
	}
	store := storeOfDomain(domain)
	carrier := carrierOfDomain(domain)
	hint := ""
	if carrier != nil {
		hint = carrier.ID
	}
	parcels := findParcels(text, hint)
	var links LinkHints
	if in.HTML != "" {
		links = linkHints(in.HTML, text)
	}
	fromLinks := false
	if len(parcels) == 0 {
		parcels, fromLinks = links.Parcels, true
	}
	var textURLs []*url.URL
	if !isEmail(in) {
		// A text's links are written out: a carrier link gives its number (tracking.md "Texts").
		textURLs = textLinks(in.Text)
		for _, u := range textURLs {
			if len(parcels) == 0 {
				parcels = carrierLinkParcels(u)
			}
		}
	}
	f := Finding{Method: MethodRules}
	f.Kind = KindDelivery
	f.Parcels = parcels
	if store != nil {
		f.Store, f.StoreKey = store.Name, store.Key
	} else if carrier == nil && isEmail(in) && in.Domain != "" {
		f.Store, f.StoreKey = cleanSender(in.FromName, in.Domain), senderStoreKey(in.FromName, in.Domain)
	}
	if m := amazonOrderRe.FindStringSubmatch(text); m != nil && (store == nil || store.Key == "amazon") {
		f.Order = m[1]
		if f.StoreKey == "" {
			f.Store, f.StoreKey = "Amazon", "amazon"
		}
	} else if m := orderNumRe.FindStringSubmatch(text); m != nil && hasDigit(m[1]) && f.StoreKey != "" {
		f.Order = m[1]
	} else if m := subjectOrderRe.FindStringSubmatch(in.Subject); m != nil && store != nil {
		f.Order = m[1]
	} else if links.Order != "" && f.StoreKey != "" {
		f.Order = links.Order
	} else if m := shopifyNumRe.FindStringSubmatch(text); m != nil && carrier == nil && f.StoreKey != "" {
		f.Order = m[1]
	}
	if fromLinks {
		// A shop's tracking page often carries the order in its path ("…/odn/<order>?…"): the
		// email's own order number is never one of its parcels.
		f.Parcels = withoutOrder(f.Parcels, f.Order, links.Order, subjectOrder(in.Subject))
	}
	if carrier != nil {
		if m := referenceRe.FindStringSubmatch(text); m != nil {
			f.Reference = strings.TrimSpace(m[1])
		}
		if m := shipperRe.FindStringSubmatch(text); m != nil {
			f.Shipper = strings.Trim(strings.TrimSpace(m[1]), ".,")
		}
	}
	if m := quotedItemRe.FindStringSubmatch(strings.TrimSpace(in.Subject)); m != nil {
		f.Item = strings.TrimRight(strings.TrimSpace(m[1]), ".…")
		if m[2] != "" {
			f.MoreItems = atoi(m[2])
		}
	} else if m := itemLineRe.FindStringSubmatch(in.Text); m != nil {
		f.Item = strings.TrimSpace(m[1])
	}
	f.Status = stageOfText(in.Subject)
	if f.Status == "" {
		f.Status = stageOfText(firstChars(in.Text, 600))
	}
	if f.Status == "" && (len(f.Parcels) > 0 || f.Order != "") {
		// Shops often put the stage below a long header.
		f.Status = stageOfText(firstChars(in.Text, 4000))
	}
	if f.Status == "" && links.TrackButton && (len(f.Parcels) > 0 || f.Order != "") {
		// A "Track package" button in a shop's own email: a shipment section, often far down
		// ("Shipment 1 of 2 … Track package").
		f.Status = stageOfText(in.Text)
		if f.Status == "" || f.Status == StageOrdered {
			f.Status = StageShipped
		}
	}
	// Without a tracking number there is no parcel: the order holds what the email says
	// (shopping.md "Orders"). A text that states a delivery stage only links into the one delivery
	// it fits (tracking.md "Texts").
	if len(f.Parcels) == 0 {
		if isEmail(in) || f.Status == "" || f.Status == StageOrdered || f.Status == StatusCancelled {
			return nil
		}
		h := textHint(in, text, textURLs)
		if h == nil {
			return nil
		}
		t := Finding{Method: MethodRules, Hint: h}
		t.Kind, t.Status = KindDelivery, f.Status
		if t.Status == StageDelivered {
			t.DeliveredTS = in.TS.UnixMilli()
		}
		if m := arrivingRe.FindStringSubmatch(text); m != nil {
			t.ExpectedTS = expectedDay(m[1], in)
			if t.ExpectedTS > 0 {
				t.ExpectedDate = time.UnixMilli(t.ExpectedTS).In(zoneOf(in)).Format(time.DateOnly)
			}
		}
		return []Finding{t}
	}
	// A message that names a number but no stage, from someone who is neither a store nor a
	// carrier, is not a delivery notice (a receipt, an invoice).
	if f.Status == "" && store == nil && carrier == nil && len(f.Parcels) == 0 {
		return nil
	}
	if f.Status == "" && len(f.Parcels) > 0 {
		f.Status = StageShipped
	}
	if f.Status == StageDelivered {
		f.DeliveredTS = in.TS.UnixMilli()
	}
	if m := arrivingRe.FindStringSubmatch(text); m != nil {
		f.ExpectedTS = expectedDay(m[1], in)
		if f.ExpectedTS > 0 {
			f.ExpectedDate = time.UnixMilli(f.ExpectedTS).In(zoneOf(in)).Format(time.DateOnly)
		}
	}
	return []Finding{f}
}

func expectedDay(s string, in *Input) int64 {
	loc := in.Zone
	if loc == nil {
		loc = time.Local
	}
	ref := in.TS.In(loc)
	day := func(t time.Time) int64 {
		return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc).UnixMilli()
	}
	l := strings.ToLower(strings.TrimSpace(s))
	switch {
	case strings.HasPrefix(l, "today"):
		return day(ref)
	case strings.HasPrefix(l, "tomorrow"):
		return day(ref.AddDate(0, 0, 1))
	}
	if ds := findDates(s, ref); len(ds) > 0 {
		d := ds[0].date
		return time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, loc).UnixMilli()
	}
	for i, w := range []string{"sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday"} {
		if strings.HasPrefix(l, w) {
			diff := (i - int(ref.Weekday()) + 7) % 7
			return day(ref.AddDate(0, 0, diff))
		}
	}
	return 0
}

// flightRules finds flights in a message without markup.
func flightRules(in *Input) []Finding {
	text := in.Subject + "\n" + in.Text
	domain := strings.ToLower(in.Domain)
	senderAirline := airlineOfDomain(domain)
	if senderAirline == nil && !isEmail(in) {
		senderAirline = AirlineByName(in.FromName)
		if senderAirline == nil {
			senderAirline = AirlineByName(in.From)
		}
	}
	upper := text
	var out []Finding
	type hit struct {
		code, num string
		pos, end  int
	}
	var hits []hit
	for _, a := range Airlines {
		// The airline's code and number, or "Flight 856" in the airline's own message.
		re := airlineNumRes[a.Code]
		named := senderAirline != nil && senderAirline.Code == a.Code || containsWord(strings.ToLower(text), strings.ToLower(a.Name))
		for _, al := range a.Aliases {
			if containsWord(strings.ToLower(text), al) {
				named = true
			}
		}
		// An airline's or booking site's own email names partner flights by code alone.
		if !named && !flightWordNear(text) && senderAirline == nil && !IsTravelAgency(domain) {
			continue
		}
		for _, m := range re.FindAllStringSubmatchIndex(upper, -1) {
			num := strings.TrimLeft(upper[m[2]:m[3]], "0")
			if num == "" {
				continue
			}
			hits = append(hits, hit{a.Code, num, m[0], m[1]})
		}
		// "WestJet 655", "Air Canada flight 856", as agencies write them.
		for _, m := range airlineNameNumRes[a.Code].FindAllStringSubmatchIndex(text, -1) {
			// "Air Canada 2026" in a footer is a year, not a flight.
			if num := strings.TrimLeft(text[m[2]:m[3]], "0"); num != "" && !(len(num) == 4 && (num[:2] == "19" || num[:2] == "20")) {
				hits = append(hits, hit{a.Code, num, m[0], m[1]})
			}
		}
		if senderAirline != nil && senderAirline.Code == a.Code {
			for _, m := range flightWordNumRe.FindAllStringSubmatchIndex(text, -1) {
				hits = append(hits, hit{a.Code, strings.TrimLeft(text[m[2]:m[3]], "0"), m[0], m[1]})
			}
		}
	}
	if len(hits) == 0 {
		return nil
	}
	// One finding per distinct flight number and date.
	pnr := ""
	if m := pnrRe.FindStringSubmatch(text); m != nil && hasLetter(m[1]) {
		pnr = strings.ToUpper(m[1])
	}
	dates := findDates(text, in.TS)
	clocks := findClocks(text)
	seen := map[string]bool{}
	for _, h := range hits {
		f := Finding{Method: MethodRules}
		f.Kind = KindFlight
		f.Airline, f.Number = h.code, h.num
		if a := AirlineByCode(h.code); a != nil {
			f.AirlineName = a.Name
		}
		date, headed := segmentDate(dates, clocks, nil, h.pos, h.end)
		if date == nil {
			// A check-in or change notice often names the date only in its subject.
			if sd := findDates(in.Subject, in.TS); len(sd) > 0 {
				date = &dateHit{pos: -1, end: -1, date: sd[0].date}
			}
		}
		// Airports: a route near the number, else codes in parentheses after it, else, in a
		// segment headed by its date, the airport codes between the date and the number.
		seg := window(text, h.pos, h.end, 300)
		if m := routeRe.FindStringSubmatch(seg); m != nil && knownAirport(m[1]) && knownAirport(m[2]) {
			f.From.Code, f.To.Code = m[1], m[2]
		} else {
			var codes []string
			for _, m := range parenCodeRe.FindAllStringSubmatch(text[h.pos:min(len(text), h.end+400)], -1) {
				if knownAirport(m[1]) {
					codes = append(codes, m[1])
				}
			}
			if len(codes) < 2 && headed {
				codes = codes[:0]
				for _, m := range bareCodeRe.FindAllString(text[date.end:h.pos], -1) {
					if knownAirport(m) && (len(codes) == 0 || codes[len(codes)-1] != m) {
						codes = append(codes, m)
					}
				}
			}
			if len(codes) >= 2 {
				f.From.Code, f.To.Code = codes[0], codes[1]
			}
		}
		if date != nil {
			f.Date = date.date.Format("2006-01-02")
			// Times after the date: departure, then arrival.
			var cs []clockHit
			for _, c := range clocks {
				if date.pos >= 0 && c.pos >= date.pos && c.pos-date.end < 200 && (!headed || c.pos < h.pos) {
					cs = append(cs, c)
				}
			}
			if len(cs) > 0 {
				d := date.date
				dep := time.Date(d.Year(), d.Month(), d.Day(), cs[0].h, cs[0].m, 0, 0, time.UTC)
				f.Depart = atLocal(dep, AirportZone(f.From.Code), in.Zone)
				if len(cs) > 1 {
					arr := time.Date(d.Year(), d.Month(), d.Day(), cs[1].h, cs[1].m, 0, 0, time.UTC)
					// An arrival earlier than departure is the next day; dates in between win.
					for _, dd := range dates {
						if dd.pos > cs[0].end && dd.pos < cs[1].pos {
							arr = time.Date(dd.date.Year(), dd.date.Month(), dd.date.Day(), cs[1].h, cs[1].m, 0, 0, time.UTC)
						}
					}
					if arr.Before(dep) {
						arr = arr.AddDate(0, 0, 1)
					}
					f.Arrive = atLocal(arr, AirportZone(f.To.Code), in.Zone)
				}
			} else {
				f.Depart = Times{Local: f.Date}
			}
		}
		f.PNR = pnr
		k := f.Airline + f.Number + f.Date
		if seen[k] {
			continue
		}
		seen[k] = true
		if m := seatRe.FindStringSubmatch(text); m != nil {
			f.Seats = []string{strings.ToUpper(m[1])}
		}
		if m := terminalRe.FindStringSubmatch(seg); m != nil {
			f.From.Terminal = strings.ToUpper(m[1])
		}
		if m := gateRe.FindStringSubmatch(seg); m != nil {
			f.From.Gate = strings.ToUpper(m[1])
		}
		for _, m := range passengerRe.FindAllStringSubmatch(text, 9) {
			f.Passengers = append(f.Passengers, strings.TrimSpace(m[1]))
		}
		if m := baggageRe.FindStringSubmatch(text); m != nil {
			f.Baggage = strings.TrimSpace(m[1])
		}
		f.Status, f.Line = flightChange(text)
		out = append(out, f)
	}
	// Without a flight date only one finding (the booking code) is useful.
	if len(out) > 1 {
		var dated []Finding
		for _, f := range out {
			if f.Date != "" {
				dated = append(dated, f)
			}
		}
		if len(dated) > 0 {
			out = dated
		} else {
			out = out[:1]
		}
	}
	return out
}

var bareCodeRe = regexp.MustCompile(`\b[A-Z]{3}\b`)

// segmentDate picks a flight number's date (tracking.md "Known senders without markup"): a date
// right after the number ("AC 856 Fri 12 Dec"); else, in an itinerary whose segments start with
// their date ("Departure · Fri 12 Dec … 18:30 … AC 856"), the date before the number when times
// stand between them; else the nearest date after it, or shortly before it. headed reports a date
// that heads its segment.
func segmentDate(dates []dateHit, clocks []clockHit, _ []int, pos, end int) (date *dateHit, headed bool) {
	var before, after *dateHit
	for i := range dates {
		if dates[i].end <= pos && pos-dates[i].end < 600 {
			before = &dates[i]
		}
		if after == nil && dates[i].pos >= end && dates[i].pos-end < 400 {
			after = &dates[i]
		}
	}
	if after != nil && after.pos-end <= 40 {
		return after, false
	}
	if before != nil {
		for _, c := range clocks {
			if c.pos > before.end && c.pos < pos {
				return before, true
			}
		}
	}
	if after != nil {
		return after, false
	}
	if before != nil && pos-before.end < 200 {
		return before, false
	}
	return nil, false
}

// pnrOnly finds a booking-code-only finding in an airline's message that names no flight (a
// change notice): it links to every flight with that code.
func pnrOnly(in *Input) []Finding {
	text := in.Subject + "\n" + in.Text
	a := airlineOfDomain(in.Domain)
	if a == nil && !isEmail(in) {
		a = AirlineByName(in.FromName)
	}
	if a == nil {
		return nil
	}
	m := pnrRe.FindStringSubmatch(text)
	if m == nil || !hasLetter(m[1]) {
		return nil
	}
	f := Finding{Method: MethodRules}
	f.Kind = KindFlight
	f.Airline, f.AirlineName = a.Code, a.Name
	f.PNR = strings.ToUpper(m[1])
	f.Status, f.Line = flightChange(text)
	return []Finding{f}
}

// flightChange reads what a flight message says changed.
func flightChange(text string) (status, line string) {
	l := strings.ToLower(text)
	switch {
	case strings.Contains(l, "has been cancelled") || strings.Contains(l, "has been canceled") || strings.Contains(l, "flight cancelled") ||
		strings.Contains(l, "flight canceled") || strings.Contains(l, "cancellation of your flight"):
		return StatusCancelled, "Cancelled"
	case strings.Contains(l, "delayed") || strings.Contains(l, "new departure time") || strings.Contains(l, "delay"):
		return FlightDelayed, "Delayed"
	case strings.Contains(l, "gate change") || strings.Contains(l, "now departs from gate") || strings.Contains(l, "new gate"):
		return "", "Gate change"
	case strings.Contains(l, "now boarding") || strings.Contains(l, "boarding has started") || strings.Contains(l, "is boarding"):
		return FlightBoarding, "Boarding"
	case strings.Contains(l, "check-in is open") || strings.Contains(l, "check in now") || strings.Contains(l, "open for check-in") ||
		strings.Contains(l, "time to check in"):
		return "", "Check-in open"
	}
	return "", ""
}

func flightWordNear(text string) bool {
	l := strings.ToLower(text)
	return strings.Contains(l, "flight") || strings.Contains(l, "boarding") || strings.Contains(l, "itinerary") || strings.Contains(l, "depart")
}

func isEmail(in *Input) bool { return in.Network != "gmessages" }

func hasDigit(s string) bool { return strings.ContainsAny(s, "0123456789") }
func hasLetter(s string) bool {
	return strings.ContainsAny(strings.ToUpper(s), "ABCDEFGHIJKLMNOPQRSTUVWXYZ")
}

func atoi(s string) int {
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			break
		}
		n = n*10 + int(r-'0')
	}
	return n
}

func firstChars(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// subjectOrder is the order number a subject names bare ("order 1180012345"), "" without one.
func subjectOrder(subject string) string {
	if m := subjectOrderRe.FindStringSubmatch(subject); m != nil {
		return m[1]
	}
	return ""
}

// withoutOrder drops the parcels whose number is one of the email's order numbers.
func withoutOrder(parcels []Parcel, orders ...string) []Parcel {
	var out []Parcel
	for _, p := range parcels {
		n, skip := refNumber(p.Number), false
		for _, o := range orders {
			if o != "" && refNumber(o) == n {
				skip = true
			}
		}
		if !skip {
			out = append(out, p)
		}
	}
	return out
}
