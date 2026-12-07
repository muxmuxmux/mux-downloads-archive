// Package tracking finds deliveries, flights and other bookings in emails and texts (tracking.md
// "Detection") and folds what they say into a status card. It is pure: no I/O and no logging.
// Callers must never log a finding's numbers, codes, names or the text it came from (safety.md).
package tracking

import (
	"sort"
	"strings"
	"time"
)

// Kinds of tracked things.
const (
	KindDelivery   = "delivery"
	KindFlight     = "flight"
	KindLodging    = "lodging"
	KindCar        = "car"
	KindTrain      = "train"
	KindBus        = "bus"
	KindEvent      = "event"
	KindRestaurant = "restaurant"
)

// The types tracked things are filtered and searched by (views.md "Search and filters", "Channel
// rail"): each kind belongs to one, and trips are their own.
const (
	TypeDeliveries = "deliveries"
	TypeFlights    = "flights"
	TypeStays      = "stays"
	TypeCars       = "cars"
	TypeRides      = "rides"
	TypeBookings   = "bookings"
	TypeTrips      = "trips"
)

// Types are the tracking types, in their order.
var Types = []string{TypeDeliveries, TypeOrders, TypeReturns, TypeFlights, TypeStays, TypeCars, TypeRides, TypeBookings, TypeTrips,
	TypePriceWatch, TypeMarketplace}

// TypeOf is the type a tracking kind belongs to.
func TypeOf(kind string) string {
	switch kind {
	case KindDelivery:
		return TypeDeliveries
	case KindFlight:
		return TypeFlights
	case KindLodging:
		return TypeStays
	case KindCar:
		return TypeCars
	case KindRide:
		return TypeRides
	case KindOrder:
		return TypeOrders
	case KindPriceWatch:
		return TypePriceWatch
	case KindListing:
		return TypeMarketplace
	}
	return TypeBookings // trains, buses, events, restaurants
}

// Delivery stages, in order (tracking.md "Status card"), and the off-bar states.
const (
	StageOrdered        = "ordered"
	StageShipped        = "shipped"
	StageInTransit      = "in_transit"
	StageOutForDelivery = "out_for_delivery"
	StageDelivered      = "delivered"
	StageException      = "exception"
	StagePickup         = "pickup"
	StatusCancelled     = "cancelled"
)

// Flight and booking statuses.
const (
	FlightScheduled = "scheduled"
	FlightOnTime    = "on_time"
	FlightDelayed   = "delayed"
	FlightBoarding  = "boarding"
	FlightDeparted  = "departed"
	FlightLanded    = "landed"
	StatusConfirmed = "confirmed"
	// StatusCompleted is a stay, rental, event or booking that is over.
	StatusCompleted = "completed"
)

// Methods a finding came from.
const (
	MethodMarkup = "markup"
	MethodRules  = "rules"
	// MethodUser is the user's own statement: Mark delivered.
	MethodUser = "user"
)

// MarkedDeliveredSource is the source ID of a delivery's Mark delivered.
const MarkedDeliveredSource = "user:delivered"

// MarkedDelivered is the finding Mark delivered stores at ts.
func MarkedDelivered(ts int64) Finding {
	f := Finding{Method: MethodUser, Line: "Marked delivered"}
	f.Kind, f.Status, f.DeliveredTS = KindDelivery, StageDelivered, ts
	return f
}

// Stages are the delivery stages on the stage bar, in order.
var Stages = []string{StageOrdered, StageShipped, StageInTransit, StageOutForDelivery, StageDelivered}

// StageLabels are the stage bar's labels.
var StageLabels = []string{"Ordered", "Shipped", "In transit", "Out for delivery", "Delivered"}

// StageRank is a delivery status's place on the stage bar; -1 when it is not on it.
func StageRank(s string) int {
	switch s {
	case StagePickup:
		return 3
	}
	for i, v := range Stages {
		if v == s {
			return i
		}
	}
	return -1
}

