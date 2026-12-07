package tracking

import (
	"strings"
	"time"
)

// Android Live Updates (tracking.md "Android Live Updates"): the core lists the deliveries, flights
// and scheduled rides that are in or near their window, with what the app needs to decide at the
// current time whether one shows and what it says. The app owns the exact windows; the core only
// keeps a superset, so it knows when a live tick is due.

// LiveTick is how often a live tick is due while an item is in or near its window. It is a poll:
// the wake policy decides when it really runs (battery.md "Polls").
const LiveTick = 3 * time.Minute

// LiveEntry is one Live Update candidate (the tracking.live answer).
type LiveEntry struct {
	ConversationID int64  `json:"conversation_id"`
	Kind           string `json:"kind"`
	Title          string `json:"title"`
	// Lead is the card's lead ("Amazon: Wool socks", "AC 856 YYZ→LHR").
	Lead string `json:"lead"`
	// Avatar is the chat's picture, as its hub row shows it: the Live Update's large icon.
	Avatar      string `json:"avatar,omitempty"`
	Status      string `json:"status"`
	StatusLabel string `json:"status_label"`
	// StatusTS is when the status was reached, else when the item last changed.
	StatusTS int64 `json:"status_ts"`
	// Line is the latest update's line ("Exception · Delivery attempt failed"), for end states.
	Line string `json:"line,omitempty"`

	// Deliveries: the stage on the bar (-1 off it), the carrier's name, the expected day (the last
	// day of a range, local "2006-01-02") and the clock time it is expected by, when it has one.
	Stage       int    `json:"stage"`
	Carrier     string `json:"carrier,omitempty"`
	ExpectedDay string `json:"expected_day,omitempty"`
	ExpectedBy  string `json:"expected_by,omitempty"`

	// Flights: the route, terminal and gate of departure, and each end's instant (the best known:
	// actual, else estimated, else scheduled) with its local wall-clock time at the airport.
	FromCode     string `json:"from_code,omitempty"`
	ToCode       string `json:"to_code,omitempty"`
	Terminal     string `json:"terminal,omitempty"`
	Gate         string `json:"gate,omitempty"`
	GateChanged  bool   `json:"gate_changed,omitempty"`
	DelayMin     int    `json:"delay_min,omitempty"`
	DepartTS     int64  `json:"depart_ts,omitempty"`
	DepartLocal  string `json:"depart_local,omitempty"`
	ArriveTS     int64  `json:"arrive_ts,omitempty"`
	ArriveLocal  string `json:"arrive_local,omitempty"`
	Landed       bool   `json:"landed,omitempty"`
	CheckinHours int    `json:"checkin_hours,omitempty"`
	// CheckinKnown is false for an airline not in the table with no check-in link: the window then
	// starts 4 hours before departure.
	CheckinKnown bool `json:"checkin_known,omitempty"`

	// Rides: the service, the pick-up instant and local time, and the pick-up place.
	Service     string `json:"service,omitempty"`
	PickupTS    int64  `json:"pickup_ts,omitempty"`
	PickupLocal string `json:"pickup_local,omitempty"`
	Pickup      string `json:"pickup,omitempty"`

	// The actions: Copy (the card's copy value) and Track (a carrier's page).
	CopyValue string `json:"copy_value,omitempty"`
	CopyLabel string `json:"copy_label,omitempty"`
	TrackURL  string `json:"track_url,omitempty"`

	// Muted is set when the chat's profile is off at the time: no Live Update.
	Muted bool `json:"muted"`
}

// Windows the coarse candidacy uses: wider than the app's exact ones.
const (
	liveFlightAhead   = 37 * time.Hour // the longest check-in window (36 h) and an hour
	liveFlightAfter   = time.Hour      // 30 minutes after landing, and some
	liveRideAhead     = 2 * time.Hour  // 60 minutes before pick-up, and some
	liveOutForDayMax  = 18 * time.Hour // an Out for delivery older than this no longer counts
	liveEndStateAfter = 3 * time.Hour  // a delivered or failed parcel stays a candidate this long
)

// LiveCandidate reports whether an item is in or near its Live Update window at now, in the phone's
// time zone loc. updated is when the item last changed.
func LiveCandidate(d *Details, now time.Time, loc *time.Location, updated int64) bool {
	if loc == nil {
		loc = time.Local
	}
	ms := now.UnixMilli()
	switch d.Kind {
	case KindDelivery:
		reached := firstTS(d.StatusTS, updated)
		switch d.Status {
		case StageDelivered, StageException, StatusCancelled:
			return reached > 0 && ms-reached < liveEndStateAfter.Milliseconds()
		case StageOutForDelivery:
			if reached == 0 || ms-reached < liveOutForDayMax.Milliseconds() {
				return true
			}
		}
		day := ExpectedDay(d, loc)
		if day == "" {
			return false
		}
		t, err := time.ParseInLocation("2006-01-02", day, loc)
		if err != nil {
			return false
		}
		today := time.Date(now.In(loc).Year(), now.In(loc).Month(), now.In(loc).Day(), 0, 0, 0, 0, loc)
		diff := t.Sub(today)
		return diff >= -24*time.Hour && diff <= 24*time.Hour
	case KindFlight:
		dep, arr := firstTS(d.Depart.ActTS, d.Depart.EstTS, d.Depart.TS), firstTS(d.Arrive.ActTS, d.Arrive.EstTS, d.Arrive.TS)
		if dep == 0 {
			return false
		}
		if d.Status == StatusCancelled {
			return ms-firstTS(d.StatusTS, updated) < liveEndStateAfter.Milliseconds() && dep > ms-liveEndStateAfter.Milliseconds()
		}
		end := arr
		if end == 0 {
			end = dep + 12*time.Hour.Milliseconds()
		}
		return ms >= dep-liveFlightAhead.Milliseconds() && ms <= end+liveFlightAfter.Milliseconds()
	case KindRide:
		if d.Start.TS == 0 || len(d.Start.Local) <= 10 {
			return false
		}
		return ms >= d.Start.TS-liveRideAhead.Milliseconds() && ms <= d.Start.TS+15*time.Minute.Milliseconds()
	}
	return false
}

