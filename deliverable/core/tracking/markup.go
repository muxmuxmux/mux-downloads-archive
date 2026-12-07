package tracking

import (
	"strconv"
	"strings"
	"time"
)

// fromMarkup turns schema.org items into findings (tracking.md "Structured markup").
func fromMarkup(items []map[string]any, in *Input) []Finding {
	var out []Finding
	for _, m := range items {
		switch {
		case isType(m, "ParcelDelivery"):
			out = append(out, parcelFinding(m, nil, in))
		case isType(m, "Order"):
			out = append(out, orderFindings(m, in)...)
		case isType(m, "FlightReservation"):
			if f, ok := flightFinding(m, in); ok {
				out = append(out, f)
			}
		case isType(m, "LodgingReservation"):
			out = append(out, lodgingFinding(m, in))
		case isType(m, "RentalCarReservation"):
			out = append(out, carFinding(m, in))
		case isType(m, "TrainReservation", "BusReservation"):
			out = append(out, transitFinding(m, in))
		case isType(m, "EventReservation"):
			out = append(out, eventFinding(m, in))
		case isType(m, "FoodEstablishmentReservation"):
			out = append(out, restaurantFinding(m, in))
		case isType(m, "TaxiReservation"):
			out = append(out, taxiFinding(m, in))
		}
	}
	var kept []Finding
	for _, f := range out {
		if len(f.Keys()) > 0 {
			kept = append(kept, f)
		}
	}
	return kept
}

// orderStatus maps schema.org order statuses to stages.
func orderStatus(s string) string {
	switch typeName(s) {
	case "OrderProcessing", "OrderPaymentDue":
		return StageOrdered
	case "OrderInTransit":
		return StageInTransit
	case "OrderPickupAvailable":
		return StagePickup
	case "OrderDelivered":
		return StageDelivered
	case "OrderProblem", "OrderReturned":
		return StageException
	case "OrderCancelled":
		return StatusCancelled
	}
	return ""
}

func storeOf(in *Input, merchant string) (name, key string) {
	if s := storeOfDomain(in.Domain); s != nil {
		return s.Name, s.Key
	}
	if merchant != "" {
		return merchant, foldKey(merchant)
	}
	if in.Domain != "" {
		if c := carrierOfDomain(in.Domain); c != nil {
			return "", ""
		}
		return cleanSender(in.FromName, in.Domain), senderStoreKey(in.FromName, in.Domain)
	}
	return "", ""
}

func parcelFinding(m map[string]any, order map[string]any, in *Input) Finding {
	f := Finding{Method: MethodMarkup}
	f.Kind = KindDelivery
	if order == nil {
		order = obj(m, "partOfOrder")
	}
	merchant := str(order, "merchant", "seller", "broker")
	f.Store, f.StoreKey = storeOf(in, merchant)
	f.Order = str(order, "orderNumber", "confirmationNumber")
	if n := str(m, "trackingNumber"); n != "" {
		carrier := ""
		if c := CarrierByName(str(m, "carrier", "provider")); c != nil {
			carrier = c.ID
		} else if ps := findParcels(n, ""); len(ps) == 1 {
			carrier = ps[0].Carrier
		}
		f.Parcels = []Parcel{{Carrier: carrier, Number: normNumber(n)}}
	}
	for _, it := range objs(m, "itemShipped") {
		if name := str(it, "name"); name != "" {
			if f.Item == "" {
				f.Item = name
			} else {
				f.MoreItems++
			}
		}
	}
	if f.Item == "" {
		f.Item = str(m, "itemShipped")
	}
	f.Status = orderStatus(str(order, "orderStatus"))
	if s := deliveryEvent(m); s != "" {
		f.Status = s
	}
	if f.Status == "" && len(f.Parcels) > 0 {
		f.Status = StageShipped
	}
	if t := parseISO(str(m, "expectedArrivalUntil"), nil, in.Zone); t.TS > 0 {
		f.ExpectedEnd, f.ExpectedEndDate = t.TS, DeliveryCivilDate(t.Local)
	}
	if t := parseISO(str(m, "expectedArrivalFrom"), nil, in.Zone); t.TS > 0 {
		f.ExpectedTS, f.ExpectedDate = t.TS, DeliveryCivilDate(t.Local)
		f.ExpectedWindow = f.ExpectedEnd > f.ExpectedTS && f.ExpectedDate == "" && f.ExpectedEndDate == ""
	} else if f.ExpectedEnd > 0 {
		f.ExpectedTS, f.ExpectedEnd = f.ExpectedEnd, 0
		f.ExpectedDate, f.ExpectedEndDate = f.ExpectedEndDate, ""
	}
	if f.Status == StageDelivered {
		f.DeliveredTS = in.TS.UnixMilli()
	}
	return f
}

