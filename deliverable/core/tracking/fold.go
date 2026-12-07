package tracking

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// Evidence is one source's finding at its time, for folding.
type Evidence struct {
	TS      int64
	Finding Finding
}

// Fold builds the status card from the authenticated evidence in time order (tracking.md "Status
// card"): later facts replace earlier ones field by field, lists are united, and a delivery's
// stage never moves backwards except to show an exception until a later stage arrives.
func Fold(ev []Evidence) Details {
	ev, marked := withoutOverriddenMarks(ev)
	var d Details
	bestRank, bestTS := -1, int64(0)
	var lastStatus string
	var lastStatusTS int64
	for _, e := range ev {
		f := e.Finding.Details
		if d.Kind == "" {
			d.Kind = f.Kind
		}
		over := func(dst *string, v string) {
			if v != "" {
				*dst = v
			}
		}
		over(&d.Store, f.Store)
		over(&d.StoreKey, f.StoreKey)
		over(&d.Item, f.Item)
		if f.MoreItems > 0 {
			d.MoreItems = f.MoreItems
		}
		over(&d.Order, f.Order)
		d.Parcels = unionParcels(d.Parcels, f.Parcels)
		if f.ExpectedTS > 0 {
			d.ExpectedTS, d.ExpectedEnd = f.ExpectedTS, f.ExpectedEnd
			d.ExpectedDate, d.ExpectedEndDate, d.ExpectedWindow = f.ExpectedDate, f.ExpectedEndDate, f.ExpectedWindow
		}
		if f.DeliveredTS > 0 {
			d.DeliveredTS = f.DeliveredTS
		}
		over(&d.Airline, f.Airline)
		over(&d.AirlineName, f.AirlineName)
		over(&d.Number, f.Number)
		over(&d.Date, f.Date)
		if f.From.Gate != "" && d.From.Gate != "" && !strings.EqualFold(f.From.Gate, d.From.Gate) {
			d.GateChanged = true
		}
		overPlace(&d.From, f.From)
		overPlace(&d.To, f.To)
		overTimes(&d.Depart, f.Depart)
		overTimes(&d.Arrive, f.Arrive)
		if f.DelayMin != 0 || e.Finding.Method == "service" {
			d.DelayMin = f.DelayMin
		}
		over(&d.PNR, f.PNR)
		d.Passengers = unionStrings(d.Passengers, f.Passengers)
		d.Seats = unionStrings(d.Seats, f.Seats)
		over(&d.Baggage, f.Baggage)
		over(&d.BoardingGroup, f.BoardingGroup)
		over(&d.CheckinURL, f.CheckinURL)
		over(&d.ManageURL, f.ManageURL)
		over(&d.TicketToken, f.TicketToken)
		over(&d.Name, f.Name)
		over(&d.Company, f.Company)
		over(&d.Address, f.Address)
		over(&d.Fare, f.Fare)
		over(&d.Total, f.Total)
		over(&d.Refund, f.Refund)
		over(&d.Payment, f.Payment)
		if f.ReturnBy > 0 {
			d.ReturnBy = f.ReturnBy
		}
		d.Food = d.Food || f.Food
		for _, it := range f.Items {
			found := false
			for _, o := range d.Items {
				if strings.EqualFold(o.Name, it.Name) {
					found = true
				}
			}
			if !found {
				d.Items = append(d.Items, it)
			}
		}
		over(&d.Driver, f.Driver)
		over(&d.Confirmation, f.Confirmation)
		overTimes(&d.Start, f.Start)
		overTimes(&d.End, f.End)
		if f.PartySize > 0 {
			d.PartySize = f.PartySize
		}
		if f.Status != "" && d.Kind == KindOrder {
			if r := orderRanks[f.Status]; r >= orderRanks[d.Status] {
				d.Status = f.Status
			}
			// The newest delivery notice is the current parcel's stage, even after an earlier box
			// was delivered (tracking.md "What gets one").
			if (StageRank(f.Status) >= 0 || f.Status == StageException) && e.TS >= d.ParcelStageTS {
				d.ParcelStage, d.ParcelStageTS = f.Status, e.TS
			}
		}
		if f.Status != "" && d.Kind != KindOrder {
			if r := StageRank(f.Status); d.Kind == KindDelivery && r >= 0 {
				if r >= bestRank {
					bestRank, bestTS = r, e.TS
					d.Status = f.Status
				}
			}
			lastStatus, lastStatusTS = f.Status, e.TS
		}
	}
	switch d.Kind {
	case KindOrder:
		if d.Status == "" {
			d.Status = StageOrdered
		}
		if d.Status == StageDelivered && d.DeliveredTS == 0 {
			d.DeliveredTS = lastStatusTS
		}
	case KindDelivery:
		switch {
		case d.Status == StageDelivered:
		case lastStatus == StageException || lastStatus == StatusCancelled:
			if lastStatusTS >= bestTS {
				d.Status = lastStatus
			}
		}
		if d.Status == "" {
			d.Status = StageOrdered
		}
		if d.Status == StageDelivered && d.DeliveredTS == 0 {
			d.DeliveredTS = bestTS
		}
		if d.Status == StageDelivered && marked && !deliveredByMessage(ev) {
			d.MarkedDelivered = true
		}
	default:
		if lastStatus != "" {
			d.Status = lastStatus
		}
		if d.Status == "" {
			d.Status = StatusConfirmed
			if d.Kind == KindFlight || d.Kind == KindTrain || d.Kind == KindBus {
				d.Status = FlightScheduled
			}
		}
	}
	if d.Date == "" && d.Depart.Local != "" {
		d.Date = datePart(d.Depart.Local)
	}
	return d
}

