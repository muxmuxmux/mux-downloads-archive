package tracking

import (
	"testing"
	"time"
)

func TestDeliveryEstimateKeepsDateThroughTimeZoneAndDST(t *testing.T) {
	toronto, err := time.LoadLocation("America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	recorded := time.Date(2027, 3, 14, 0, 0, 0, 0, time.UTC)
	start, end, allDay := DeliveryEstimate(Details{ExpectedTS: recorded.UnixMilli(), ExpectedDate: "2027-03-14"}, time.UTC, toronto)
	if !allDay || time.UnixMilli(start).In(toronto).Format(time.DateOnly) != "2027-03-14" || end-start != (23*time.Hour).Milliseconds() {
		t.Fatalf("lost supplier's civil date: %v %v %v", time.UnixMilli(start).In(toronto), time.UnixMilli(end).In(toronto), allDay)
	}
	windowStart := time.Date(2027, 3, 14, 0, 0, 0, 0, toronto)
	windowEnd := windowStart.AddDate(0, 0, 1)
	start, end, allDay = DeliveryEstimate(Details{ExpectedTS: windowStart.UnixMilli(), ExpectedEnd: windowEnd.UnixMilli(), ExpectedWindow: true}, toronto, time.UTC)
	if allDay || start != windowStart.UnixMilli() || end != windowEnd.UnixMilli() {
		t.Fatal("explicit two-clock window changed across time zones")
	}
	start, end, allDay = DeliveryEstimate(Details{}, time.UTC, toronto)
	if start != 0 || end != 0 || allDay {
		t.Fatal("missing estimate acquired a slot")
	}
}