// Input is one email or text.
type Input struct {
	// Network is the item's network: "gmail", "outlook" or "gmessages".
	Network string
	// TS is the message's own time.
	TS time.Time
	// From is the sender's address (email) or handle (text: a phone number, short code or name).
	From     string
	FromName string
	Subject  string
	// Text is the plain text (an email's text part or stripped HTML; a text's body).
	Text string
	// HTML is an email's HTML body, for markup.
	HTML string
	// Domain is the authenticated From domain of an email ("" when not authenticated), so links
	// from the email are used only on that domain (tracking.md "The authentication gate").
	Domain string
	// Zone is the phone's time zone, for dates the message gives without one.
	Zone *time.Location
}

// Place is an airport, station or address.
type Place struct {
	Code     string `json:"code,omitempty"`
	Name     string `json:"name,omitempty"`
	Terminal string `json:"terminal,omitempty"`
	Gate     string `json:"gate,omitempty"`
}

func (p Place) empty() bool { return p == Place{} }

// Parcel is one tracking number with its carrier.
type Parcel struct {
	Carrier string `json:"carrier,omitempty"` // carrier ID, such as "ups"
	Number  string `json:"number"`
}

// Times are one end of a trip: the scheduled time as the source gave it, local to the place
// ("2026-12-12T18:30"), its instant when the zone is known, and live estimates or actuals.
type Times struct {
	Local     string `json:"local,omitempty"`
	TS        int64  `json:"ts,omitempty"`
	EstLocal  string `json:"est_local,omitempty"`
	EstTS     int64  `json:"est_ts,omitempty"`
	ActLocal  string `json:"act_local,omitempty"`
	ActTS     int64  `json:"act_ts,omitempty"`
	ZoneKnown bool   `json:"zone_known,omitempty"`
}

// Details is what is known about one tracked thing. A finding carries what one message said; the
// card is the fold of the findings (Fold).
type Details struct {
	Kind   string `json:"kind"`
	Status string `json:"status,omitempty"`
	// StatusTS is when the status was reached, when the source says so.
	StatusTS int64 `json:"status_ts,omitempty"`
	// ParcelStage is an order's current parcel stage: the stage of its newest dated delivery notice,
	// at ParcelStageTS (tracking.md "What gets one"). Its Live Update follows it.
	ParcelStage   string `json:"parcel_stage,omitempty"`
	ParcelStageTS int64  `json:"parcel_stage_ts,omitempty"`

	// Deliveries.
	Store       string   `json:"store,omitempty"`
	StoreKey    string   `json:"store_key,omitempty"`
	Item        string   `json:"item,omitempty"`
	MoreItems   int      `json:"more_items,omitempty"`
	Order       string   `json:"order,omitempty"`
	Parcels     []Parcel `json:"parcels,omitempty"`
	ExpectedTS  int64    `json:"expected_ts,omitempty"`
	ExpectedEnd int64    `json:"expected_end,omitempty"`
	// Civil dates are recorded when the source supplies a date without a clock time.
	ExpectedDate    string `json:"expected_date,omitempty"`
	ExpectedEndDate string `json:"expected_end_date,omitempty"`
	ExpectedWindow  bool   `json:"expected_window,omitempty"`
	DeliveredTS     int64  `json:"delivered_ts,omitempty"`
	// MarkedDelivered is set on a folded delivery that is Delivered only because the user marked it
	// so (tracking.md "Delivery", Mark delivered).
	MarkedDelivered bool `json:"marked_delivered,omitempty"`
	// Reference is a carrier's reference number for the parcel, often the shop's order number;
	// Shipper is who the carrier says sent it (tracking.md "Merging").
	Reference string `json:"reference,omitempty"`
	Shipper   string `json:"shipper,omitempty"`

	// Orders (shopping.md "Orders"): the lines, the total and refund with their currency, the
	// stated return-by date, whether it is food or groceries, and the payment service of a receipt.
	Items    []OrderItem `json:"items,omitempty"`
	Total    string      `json:"total,omitempty"`
	Refund   string      `json:"refund,omitempty"`
	ReturnBy int64       `json:"return_by,omitempty"`
	Food     bool        `json:"food,omitempty"`
	Payment  string      `json:"payment,omitempty"`

	// Rides: the fare with its currency and the driver's first name (tracking.md "Rides").
	Fare   string `json:"fare,omitempty"`
	Driver string `json:"driver,omitempty"`

	// Flights, trains and buses.
	Airline     string `json:"airline,omitempty"` // IATA code
	AirlineName string `json:"airline_name,omitempty"`
	Number      string `json:"number,omitempty"` // flight, train or bus number without the airline code
	Date        string `json:"date,omitempty"`   // local departure date, 2006-01-02
	From        Place  `json:"from,omitempty"`
	To          Place  `json:"to,omitempty"`
	Depart      Times  `json:"depart,omitempty"`
	Arrive      Times  `json:"arrive,omitempty"`
	DelayMin    int    `json:"delay_min,omitempty"`
	// GateChanged is set once a later message names another departure gate.
	GateChanged bool   `json:"gate_changed,omitempty"`
	PNR         string `json:"pnr,omitempty"`

	Passengers    []string `json:"passengers,omitempty"`
	Seats         []string `json:"seats,omitempty"`
	Baggage       string   `json:"baggage,omitempty"`
	BoardingGroup string   `json:"boarding_group,omitempty"`
	CheckinURL    string   `json:"checkin_url,omitempty"`
	ManageURL     string   `json:"manage_url,omitempty"`
	TicketToken   string   `json:"ticket_token,omitempty"`

	// Hotels, cars, events and restaurants.
	Name         string `json:"name,omitempty"`
	Company      string `json:"company,omitempty"`
	Address      string `json:"address,omitempty"`
	Confirmation string `json:"confirmation,omitempty"`
	Start        Times  `json:"start,omitempty"`
	End          Times  `json:"end,omitempty"`
	PartySize    int    `json:"party_size,omitempty"`
}