func overPlace(d *Place, p Place) {
	if p.Code != "" {
		d.Code = p.Code
	}
	if p.Name != "" {
		d.Name = p.Name
	}
	if p.Terminal != "" {
		d.Terminal = p.Terminal
	}
	if p.Gate != "" {
		d.Gate = p.Gate
	}
}

func overTimes(d *Times, t Times) {
	if t.Local != "" && (len(t.Local) > 10 || len(d.Local) <= 10) {
		d.Local, d.TS, d.ZoneKnown = t.Local, t.TS, t.ZoneKnown
	}
	if t.EstLocal != "" || t.EstTS > 0 {
		d.EstLocal, d.EstTS = t.EstLocal, t.EstTS
	}
	if t.ActLocal != "" || t.ActTS > 0 {
		d.ActLocal, d.ActTS = t.ActLocal, t.ActTS
	}
}

func unionParcels(a, b []Parcel) []Parcel {
	for _, p := range b {
		found := false
		for i := range a {
			if normNumber(a[i].Number) == normNumber(p.Number) {
				if a[i].Carrier == "" {
					a[i].Carrier = p.Carrier
				}
				found = true
			}
		}
		if !found {
			a = append(a, p)
		}
	}
	return a
}

func unionStrings(a, b []string) []string {
	for _, s := range b {
		found := false
		for _, o := range a {
			if strings.EqualFold(o, s) {
				found = true
			}
		}
		if !found {
			a = append(a, s)
		}
	}
	return a
}