// deliveryEvent reads a ParcelDelivery's deliveryStatus (a DeliveryEvent or a status name).
func deliveryEvent(m map[string]any) string {
	s := strings.ToLower(str(m, "deliveryStatus"))
	if ev := obj(m, "deliveryStatus"); ev != nil {
		s = strings.ToLower(str(ev, "name", "description", "eventStatus"))
	}
	if s == "" {
		return ""
	}
	if st := orderStatus(s); st != "" {
		return st
	}
	return stageOfText(s)
}

func orderFindings(m map[string]any, in *Input) []Finding {
	deliveries := objs(m, "orderDelivery")
	var out []Finding
	for _, d := range deliveries {
		f := parcelFinding(d, m, in)
		if f.Status == "" || f.Status == StageShipped && len(f.Parcels) == 0 {
			if s := orderStatus(str(m, "orderStatus")); s != "" {
				f.Status = s
			}
		}
		if f.Item == "" {
			f.Item, f.MoreItems = offerItems(m)
		}
		// A parcel needs its tracking number; the order holds the rest (shopping.md "Orders").
		if len(f.Parcels) > 0 {
			out = append(out, f)
		}
	}
	o := Finding{Method: MethodMarkup}
	o.Kind = KindOrder
	o.Store, o.StoreKey = storeOf(in, str(m, "merchant", "seller", "broker"))
	if s := shopOfDomain(in.Domain); s != nil {
		o.Food = s.Food
	}
	o.Order = str(m, "orderNumber", "confirmationNumber")
	o.Status = orderStatus(str(m, "orderStatus"))
	if o.Status == "" {
		o.Status = StageOrdered
	}
	o.Item, o.MoreItems = offerItems(m)
	for _, of := range objs(m, "acceptedOffer") {
		name := str(obj(of, "itemOffered"), "name")
		qty := 0
		if q := obj(of, "eligibleQuantity"); q != nil {
			qty, _ = strconv.Atoi(str(q, "value"))
		}
		if q, err := strconv.Atoi(str(of, "orderQuantity")); err == nil {
			qty = q
		}
		if name != "" {
			o.Items = append(o.Items, OrderItem{Name: name, Qty: qty})
		}
	}
	price, cur := str(m, "price"), str(m, "priceCurrency")
	if p := obj(m, "totalPaymentDue"); p != nil {
		price, cur = firstNonEmpty(str(p, "price"), str(p, "value")), firstNonEmpty(str(p, "priceCurrency"), str(p, "currency"), cur)
	}
	if price != "" {
		o.Total = currencySymbol(cur) + price
	}
	if t := parseISO(str(m, "orderDate"), nil, in.Zone); t.TS > 0 {
		o.Start = t
	} else {
		o.Start = atLocal(in.TS, nil, in.Zone)
	}
	if o.Order != "" {
		out = append(out, o)
	}
	return out
}

