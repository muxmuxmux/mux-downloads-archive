package tracking

import (
	"testing"
	"time"
)

// All data here is made up: example.com shops, fictional flights and test numbers.

func TestLiveCandidateDeliveryWindow(t *testing.T) {
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, toronto)
	ms := func(t time.Time) int64 { return t.UnixMilli() }
	day := func(d int) int64 { return ms(time.Date(2026, 12, d, 0, 0, 0, 0, toronto)) }
	cases := []struct {
		name string
		d    Details
		want bool
	}{
		{"expected today", Details{Kind: KindDelivery, Status: StageInTransit, ExpectedTS: day(9)}, true},
		{"expected tomorrow is near", Details{Kind: KindDelivery, Status: StageInTransit, ExpectedTS: day(10)}, true},
		{"expected in three days", Details{Kind: KindDelivery, Status: StageInTransit, ExpectedTS: day(12)}, false},
		{"a range counts by its last day", Details{Kind: KindDelivery, Status: StageShipped, ExpectedTS: day(4), ExpectedEnd: day(6)}, false},
		{"out for delivery this morning", Details{Kind: KindDelivery, Status: StageOutForDelivery,
			StatusTS: ms(now.Add(-2 * time.Hour))}, true},
		{"out for delivery for two days", Details{Kind: KindDelivery, Status: StageOutForDelivery,
			StatusTS: ms(now.Add(-48 * time.Hour))}, false},
		{"just delivered", Details{Kind: KindDelivery, Status: StageDelivered, StatusTS: ms(now.Add(-5 * time.Minute)), ExpectedTS: day(9)}, true},
		{"delivered yesterday", Details{Kind: KindDelivery, Status: StageDelivered, StatusTS: ms(now.Add(-20 * time.Hour)), ExpectedTS: day(9)}, false},
		{"no date, only shipped", Details{Kind: KindDelivery, Status: StageShipped}, false},
	}
	for _, c := range cases {
		if got := LiveCandidate(&c.d, now, toronto, 0); got != c.want {
			t.Errorf("%s: got %v", c.name, got)
		}
	}
}

func TestLiveCandidateFlightAndRideWindows(t *testing.T) {
	dep := time.Date(2026, 12, 12, 18, 30, 0, 0, toronto)
	arr := dep.Add(7 * time.Hour)
	f := Details{Kind: KindFlight, Airline: "AC", Number: "856", Depart: Times{Local: "2026-12-12T18:30", TS: dep.UnixMilli()},
		Arrive: Times{TS: arr.UnixMilli()}}
	for _, c := range []struct {
		at   time.Time
		want bool
	}{
		{dep.Add(-40 * time.Hour), false},
		{dep.Add(-36 * time.Hour), true},
		{dep.Add(time.Hour), true},
		{arr.Add(50 * time.Minute), true},
		{arr.Add(2 * time.Hour), false},
	} {
		if got := LiveCandidate(&f, c.at, toronto, 0); got != c.want {
			t.Errorf("flight at %v: got %v", c.at.Sub(dep), got)
		}
	}
	noTime := Details{Kind: KindFlight, Date: "2026-12-12"}
	if LiveCandidate(&noTime, dep, toronto, 0) {
		t.Error("a flight known only by its day has no window")
	}
	pick := time.Date(2026, 12, 12, 15, 0, 0, 0, toronto)
	r := Details{Kind: KindRide, Status: RideScheduled, Start: Times{Local: "2026-12-12T15:00", TS: pick.UnixMilli()}}
	if !LiveCandidate(&r, pick.Add(-90*time.Minute), toronto, 0) || LiveCandidate(&r, pick.Add(-3*time.Hour), toronto, 0) ||
		LiveCandidate(&r, pick.Add(time.Hour), toronto, 0) {
		t.Error("a ride is a candidate from two hours before its pick-up until shortly after")
	}
	if LiveCandidate(&Details{Kind: KindLodging, Start: Times{TS: pick.UnixMilli()}}, pick, toronto, 0) {
		t.Error("stays get no Live Update")
	}
}