// Title is a tracking chat's title (tracking.md "Titles").
func Title(d *Details) string {
	switch d.Kind {
	case KindDelivery:
		store := d.Store
		if store == "" && len(d.Parcels) > 0 {
			if c := CarrierByID(d.Parcels[0].Carrier); c != nil {
				store = c.Name
			}
		}
		what := cut(d.Item, 40)
		if what == "" && d.Order != "" {
			what = "Order " + d.Order
		}
		if what == "" && len(d.Parcels) > 0 {
			what = d.Parcels[0].Number
		}
		switch {
		case store != "" && what != "":
			return "📦 " + store + ": " + what
		case store != "":
			return "📦 " + store
		case what != "":
			return "📦 " + what
		}
		return "📦 Delivery"
	case KindFlight:
		t := "✈️ " + strings.TrimSpace(d.Airline+" "+d.Number)
		if d.From.Code != "" && d.To.Code != "" {
			t += " " + d.From.Code + "→" + d.To.Code
		}
		if day := DayLabel(firstNonEmpty(d.Depart.Local, d.Date)); day != "" {
			t += " · " + day
		}
		return t
	case KindLodging:
		return withDay("🏨 "+firstNonEmpty(d.Name, "Hotel"), RangeLabel(d.Start.Local, d.End.Local))
	case KindCar:
		return withDay("🚗 "+firstNonEmpty(d.Company, d.Name, "Car rental"), DayLabel(d.Start.Local))
	case KindTrain, KindBus:
		icon := "🚆 "
		if d.Kind == KindBus {
			icon = "🚌 "
		}
		t := icon + strings.TrimSpace(firstNonEmpty(d.Number, d.Company, "Trip"))
		if d.From.Name != "" && d.To.Name != "" {
			t += " " + cut(d.From.Name, 20) + "→" + cut(d.To.Name, 20)
		}
		return withDay(t, DayLabel(d.Depart.Local))
	case KindEvent:
		return withDay("🎟️ "+firstNonEmpty(cut(d.Name, 50), "Event"), DayLabel(d.Start.Local))
	case KindRestaurant:
		return withDay("🍽️ "+firstNonEmpty(d.Name, "Restaurant"), TimeLabel(d.Start.Local))
	case KindOrder:
		what := cut(d.Item, 40)
		if what == "" && d.Order != "" {
			what = "Order " + d.Order
		}
		return strings.TrimSpace("🛍️ " + strings.Trim(firstNonEmpty(d.Store, "Order")+": "+what, ": "))
	case KindPriceWatch:
		return "🏷️ " + firstNonEmpty(cut(d.Name, 50), "Price watch")
	case KindListing:
		t := "💬 " + firstNonEmpty(d.Company, "Marketplace") + ": " + firstNonEmpty(cut(d.Name, 40), "Listing")
		if len(d.Passengers) > 0 && d.Passengers[0] != "" {
			t += " · " + d.Passengers[0]
		}
		return t
	case KindRide:
		t := withDay("🚕 "+firstNonEmpty(d.Company, "Ride"), TimeLabel(d.Start.Local))
		if route := RideRoute(d); route != "" {
			t += " · " + route
		}
		return t
	}
	return "Booking"
}

func withDay(t, day string) string {
	if day == "" {
		return t
	}
	return t + " · " + day
}

func cut(s string, n int) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:n-1])) + "…"
}

// Window is a tracked thing's time span, for trips, archiving and backfill: departure to arrival,
// stay, rental, event or expected delivery. Zeroes when unknown.
func Window(d *Details) (start, end int64) {
	switch d.Kind {
	case KindFlight, KindTrain, KindBus:
		start, end = d.Depart.TS, d.Arrive.TS
		if d.Depart.EstTS > 0 {
			start = d.Depart.EstTS
		}
		if d.Arrive.EstTS > 0 {
			end = d.Arrive.EstTS
		}
		if d.Arrive.ActTS > 0 {
			end = d.Arrive.ActTS
		}
	case KindDelivery:
		start, end = d.ExpectedTS, d.ExpectedEnd
	default:
		start, end = d.Start.TS, d.End.TS
		if d.Kind == KindRestaurant && start > 0 && end == 0 {
			end = start + int64(3*time.Hour/time.Millisecond)
		}
	}
	if start == 0 && d.Date != "" && (d.Kind == KindFlight || d.Kind == KindTrain || d.Kind == KindBus) {
		// Only the day is known: the whole day counts, so an upcoming flight is never "past".
		if t, err := time.Parse("2006-01-02", d.Date); err == nil {
			start, end = t.UnixMilli(), t.Add(36*time.Hour).UnixMilli()
		}
	}
	if end == 0 && start > 0 {
		end = start
		if d.Kind == KindFlight || d.Kind == KindEvent {
			end = start + int64(12*time.Hour/time.Millisecond)
		}
	}
	return start, end
}

// DelayText is "+35 min".
func DelayText(min int) string {
	switch {
	case min > 0:
		return fmt.Sprintf("+%d min", min)
	case min < 0:
		return fmt.Sprintf("%d min", min)
	}
	return ""
}

