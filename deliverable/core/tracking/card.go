package tracking

import (
	"strconv"
	"strings"
	"time"
)

// Card is the status card as the app shows it (tracking.md "Status card"; the tracking.card
// answer). The core words every label so the app only lays it out.
type Card struct {
	ConversationID int64         `json:"conversation_id"`
	Kind           string        `json:"kind"`
	Title          string        `json:"title"`
	Status         string        `json:"status"`
	StatusLabel    string        `json:"status_label"`
	Tone           string        `json:"tone"`
	Stages         []string      `json:"stages"`
	Stage          int           `json:"stage"`
	Rows           []CardRow     `json:"rows"`
	Links          []CardLink    `json:"links"`
	Segments       []CardSegment `json:"segments"`
	Barcode        *Barcode      `json:"barcode"`
	Trip           []TripLink    `json:"trip"`
	// TripTitle names the trip it is part of ("Trip to Vienna, Aug 2026"), or "".
	TripTitle string `json:"trip_title"`
	// TripConversationID is that trip's own chat, 0 for none.
	TripConversationID int64 `json:"trip_conversation_id"`
	// Legs are a trip card's itinerary rows.
	Legs []TripLeg `json:"legs"`
	// OrderConversationID is a delivery's order chat, 0 for none (shopping.md "Orders").
	OrderConversationID int64 `json:"order_conversation_id"`
	// ReturnBy is an order's return-by instant, ReturnEstimated when it is the store's usual window.
	ReturnBy        int64 `json:"return_by"`
	ReturnEstimated bool  `json:"return_estimated"`
	// ReplyConversationID is the email thread of a seller's or a listing's latest message, where
	// the user can answer by email; 0 for none (shopping.md "Store and marketplace messages").
	ReplyConversationID int64 `json:"reply_conversation_id"`
	// GroupedAutomatically marks a delivery that took in a carrier's notice by weak signals; the
	// card offers Split (tracking.md "Merging").
	GroupedAutomatically bool `json:"grouped_automatically"`
	// Brief is the collapsed card's one line, in parts (tracking.md "Collapsed and expanded").
	Brief      Brief `json:"brief"`
	CanRefresh bool  `json:"can_refresh"`
	// MarkedDelivered is a delivery Delivered only by the user's Mark delivered; CanMarkDelivered
	// offers Mark delivered on an active delivery not yet delivered or cancelled.
	MarkedDelivered  bool   `json:"marked_delivered"`
	CanMarkDelivered bool   `json:"can_mark_delivered"`
	ServiceNote      string `json:"service_note"`
}

// CardRow is one labelled value, with Copy when it is a number or code.
type CardRow struct {
	Label string `json:"label"`
	Value string `json:"value"`
	Copy  bool   `json:"copy"`
}

// CardLink is a button that opens a URL.
type CardLink struct {
	Label string `json:"label"`
	URL   string `json:"url"`
	Kind  string `json:"kind"`
}

// CardSegment is one leg from a place to another.
type CardSegment struct {
	FromCode   string `json:"from_code"`
	FromName   string `json:"from_name"`
	FromDetail string `json:"from_detail"`
	ToCode     string `json:"to_code"`
	ToName     string `json:"to_name"`
	ToDetail   string `json:"to_detail"`
	Depart     string `json:"depart"`
	DepartNote string `json:"depart_note"`
	Arrive     string `json:"arrive"`
	ArriveNote string `json:"arrive_note"`
}

// Barcode is a boarding pass or ticket code to draw.
type Barcode struct {
	Format string `json:"format"`
	Data   string `json:"data"`
}

// Brief is the collapsed card's parts: the app joins lead, status, when and extra per kind, draws
// progress (0 to 1, a delivery's stage) under it and offers Copy and Track beside it.
type Brief struct {
	Lead       string  `json:"lead"`
	Status     string  `json:"status"`
	When       string  `json:"when"`
	Extra      string  `json:"extra"`
	Progress   float64 `json:"progress"`
	CopyValue  string  `json:"copy_value"`
	CopyLabel  string  `json:"copy_label"`
	TrackURL   string  `json:"track_url"`
	TrackLabel string  `json:"track_label"`
	// Flights: the departure and arrival instants (estimated when known), the delay, whether the
	// gate changed and the airline's check-in window, for the collapsed card's chip and progress line.
	DepartTS     int64 `json:"depart_ts,omitempty"`
	ArriveTS     int64 `json:"arrive_ts,omitempty"`
	DelayMin     int   `json:"delay_min,omitempty"`
	GateChanged  bool  `json:"gate_changed,omitempty"`
	CheckinHours int   `json:"checkin_hours,omitempty"`
	// Stage is a delivery's stage on the mini stage graph, -1 off it.
	Stage int `json:"stage"`
}