// Key is one match key (tracking.md "Merging").
type Key struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

// String is the key as stored: "tn:1Z…".
func (k Key) String() string { return k.Type + ":" + k.Value }

// Strong reports whether the key may create and merge chats; a booking code only links.
func (k Key) Strong() bool { return k.Type != "pnr" && k.Type != "fnum" }

// Finding is one thing one message says about one tracked thing.
type Finding struct {
	Details
	Method string `json:"method"`
	// Line is the one-line change it brings, for the chat's item ("Shipped").
	Line string `json:"line,omitempty"`
	// Hint is set on a text's delivery stage without a tracking number: what says which delivery
	// it is. Such a finding has no keys; it only links into the one delivery it fits (tracking.md
	// "Texts").
	Hint *TextHint `json:"hint,omitempty"`
}

// TextHint is what a text without a tracking number says about its delivery: the carrier named
// in it or by its sender, the store a link names, and the link tokens.
type TextHint struct {
	Carrier  string   `json:"carrier,omitempty"`
	StoreKey string   `json:"store_key,omitempty"`
	Tokens   []string `json:"tokens,omitempty"`
}

// Keys are the finding's match keys, strong ones first.
func (f *Finding) Keys() []Key { return KeysOf(&f.Details) }

// KeysOf computes the match keys of details.
func KeysOf(d *Details) []Key {
	var out []Key
	add := func(t, v string) {
		if v == "" {
			return
		}
		k := Key{t, v}
		for _, o := range out {
			if o == k {
				return
			}
		}
		out = append(out, k)
	}
	switch d.Kind {
	case KindDelivery:
		for _, p := range d.Parcels {
			add("tn", normNumber(p.Number))
		}
		if d.Order != "" {
			store := d.StoreKey
			if store == "" {
				store = foldKey(d.Store)
			}
			if store != "" {
				add("order", store+":"+normNumber(d.Order))
				// The order number as a carrier may quote it as its reference.
				if n := refNumber(d.Order); n != "" {
					add("oref", n)
				}
			}
		}
		if n := refNumber(d.Reference); n != "" {
			add("cref", n)
		}
	case KindFlight:
		if d.Airline != "" && d.Number != "" && d.Date != "" {
			add("flight", d.Airline+d.Number+":"+d.Date)
		} else if d.Airline != "" && d.Number != "" {
			// A check-in or change notice without its date links to that flight around its time.
			add("fnum", d.Airline+d.Number)
		}
		add("pnr", strings.ToUpper(d.PNR))
	case KindRide:
		rideKeys(d, add)
	case KindOrder:
		store := d.StoreKey
		if store == "" {
			store = foldKey(d.Store)
		}
		if d.Order != "" && store != "" {
			add("order", store+":"+normNumber(d.Order))
			if n := refNumber(d.Order); n != "" {
				add("oref", n)
			}
		}
		if d.Payment != "" && d.Confirmation != "" {
			add("pay", foldKey(d.Payment)+":"+normNumber(d.Confirmation))
		}
	case KindPriceWatch:
		if d.Confirmation != "" {
			add("watch", d.Confirmation)
		} else if d.Name != "" {
			add("watch", foldKey(d.Name))
		}
	case KindListing:
		who := ""
		if len(d.Passengers) > 0 {
			who = foldKey(d.Passengers[0])
		}
		ad := firstNonEmpty(d.Confirmation, foldKey(d.Name))
		if ad != "" {
			add("listing", foldKey(d.Company)+":"+ad+":"+who)
		}
	default:
		if d.Confirmation != "" {
			add("res", d.Kind+":"+normNumber(d.Confirmation))
		} else if d.Name != "" && d.Start.Local != "" {
			add("res", d.Kind+":"+foldKey(d.Name)+":"+datePart(d.Start.Local))
		}
		if d.Kind == KindTrain || d.Kind == KindBus {
			if d.Number != "" && d.Date != "" {
				add("res", d.Kind+":"+foldKey(d.Company)+d.Number+":"+d.Date)
			}
		}
		add("pnr", strings.ToUpper(d.PNR))
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Strong() && !out[j].Strong() })
	return out
}