// Settle gives a trip that is over its final status (tracking.md "Past trips"): a flight that has
// not reported landing is Landed after its arrival, or Departed when only its departure is known;
// a stay, rental, event or booking is Completed. Cancelled stays cancelled; deliveries are left, and
// so are orders, price watches and listings, whose status comes only from their emails (shopping.md).
func Settle(d *Details, now time.Time) {
	switch d.Kind {
	case KindDelivery, KindOrder, KindPriceWatch, KindListing:
		return
	}
	if d.Status == StatusCancelled {
		return
	}
	start, end := Window(d)
	n := now.UnixMilli()
	switch d.Kind {
	case KindFlight, KindTrain, KindBus:
		switch {
		case d.Status == FlightLanded:
		case d.Arrive.TS > 0 && d.Arrive.TS < n:
			d.Status = FlightLanded
		case d.Arrive.TS == 0 && start > 0 && end < n:
			d.Status = FlightDeparted
		}
	default:
		if end > 0 && end < n {
			d.Status = StatusCompleted
		}
	}
}

// TripTitle names a trip by where it went and when: "Trip to Vienna, Aug 2026". The destination is
// where the longest stop was made (a round trip's turning point), or the last arrival of a one-way
// trip, or the stay's name; the month is the trip's first departure.
func TripTitle(legs []Details, loc *time.Location) string {
	if loc == nil {
		loc = time.Local
	}
	var flights []Details
	var stay string
	var first int64
	for _, d := range legs {
		s, _ := Window(&d)
		if s > 0 && (first == 0 || s < first) {
			first = s
		}
		switch d.Kind {
		case KindFlight, KindTrain, KindBus:
			flights = append(flights, d)
		case KindLodging:
			if stay == "" {
				stay = d.Name
			}
		}
	}
	for i := 1; i < len(flights); i++ {
		for j := i; j > 0; j-- {
			a, _ := Window(&flights[j-1])
			b, _ := Window(&flights[j])
			if b < a {
				flights[j-1], flights[j] = flights[j], flights[j-1]
			}
		}
	}
	dest := ""
	if len(flights) > 0 {
		best, bestGap := len(flights)-1, int64(-1)
		for i := 0; i+1 < len(flights); i++ {
			_, end := Window(&flights[i])
			next, _ := Window(&flights[i+1])
			if gap := next - end; gap > bestGap {
				best, bestGap = i, gap
			}
		}
		if bestGap < int64(24*time.Hour/time.Millisecond) {
			best = len(flights) - 1
		}
		to := flights[best].To
		dest = firstNonEmpty(AirportCity(to.Code), to.Name, to.Code)
	}
	if dest == "" {
		dest = stay
	}
	t := "Trip"
	if dest != "" {
		t += " to " + dest
	}
	if first > 0 {
		t += ", " + time.UnixMilli(first).In(loc).Format("Jan 2006")
	}
	return t
}

// RideRoute is a ride's pick-up and drop-off, shortened: "Example St → Toronto Pearson".
func RideRoute(d *Details) string {
	short := func(p Place) string {
		if c := AirportName(p.Code); c != "" {
			return c
		}
		n := p.Name
		if i := strings.Index(n, ","); i > 0 {
			n = n[:i]
		}
		return cut(n, 24)
	}
	a, b := short(d.From), short(d.To)
	switch {
	case a != "" && b != "":
		return a + " → " + b
	case a != "":
		return a
	}
	return b
}

// withoutOverriddenMarks drops the user's Mark delivered when a real status came after it: a later
// email, text or service status replaces it, even one before Delivered (tracking.md "Delivery").
// marked reports whether a mark is left.
func withoutOverriddenMarks(ev []Evidence) (out []Evidence, marked bool) {
	lastReal := int64(-1)
	for _, e := range ev {
		if e.Finding.Method != MethodUser && e.Finding.Status != "" && e.TS > lastReal {
			lastReal = e.TS
		}
	}
	out = make([]Evidence, 0, len(ev))
	for _, e := range ev {
		if e.Finding.Method == MethodUser {
			if e.TS < lastReal {
				continue
			}
			marked = true
		}
		out = append(out, e)
	}
	return out, marked
}

// deliveredByMessage reports whether a real source says the parcel was delivered.
func deliveredByMessage(ev []Evidence) bool {
	for _, e := range ev {
		if e.Finding.Method != MethodUser && e.Finding.Status == StageDelivered {
			return true
		}
	}
	return false
}