// TripLeg is one row of a trip's itinerary: a flight, stay or rental, tappable to its own chat.
type TripLeg struct {
	ConversationID int64  `json:"conversation_id"`
	Kind           string `json:"kind"`
	When           string `json:"when"`
	What           string `json:"what"`
	Code           string `json:"code"`
	Status         string `json:"status"`
	Tone           string `json:"tone"`
}

// LegWhen is a leg's time: "Sat 1 Aug 18:00", "1–15 Aug" for a stay, "Sat 1 Aug 10:00 – Sat 15 Aug
// 08:00" for a rental.
func LegWhen(d *Details) string {
	switch d.Kind {
	case KindLodging:
		return RangeLabel(d.Start.Local, d.End.Local)
	case KindCar:
		if d.End.Local != "" {
			return TimeLabel(d.Start.Local) + " – " + TimeLabel(d.End.Local)
		}
		return TimeLabel(d.Start.Local)
	}
	return TimeLabel(firstNonEmpty(d.Depart.Local, d.Date, d.Start.Local))
}

// LegWhat is a leg's route or place: "AC 856 YYZ→LHR", "Hotel Example", "Hertz · Vienna Airport (VIE)".
func LegWhat(d *Details) string {
	switch d.Kind {
	case KindFlight, KindTrain, KindBus:
		t := strings.TrimSpace(d.Airline + " " + d.Number)
		from, to := firstNonEmpty(d.From.Code, d.From.Name), firstNonEmpty(d.To.Code, d.To.Name)
		if from != "" && to != "" {
			t = strings.TrimSpace(t + " " + from + "→" + to)
		}
		return t
	case KindCar:
		place := rentalEndLabel(Times{}, d.From)
		if ret := rentalEndLabel(Times{}, d.To); ret != "" && ret != place {
			place += " → " + ret
		}
		return strings.Trim(d.Company+" · "+place, " ·")
	}
	return firstNonEmpty(d.Name, d.Company, d.Address)
}

// TripLink is another chat of the same trip.
type TripLink struct {
	ConversationID int64  `json:"conversation_id"`
	Title          string `json:"title"`
}

// ParseTicketToken reads a schema.org ticketToken ("qrCode:…", "aztecCode:…", "barcode128:…",
// "pdf417:…"); nil for an unknown prefix.
func ParseTicketToken(tok string) *Barcode {
	prefix, data, ok := strings.Cut(strings.TrimSpace(tok), ":")
	if !ok || data == "" {
		return nil
	}
	switch strings.ToLower(prefix) {
	case "qrcode":
		return &Barcode{"qr", data}
	case "aztecode", "azteccode":
		return &Barcode{"aztec", data}
	case "barcode128":
		return &Barcode{"code128", data}
	case "pdf417":
		return &Barcode{"pdf417", data}
	}
	return nil
}

// StatusOf is a card's status label and tone.
func StatusOf(d *Details) (label, tone string) {
	label = StatusLabel(d.Kind, d.Status)
	switch d.Status {
	case StageDelivered, FlightLanded, StatusCompleted, Refunded:
		tone = "good"
	case StageOutForDelivery, StagePickup, FlightBoarding:
		tone = "good"
	case StageException, StatusCancelled:
		tone = "bad"
	case FlightDelayed, ReturnStarted, ReturnLabel, ReturnReceived, PriceDropped:
		tone = "warn"
	default:
		tone = "neutral"
	}
	if d.Kind == KindFlight {
		switch {
		case d.Status == FlightDelayed || d.Status == FlightScheduled && d.DelayMin >= 15 || d.Status == FlightOnTime && d.DelayMin >= 15:
			label, tone = "Delayed", "warn"
			if d.DelayMin > 0 {
				label += " " + strconv.Itoa(d.DelayMin) + " min"
			}
		case d.Status == FlightOnTime:
			tone = "good"
		}
	}
	if label == "" {
		label = "Tracking"
	}
	return label, tone
}