func currencySymbol(c string) string {
	switch strings.ToUpper(c) {
	case "CAD":
		return "CA$"
	case "USD":
		return "US$"
	case "EUR":
		return "€"
	case "GBP":
		return "£"
	case "":
		return ""
	}
	return strings.ToUpper(c) + " "
}

func offerItems(m map[string]any) (string, int) {
	first, more := "", 0
	for _, o := range objs(m, "acceptedOffer") {
		name := str(obj(o, "itemOffered"), "name")
		if name == "" {
			continue
		}
		if first == "" {
			first = name
		} else {
			more++
		}
	}
	return first, more
}

func flightFinding(m map[string]any, in *Input) (Finding, bool) {
	f := Finding{Method: MethodMarkup}
	f.Kind = KindFlight
	fl := obj(m, "reservationFor")
	if fl == nil {
		return f, false
	}
	al := obj(fl, "airline")
	code := strings.ToUpper(str(al, "iataCode"))
	num := str(fl, "flightNumber")
	if code == "" {
		if a := AirlineByName(str(al, "name")); a != nil {
			code = a.Code
		}
	}
	// "AC856" in flightNumber.
	if mm := flightNumRe.FindStringSubmatch(strings.ToUpper(num)); mm != nil && (code == "" || mm[1] == code) {
		code, num = mm[1], mm[2]
	}
	num = strings.TrimLeft(strings.TrimSpace(num), "0")
	f.Airline, f.Number = code, num
	f.AirlineName = str(al, "name")
	if a := AirlineByCode(code); a != nil && f.AirlineName == "" {
		f.AirlineName = a.Name
	}
	dep, arr := obj(fl, "departureAirport"), obj(fl, "arrivalAirport")
	f.From = Place{Code: strings.ToUpper(str(dep, "iataCode")), Name: str(dep, "name"), Terminal: str(fl, "departureTerminal"), Gate: str(fl, "departureGate")}
	f.To = Place{Code: strings.ToUpper(str(arr, "iataCode")), Name: str(arr, "name"), Terminal: str(fl, "arrivalTerminal"), Gate: str(fl, "arrivalGate")}
	f.Depart = parseISO(str(fl, "departureTime"), AirportZone(f.From.Code), in.Zone)
	f.Arrive = parseISO(str(fl, "arrivalTime"), AirportZone(f.To.Code), in.Zone)
	f.Date = datePart(f.Depart.Local)
	f.PNR = strings.ToUpper(str(m, "reservationNumber"))
	if n := str(obj(m, "underName"), "name"); n != "" {
		f.Passengers = []string{n}
	}
	if s := str(m, "airplaneSeat"); s != "" {
		f.Seats = []string{s}
	}
	f.BoardingGroup = str(m, "boardingGroup")
	f.TicketToken = str(m, "ticketToken")
	f.CheckinURL = safeLink(in, str(m, "checkinUrl"), code)
	if f.CheckinURL == "" {
		for _, a := range objs(m, "potentialAction") {
			if isType(a, "CheckInAction") {
				f.CheckinURL = safeLink(in, actionURL(a), code)
			}
		}
	}
	f.ManageURL = safeLink(in, firstNonEmpty(str(m, "modifyReservationUrl"), str(m, "url")), code)
	if strings.Contains(str(m, "reservationStatus"), "Cancelled") {
		f.Status = StatusCancelled
	} else {
		f.Status = FlightScheduled
	}
	return f, f.Airline != "" && f.Number != "" && f.Date != "" || f.PNR != ""
}

func actionURL(a map[string]any) string {
	if t := obj(a, "target"); t != nil {
		if u := str(t, "urlTemplate", "url"); u != "" {
			return u
		}
	}
	return str(a, "target", "url")
}