func TestExpectedDayAndBy(t *testing.T) {
	d := Details{ExpectedTS: time.Date(2026, 12, 9, 14, 0, 0, 0, toronto).UnixMilli(),
		ExpectedEnd: time.Date(2026, 12, 9, 18, 0, 0, 0, toronto).UnixMilli()}
	if ExpectedDay(&d, toronto) != "2026-12-09" || ExpectedBy(&d, toronto) != "18:00" {
		t.Fatalf("window: %q %q", ExpectedDay(&d, toronto), ExpectedBy(&d, toronto))
	}
	whole := Details{ExpectedTS: time.Date(2026, 12, 9, 0, 0, 0, 0, toronto).UnixMilli()}
	if ExpectedBy(&whole, toronto) != "" {
		t.Fatal("a whole day has no time")
	}
	if ExpectedDay(&Details{}, toronto) != "" {
		t.Fatal("no date")
	}
}

func TestLiveEntryOfFlight(t *testing.T) {
	dep := time.Date(2026, 12, 12, 18, 30, 0, 0, toronto)
	d := Details{Kind: KindFlight, Status: FlightDelayed, Airline: "AC", Number: "856", PNR: "XK7Q2P",
		From: Place{Code: "YYZ", Terminal: "1", Gate: "D41"}, To: Place{Code: "LHR"}, DelayMin: 45, GateChanged: true,
		Depart: Times{Local: "2026-12-12T18:30", TS: dep.UnixMilli(), EstLocal: "2026-12-12T19:15", EstTS: dep.Add(45 * time.Minute).UnixMilli()},
		Arrive: Times{Local: "2026-12-13T06:40", TS: dep.Add(7 * time.Hour).UnixMilli()}}
	c := BuildCard(7, &d, toronto)
	e := LiveEntryOf(c, &d, toronto, 0)
	if e.ConversationID != 7 || e.Lead != "AC 856 YYZ→LHR" || e.Gate != "D41" || e.Terminal != "1" || !e.GateChanged || e.DelayMin != 45 {
		t.Fatalf("entry: %+v", e)
	}
	if e.DepartTS != dep.Add(45*time.Minute).UnixMilli() || e.DepartLocal != "2026-12-12T19:15" || e.ArriveLocal != "2026-12-13T06:40" {
		t.Fatalf("times: %+v", e)
	}
	if e.CheckinHours != 24 || !e.CheckinKnown || e.CopyValue != "XK7Q2P" || e.CopyLabel != "Booking code" {
		t.Fatalf("check-in and copy: %+v", e)
	}
	unknown := Details{Kind: KindFlight, Airline: "ZZ", Number: "1", Depart: Times{TS: dep.UnixMilli()}}
	if LiveEntryOf(BuildCard(8, &unknown, toronto), &unknown, toronto, 0).CheckinKnown {
		t.Fatal("an airline not in the table, with no check-in link, has no known window")
	}
}

func TestNextLiveTick(t *testing.T) {
	now := time.Date(2026, 12, 12, 9, 0, 0, 0, toronto).UnixMilli()
	if NextLiveTick(now, 0, false) != 0 || NextLiveTick(now, now-1000, false) != 0 {
		t.Fatal("no tick while nothing is near its window")
	}
	if NextLiveTick(now, 0, true) != now {
		t.Fatal("the first tick is due at once")
	}
	if got := NextLiveTick(now, now-60_000, true); got != now-60_000+LiveTick.Milliseconds() {
		t.Fatalf("next tick %d", got)
	}
	if LiveTick != 3*time.Minute {
		t.Fatal("ticks every 3 minutes while due (tracking.md \"How it updates\")")
	}
}

// TestEndStatesKeepNoTicks: a parcel delivered before any Live Update showed stays a candidate for a
// while (a short Delivered state needs it), but it changes only with Tracking, so it keeps no live
// tick due every 3 minutes.
func TestEndStatesKeepNoTicks(t *testing.T) {
	ended := []LiveEntry{{Kind: KindDelivery, Status: StageDelivered}, {Kind: KindFlight, Status: StatusCancelled}}
	if LiveNeedsTicks(ended) || LiveNeedsTicks(nil) {
		t.Fatal("end states need no ticks")
	}
	if !LiveNeedsTicks(append(ended, LiveEntry{Kind: KindDelivery, Status: StageOutForDelivery})) {
		t.Fatal("an out-for-delivery parcel needs ticks")
	}
	if !LiveEndState(KindDelivery, StageException) || LiveEndState(KindFlight, FlightLanded) || LiveEndState(KindRide, StatusCancelled) {
		t.Fatal("end states")
	}
}