// BuildCard words the card of folded details.
func BuildCard(convID int64, d *Details, loc *time.Location) *Card {
	if loc == nil {
		loc = time.Local
	}
	c := &Card{ConversationID: convID, Kind: d.Kind, Title: Title(d), Status: d.Status, Stage: -1,
		Stages: []string{}, Rows: []CardRow{}, Links: []CardLink{}, Segments: []CardSegment{}, Trip: []TripLink{}, Legs: []TripLeg{}}
	c.StatusLabel, c.Tone = StatusOf(d)
	c.MarkedDelivered = d.MarkedDelivered
	row := func(label, value string, copy bool) {
		if strings.TrimSpace(value) != "" {
			c.Rows = append(c.Rows, CardRow{label, value, copy})
		}
	}
	switch d.Kind {
	case KindDelivery:
		c.Stages = append(c.Stages, StageLabels...)
		c.Stage = StageRank(d.Status)
		if c.Stage < 0 {
			// An exception or a cancellation shows above the bar at the stage reached before it.
			c.Stage = -1
		}
		var carriers []string
		for _, p := range d.Parcels {
			if cr := CarrierByID(p.Carrier); cr != nil && !contains(carriers, cr.Name) {
				carriers = append(carriers, cr.Name)
			}
		}
		row("Carrier", strings.Join(carriers, ", "), false)
		label := "Tracking number"
		for _, p := range d.Parcels {
			row(label, p.Number, true)
			if u := TrackURL(p.Carrier, p.Number); u != "" {
				name := "carrier"
				if cr := CarrierByID(p.Carrier); cr != nil {
					name = cr.Name
				}
				c.Links = append(c.Links, CardLink{"Track on " + name, u, "track"})
			}
		}
		if d.Status != StageDelivered && d.ExpectedTS > 0 {
			row("Expected", expectedLabel(d.ExpectedTS, d.ExpectedEnd, loc), false)
		}
		if d.DeliveredTS > 0 && d.Status == StageDelivered {
			when := dayOf(d.DeliveredTS, loc)
			if d.MarkedDelivered {
				when += " · marked by you"
			}
			row("Delivered", when, false)
		}
		row("Store", d.Store, false)
		item := d.Item
		if item != "" && d.MoreItems > 0 {
			item += " and " + strconv.Itoa(d.MoreItems) + " more"
		}
		row("Item", item, false)
		row("Order number", d.Order, true)
	case KindFlight, KindTrain, KindBus:
		if d.Kind == KindFlight {
			row("Booking code", d.PNR, true)
			row("Airline", firstNonEmpty(d.AirlineName, d.Airline), false)
			row("Flight", strings.TrimSpace(d.Airline+" "+d.Number), false)
		} else {
			row("Confirmation", firstNonEmpty(d.Confirmation, d.PNR), true)
			row("Operator", d.Company, false)
			row("Number", d.Number, false)
		}
		seg := CardSegment{
			FromCode: d.From.Code, FromName: firstNonEmpty(d.From.Name, AirportName(d.From.Code)), FromDetail: placeDetail(d.From, d.Kind),
			ToCode: d.To.Code, ToName: firstNonEmpty(d.To.Name, AirportName(d.To.Code)), ToDetail: placeDetail(d.To, d.Kind),
			Depart: TimeLabel(firstNonEmpty(d.Depart.Local, d.Date)), Arrive: TimeLabel(d.Arrive.Local),
		}
		seg.DepartNote = timeNote(d.Depart, d.DelayMin)
		seg.ArriveNote = timeNote(d.Arrive, 0)
		c.Segments = append(c.Segments, seg)
		row("Seat", strings.Join(d.Seats, ", "), false)
		row("Passengers", strings.Join(d.Passengers, ", "), false)
		row("Baggage", d.Baggage, false)
		row("Boarding group", d.BoardingGroup, false)
		if d.CheckinURL != "" {
			c.Links = append(c.Links, CardLink{"Check in", d.CheckinURL, "checkin"})
		}
		if d.ManageURL != "" {
			c.Links = append(c.Links, CardLink{"Manage booking", d.ManageURL, "manage"})
		}
	default:
		row("Confirmation", d.Confirmation, true)
		switch d.Kind {
		case KindLodging:
			row("Hotel", d.Name, false)
			row("Address", d.Address, false)
			row("Check-in", TimeLabel(d.Start.Local), false)
			row("Check-out", TimeLabel(d.End.Local), false)
		case KindCar:
			row("Company", d.Company, false)
			row("Car class", d.Name, false)
			row("Pick-up", rentalEndLabel(d.Start, d.From), false)
			row("Return", rentalEndLabel(d.End, d.To), false)
		case KindEvent:
			row("Event", d.Name, false)
			row("Place", d.Address, false)
			row("Starts", TimeLabel(d.Start.Local), false)
		case KindOrder:
			row("Store", d.Store, false)
			row("Order number", d.Order, true)
			row("Ordered", DayLabel(d.Start.Local), false)
			switch d.Status {
			case StageOrdered, StageShipped, StageInTransit, StageOutForDelivery:
				if d.ExpectedTS > 0 {
					row("Expected delivery", orderEstimateLabel(d.ExpectedTS, d.ExpectedEnd, loc), false)
				}
			}
			for _, it := range d.Items {
				v := it.Name
				if it.Qty > 1 {
					v = strconv.Itoa(it.Qty) + " × " + it.Name
				}
				row("Item", v, false)
			}
			if len(d.Items) == 0 {
				row("Item", d.Item, false)
			}
			row("Total", d.Total, false)
			row("Paid with", d.Payment, false)
			row("Refund", d.Refund, false)
		case KindPriceWatch:
			row("Product", d.Name, false)
			row("Price now", d.Total, false)
			row("From", d.Company, false)
		case KindListing:
			row("Site", d.Company, false)
			row("Ad", d.Name, false)
			row("With", strings.Join(d.Passengers, ", "), false)
		case KindRide:
			row("Service", d.Company, false)
			row("Pick-up", strings.Trim(ClockLabel(d.Start.Local)+" · "+d.From.Name, " ·"), false)
			row("Drop-off", strings.Trim(ClockLabel(d.End.Local)+" · "+d.To.Name, " ·"), false)
			row("Date", DayLabel(d.Start.Local), false)
			row("Fare", d.Fare, false)
			row("Driver", strings.Trim(d.Driver+" · "+d.Name, " ·"), false)
		case KindRestaurant:
			row("Restaurant", d.Name, false)
			row("Address", d.Address, false)
			row("Time", TimeLabel(d.Start.Local), false)
			if d.PartySize > 0 {
				row("Party", strconv.Itoa(d.PartySize), false)
			}
		}
		if d.Kind != KindListing {
			row("Name", strings.Join(d.Passengers, ", "), false)
		}
		if d.ManageURL != "" && d.Kind == KindListing {
			c.Links = append(c.Links, CardLink{"Reply in " + d.Company, d.ManageURL, "other"})
		} else if d.ManageURL != "" && d.Kind == KindRide {
			c.Links = append(c.Links, CardLink{"Receipt", d.ManageURL, "other"})
		} else if d.ManageURL != "" {
			c.Links = append(c.Links, CardLink{"Manage booking", d.ManageURL, "manage"})
		}
	}
	c.Barcode = ParseTicketToken(d.TicketToken)
	c.Brief = BriefOf(d, c, loc)
	for i := range c.Rows {
		c.Rows[i].Value = strings.TrimSuffix(strings.TrimPrefix(c.Rows[i].Value, " · "), " · ")
	}
	return c
}