func lodgingFinding(m map[string]any, in *Input) Finding {
	f := reservationBase(m, KindLodging)
	h := obj(m, "reservationFor")
	f.Name = str(h, "name")
	f.Address = address(h)
	f.Start = parseISO(str(m, "checkinTime", "checkinDate"), nil, in.Zone)
	f.End = parseISO(str(m, "checkoutTime", "checkoutDate"), nil, in.Zone)
	f.ManageURL = safeLink(in, str(m, "modifyReservationUrl", "url"), "")
	return f
}

func carFinding(m map[string]any, in *Input) Finding {
	f := reservationBase(m, KindCar)
	car := obj(m, "reservationFor")
	f.Company = str(obj(car, "rentalCompany"), "name")
	if f.Company == "" {
		f.Company = str(m, "provider")
	}
	f.Name = strings.TrimSpace(strings.Join([]string{str(car, "name"), str(car, "model")}, " "))
	if f.Name == "" {
		f.Name = str(car, "brand")
	}
	pick, drop := obj(m, "pickupLocation"), obj(m, "dropoffLocation")
	f.From = Place{Code: strings.ToUpper(str(pick, "iataCode")), Name: firstNonEmpty(str(pick, "name"), address(pick))}
	f.To = Place{Code: strings.ToUpper(str(drop, "iataCode")), Name: firstNonEmpty(str(drop, "name"), address(drop))}
	f.Start = parseISO(str(m, "pickupTime"), AirportZone(f.From.Code), in.Zone)
	f.End = parseISO(str(m, "dropoffTime"), AirportZone(f.To.Code), in.Zone)
	f.ManageURL = safeLink(in, str(m, "modifyReservationUrl", "url"), "")
	return f
}

func transitFinding(m map[string]any, in *Input) Finding {
	kind := KindTrain
	if isType(m, "BusReservation") {
		kind = KindBus
	}
	f := reservationBase(m, kind)
	t := obj(m, "reservationFor")
	f.Number = firstNonEmpty(str(t, "trainNumber", "busNumber"), str(t, "name"))
	f.Company = str(t, "provider", "busCompany")
	dep := firstObj(t, "departureStation", "departureBusStop")
	arr := firstObj(t, "arrivalStation", "arrivalBusStop")
	f.From = Place{Name: str(dep, "name"), Gate: str(t, "departurePlatform")}
	f.To = Place{Name: str(arr, "name"), Gate: str(t, "arrivalPlatform")}
	f.Depart = parseISO(str(t, "departureTime"), nil, in.Zone)
	f.Arrive = parseISO(str(t, "arrivalTime"), nil, in.Zone)
	f.Start, f.End = f.Depart, f.Arrive
	f.Date = datePart(f.Depart.Local)
	if tk := obj(m, "reservedTicket"); tk != nil {
		if f.TicketToken == "" {
			f.TicketToken = str(tk, "ticketToken")
		}
		if s := obj(tk, "ticketedSeat"); s != nil {
			seat := strings.TrimSpace(strings.Join([]string{str(s, "seatSection"), str(s, "seatRow"), str(s, "seatNumber")}, " "))
			if seat != "" {
				f.Seats = []string{seat}
			}
		}
	}
	return f
}

func eventFinding(m map[string]any, in *Input) Finding {
	f := reservationBase(m, KindEvent)
	ev := obj(m, "reservationFor")
	f.Name = str(ev, "name")
	loc := obj(ev, "location")
	f.Address = firstNonEmpty(str(loc, "name"), address(loc))
	f.Start = parseISO(str(ev, "startDate"), nil, in.Zone)
	f.End = parseISO(str(ev, "endDate"), nil, in.Zone)
	if tk := obj(m, "reservedTicket"); tk != nil && f.TicketToken == "" {
		f.TicketToken = str(tk, "ticketToken")
	}
	return f
}

func restaurantFinding(m map[string]any, in *Input) Finding {
	f := reservationBase(m, KindRestaurant)
	r := obj(m, "reservationFor")
	f.Name = str(r, "name")
	f.Address = address(r)
	f.Start = parseISO(str(m, "startTime", "startDate"), nil, in.Zone)
	if n, err := strconv.Atoi(str(m, "partySize")); err == nil {
		f.PartySize = n
	}
	return f
}