// refNumber is an order or reference number as a cross-match key: letters and digits only, at least
// five with a digit, without a leading "#".
func refNumber(s string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		if r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	n := b.String()
	if len(n) < 5 || !strings.ContainsAny(n, "0123456789") {
		return ""
	}
	return n
}

// Counterparts are the key types a key matches besides its own: a shop's order number matches a
// carrier's reference and the reverse; two shops' order numbers never match by number alone.
func Counterparts(k Key) []Key {
	switch k.Type {
	case "oref":
		return []Key{{"cref", k.Value}}
	case "cref":
		return []Key{{"cref", k.Value}, {"oref", k.Value}}
	}
	return []Key{k}
}

// Conflict reports two deliveries that both know tracking numbers and share none: never the same.
func Conflict(a, b *Details) bool {
	if a.Kind != KindDelivery || b.Kind != KindDelivery || len(a.Parcels) == 0 || len(b.Parcels) == 0 {
		return false
	}
	for _, p := range a.Parcels {
		for _, q := range b.Parcels {
			if normNumber(p.Number) == normNumber(q.Number) {
				return false
			}
		}
	}
	return true
}

// SameStore is a fuzzy match of a carrier's shipper name with a shop: the folded names, or the shop's
// domain label, contain one another (at least four letters).
func SameStore(shipper string, d *Details) bool {
	s := foldKey(shipper)
	if len(s) < 4 {
		return false
	}
	for _, name := range []string{d.Store, d.StoreKey} {
		n := foldKey(name)
		if len(n) >= 4 && (strings.Contains(s, n) || strings.Contains(n, s)) {
			return true
		}
	}
	return false
}

func normNumber(s string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		if r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// foldKey is a name as a key part: lowercase letters and digits only.
func foldKey(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func datePart(local string) string {
	if len(local) >= 10 {
		return local[:10]
	}
	return local
}