func contains(l []string, s string) bool {
	for _, v := range l {
		if v == s {
			return true
		}
	}
	return false
}

func placeDetail(p Place, kind string) string {
	var parts []string
	if p.Terminal != "" {
		parts = append(parts, "Terminal "+p.Terminal)
	}
	if p.Gate != "" {
		if kind == KindFlight {
			parts = append(parts, "Gate "+p.Gate)
		} else {
			parts = append(parts, "Platform "+p.Gate)
		}
	}
	return strings.Join(parts, " · ")
}

func timeNote(t Times, delay int) string {
	switch {
	case t.ActLocal != "":
		return "Actual " + ClockLabel(t.ActLocal)
	case t.EstLocal != "" && t.EstLocal != t.Local:
		n := "Est. " + ClockLabel(t.EstLocal)
		if delay != 0 {
			n += " (" + DelayText(delay) + ")"
		}
		return n
	case t.Local != "" && !t.ZoneKnown && len(t.Local) > 10:
		return "Local time as the email gave it"
	}
	return ""
}

func dayOf(ts int64, loc *time.Location) string {
	return time.UnixMilli(ts).In(loc).Format("Mon 2 Jan")
}

// expectedLabel is "Tue 9 Dec", or "9–11 Dec" for a range.
func expectedLabel(from, until int64, loc *time.Location) string {
	a := time.UnixMilli(from).In(loc)
	if until <= 0 {
		return a.Format("Mon 2 Jan")
	}
	return RangeLabel(a.Format("2006-01-02"), time.UnixMilli(until).In(loc).Format("2006-01-02"))
}

