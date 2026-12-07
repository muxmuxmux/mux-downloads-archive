package tracking

import (
	"strings"
	"time"
)

const deliveryDateLayout = "2006-01-02"

// DeliveryCivilDate keeps an explicit source date, never the date part of a timestamp.
func DeliveryCivilDate(value string) string {
	value = strings.TrimSpace(value)
	if _, err := time.Parse(deliveryDateLayout, value); err != nil {
		return ""
	}
	return value
}

// DeliveryEstimate projects a Tracking ETA into the Calendar display zone. Old date-only
// findings used midnight in the device's zone. Current findings can carry the civil date.
func DeliveryEstimate(d Details, recordedZone, displayZone *time.Location) (start, end int64, allDay bool) {
	if d.ExpectedTS <= 0 {
		return 0, 0, false
	}

	begin := time.UnixMilli(d.ExpectedTS).In(recordedZone)
	finish := time.UnixMilli(d.ExpectedEnd).In(recordedZone)
	// Two saved clock times define a window. A legacy range bounded by two midnights is a
	// civil-date range. Current sources explicitly mark any end that was provided as a date.
	clock := func(t time.Time) bool {
		return t.Hour() != 0 || t.Minute() != 0 || t.Second() != 0 || t.Nanosecond() != 0
	}
	if d.ExpectedEnd > d.ExpectedTS && d.ExpectedDate == "" && d.ExpectedEndDate == "" &&
		(d.ExpectedWindow || clock(begin) || clock(finish)) {
		return d.ExpectedTS, d.ExpectedEnd, false
	}
	midnight := func(value string, fallback time.Time) time.Time {
		if date, err := time.ParseInLocation(deliveryDateLayout, value, displayZone); err == nil {
			return date
		}
		y, m, day := fallback.Date()
		return time.Date(y, m, day, 0, 0, 0, 0, displayZone)
	}
	from := midnight(d.ExpectedDate, begin)
	through := from
	if d.ExpectedEnd > d.ExpectedTS {
		if last := midnight(d.ExpectedEndDate, finish); last.After(from) {
			through = last
		}
	}
	return from.UnixMilli(), through.AddDate(0, 0, 1).UnixMilli(), true
}