// ExpectedDay is a delivery's expected day in loc: the last day of a range, "" when unknown.
func ExpectedDay(d *Details, loc *time.Location) string {
	ts := d.ExpectedTS
	if d.ExpectedEnd > 0 {
		ts = d.ExpectedEnd
	}
	if ts <= 0 {
		return ""
	}
	return time.UnixMilli(ts).In(loc).Format("2006-01-02")
}

// ExpectedBy is the clock time a delivery is expected by, "18:00", when its window ends at a time of
// day rather than a whole day; "" otherwise.
func ExpectedBy(d *Details, loc *time.Location) string {
	ts := d.ExpectedTS
	if d.ExpectedEnd > 0 {
		ts = d.ExpectedEnd
	}
	if ts <= 0 {
		return ""
	}
	t := time.UnixMilli(ts).In(loc)
	// A whole day is kept as its midnight or its last minute.
	if t.Hour() == 0 && t.Minute() == 0 || t.Hour() == 23 && t.Minute() == 59 {
		return ""
	}
	return t.Format("15:04")
}

// LiveEntryOf words one candidate from its folded details and card.
func LiveEntryOf(c *Card, d *Details, loc *time.Location, updated int64) LiveEntry {
	if loc == nil {
		loc = time.Local
	}
	e := LiveEntry{ConversationID: c.ConversationID, Kind: d.Kind, Title: c.Title, Lead: c.Brief.Lead, Status: d.Status,
		StatusLabel: c.StatusLabel, StatusTS: firstTS(d.StatusTS, updated), Stage: c.Stage,
		CopyValue: c.Brief.CopyValue, CopyLabel: c.Brief.CopyLabel, TrackURL: c.Brief.TrackURL}
	switch d.Kind {
	case KindDelivery:
		for _, p := range d.Parcels {
			if cr := CarrierByID(p.Carrier); cr != nil {
				e.Carrier = cr.Name
				break
			}
		}
		e.ExpectedDay, e.ExpectedBy = ExpectedDay(d, loc), ExpectedBy(d, loc)
	case KindFlight:
		e.Lead = LegWhat(d)
		e.FromCode, e.ToCode = d.From.Code, d.To.Code
		e.Terminal, e.Gate, e.GateChanged, e.DelayMin = d.From.Terminal, d.From.Gate, d.GateChanged, d.DelayMin
		e.DepartTS = firstTS(d.Depart.ActTS, d.Depart.EstTS, d.Depart.TS)
		e.DepartLocal = clockLocal(firstNonEmpty(d.Depart.ActLocal, d.Depart.EstLocal, d.Depart.Local))
		e.ArriveTS = firstTS(d.Arrive.ActTS, d.Arrive.EstTS, d.Arrive.TS)
		e.ArriveLocal = clockLocal(firstNonEmpty(d.Arrive.ActLocal, d.Arrive.EstLocal, d.Arrive.Local))
		e.Landed = d.Status == FlightLanded || d.Arrive.ActTS > 0
		e.CheckinHours = int(CheckinWindow(d.Airline) / time.Hour)
		e.CheckinKnown = AirlineByCode(d.Airline) != nil || d.CheckinURL != ""
		e.CopyValue, e.CopyLabel = firstNonEmpty(d.PNR, d.Confirmation), "Booking code"
		if e.CopyValue == "" {
			e.CopyLabel = ""
		}
	case KindRide:
		e.Service = d.Company
		e.PickupTS, e.PickupLocal = d.Start.TS, clockLocal(d.Start.Local)
		e.Pickup = d.From.Name
	}
	return e
}

// clockLocal keeps a local wall-clock time only when it has a time of day ("2026-12-12T09:40").
func clockLocal(local string) string {
	if len(local) <= 10 || !strings.Contains(local, "T") {
		return ""
	}
	if _, ok := parseLocal(local); !ok {
		return ""
	}
	return local
}

// LiveEndState reports whether a candidate is in its end state (a delivered, failed or cancelled
// parcel, a cancelled flight). Such a candidate changes only with Tracking, never with time, so it
// keeps no live tick due.
func LiveEndState(kind, status string) bool {
	switch kind {
	case KindDelivery:
		return status == StageDelivered || status == StageException || status == StatusCancelled
	case KindFlight:
		return status == StatusCancelled
	}
	return false
}

// LiveNeedsTicks reports whether any candidate changes with time alone.
func LiveNeedsTicks(entries []LiveEntry) bool {
	for _, e := range entries {
		if !LiveEndState(e.Kind, e.Status) {
			return true
		}
	}
	return false
}

// NextLiveTick is when the next live tick is due: LiveTick after the last one, now when none ran
// yet, and 0 when nothing is in or near its window.
func NextLiveTick(now, last int64, candidates bool) int64 {
	if !candidates {
		return 0
	}
	if last <= 0 {
		return now
	}
	return last + LiveTick.Milliseconds()
}