func orderEstimateLabel(from, until int64, loc *time.Location) string {
	a, b := time.UnixMilli(from).In(loc), time.UnixMilli(until).In(loc)
	if until > from && a.Year() == b.Year() && a.YearDay() == b.YearDay() {
		return a.Format("Mon 2 Jan · 15:04") + "–" + b.Format("15:04")
	}
	return expectedLabel(from, until, loc)
}

// rentalEndLabel is "Sat 1 Aug 10:00 · Vienna Airport (VIE)", in the place's local time.
func rentalEndLabel(t Times, p Place) string {
	place := p.Name
	if p.Code != "" {
		if place != "" {
			place += " (" + p.Code + ")"
		} else {
			place = p.Code
		}
	}
	return strings.Trim(strings.TrimSpace(TimeLabel(t.Local)+" · "+place), " ·")
}

// BriefOf words a card's collapsed line (tracking.md "Collapsed and expanded").
func BriefOf(d *Details, c *Card, loc *time.Location) Brief {
	b := Brief{Status: c.StatusLabel, Stage: c.Stage}
	switch d.Kind {
	case KindDelivery:
		b.Lead = firstNonEmpty(strings.TrimSpace(strings.TrimPrefix(c.Title, "📦 ")), d.Store, d.Item)
		switch {
		case d.Status == StageDelivered && d.DeliveredTS > 0:
			b.When = dayOf(d.DeliveredTS, loc)
		case d.ExpectedTS > 0:
			b.When = "ETA " + expectedLabel(d.ExpectedTS, d.ExpectedEnd, loc)
		}
		if r := StageRank(d.Status); r >= 0 {
			b.Progress = float64(r+1) / float64(len(Stages))
		}
		if len(d.Parcels) > 0 {
			b.CopyValue, b.CopyLabel = d.Parcels[0].Number, "Tracking number"
			if u := TrackURL(d.Parcels[0].Carrier, d.Parcels[0].Number); u != "" {
				b.TrackURL = u
				for _, l := range c.Links {
					if l.Kind == "track" {
						b.TrackLabel = l.Label
						break
					}
				}
			}
		} else if d.Order != "" {
			b.CopyValue, b.CopyLabel = d.Order, "Order number"
		}
	case KindFlight, KindTrain, KindBus:
		b.Lead = LegWhat(d)
		t := firstNonEmpty(d.Depart.EstLocal, d.Depart.Local, d.Date)
		if len(t) > 10 {
			if tt, ok := parseLocal(t); ok {
				b.When = tt.Format("Mon 15:04")
			}
		} else {
			b.When = DayLabel(t)
		}
		switch {
		case d.From.Gate != "" && d.Kind == KindFlight:
			b.Extra = "Gate " + d.From.Gate
		case d.From.Gate != "":
			b.Extra = "Platform " + d.From.Gate
		}
		b.CopyValue, b.CopyLabel = firstNonEmpty(d.PNR, d.Confirmation), "Booking code"
		b.DepartTS, b.ArriveTS = firstTS(d.Depart.EstTS, d.Depart.TS), firstTS(d.Arrive.ActTS, d.Arrive.EstTS, d.Arrive.TS)
		b.DelayMin, b.GateChanged = d.DelayMin, d.GateChanged
		if d.Kind == KindFlight {
			b.CheckinHours = int(CheckinWindow(d.Airline) / time.Hour)
		}
	case KindOrder, KindPriceWatch, KindListing:
		b.Lead = strings.TrimSpace(strings.TrimLeft(c.Title, "🛍️🏷️💬 "))
		b.Extra = d.Total
		b.CopyValue, b.CopyLabel = d.Order, "Order number"
	case KindRide:
		b.Lead = strings.Trim(d.Company+" · "+RideRoute(d), " ·")
		if t, ok := parseLocal(d.Start.Local); ok && len(d.Start.Local) > 10 {
			b.When = t.Format("Mon 15:04")
		}
		b.Extra = d.Fare
		b.CopyValue, b.CopyLabel = d.Confirmation, "Trip ID"
	default:
		b.Lead = strings.TrimSpace(firstNonEmpty(d.Name, d.Company, c.Title))
		if d.Kind == KindCar {
			b.Lead = firstNonEmpty(d.Company, d.Name)
		}
		b.When = LegWhen(d)
		b.CopyValue, b.CopyLabel = d.Confirmation, "Confirmation"
	}
	if b.CopyValue == "" {
		b.CopyLabel = ""
	}
	return b
}

func firstTS(v ...int64) int64 {
	for _, t := range v {
		if t > 0 {
			return t
		}
	}
	return 0
}