func reservationBase(m map[string]any, kind string) Finding {
	f := Finding{Method: MethodMarkup}
	f.Kind = kind
	f.Confirmation = strings.ToUpper(str(m, "reservationNumber"))
	f.TicketToken = str(m, "ticketToken")
	if n := str(obj(m, "underName"), "name"); n != "" {
		f.Passengers = []string{n}
	}
	if strings.Contains(str(m, "reservationStatus"), "Cancelled") {
		f.Status = StatusCancelled
	} else {
		f.Status = StatusConfirmed
	}
	return f
}

func address(m map[string]any) string {
	a := obj(m, "address")
	if a == nil {
		return ""
	}
	if s, ok := m["address"].(string); ok {
		return strings.TrimSpace(s)
	}
	var parts []string
	for _, k := range []string{"streetAddress", "addressLocality", "addressRegion"} {
		if v := str(a, k); v != "" {
			parts = append(parts, v)
		}
	}
	if len(parts) == 0 {
		return str(a, "name")
	}
	return strings.Join(parts, ", ")
}

func firstObj(m map[string]any, keys ...string) map[string]any {
	for _, k := range keys {
		if o := obj(m, k); o != nil {
			return o
		}
	}
	return nil
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

// safeLink keeps a link from an email only when its host is the authenticated sender's domain or
// the airline's own domain (tracking.md "The authentication gate").
func safeLink(in *Input, link, airline string) string {
	link = strings.TrimSpace(link)
	if !strings.HasPrefix(link, "https://") || in.Domain == "" {
		return ""
	}
	host := link[len("https://"):]
	if i := strings.IndexAny(host, "/?#"); i >= 0 {
		host = host[:i]
	}
	if i := strings.LastIndex(host, "@"); i >= 0 {
		return ""
	}
	if i := strings.Index(host, ":"); i >= 0 {
		host = host[:i]
	}
	if domainIs(host, RegistrableDomain(in.Domain)) {
		return link
	}
	if a := AirlineByCode(airline); a != nil {
		for _, d := range a.Domains {
			if domainIs(host, d) {
				return link
			}
		}
	}
	return ""
}

// cleanSender names a store from the sender's display name, or its domain.
func cleanSender(name, domain string) string {
	n := strings.TrimSpace(name)
	low := strings.ToLower(n)
	for _, junk := range []string{"no-reply", "noreply", "do not reply", "donotreply", "notifications", "orders", "order updates", "shipping", "customer service", "support"} {
		if low == junk {
			n = ""
		}
	}
	for _, sep := range []string{" Orders", " Order Updates", " Shipping", " Notifications", " Customer Service", " - ", " | ", " via "} {
		if i := strings.Index(n, sep); i > 0 {
			n = n[:i]
		}
	}
	n = strings.Trim(n, " \"'.,")
	if n == "" || strings.Contains(n, "@") {
		l := domainLabel(domain)
		if l == "" {
			return ""
		}
		return strings.ToUpper(l[:1]) + l[1:]
	}
	return n
}

var _ = time.Second

func taxiFinding(m map[string]any, in *Input) Finding {
	f := reservationBase(m, KindRide)
	f.Company = firstNonEmpty(str(obj(m, "provider"), "name"), str(obj(m, "reservationFor"), "provider"), "Taxi")
	pick := obj(m, "pickupLocation")
	f.From = Place{Code: strings.ToUpper(str(pick, "iataCode")), Name: firstNonEmpty(str(pick, "name"), address(pick))}
	f.Start = parseISO(str(m, "pickupTime"), AirportZone(f.From.Code), in.Zone)
	if f.Status == StatusConfirmed {
		f.Status = RideScheduled
	}
	f.Confirmation = str(m, "reservationNumber")
	return f
}
