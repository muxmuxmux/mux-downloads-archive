package calendarfeed

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/teambition/rrule-go"
)

// walkRecurrence owns candidate enumeration. The dependency only parses the options.
// Charge every period and its full set of candidate civil days before examining any
// of them, including periods with no matches. No work continues after cancellation.
func walkRecurrence(ctx context.Context, raw string, start, before time.Time, budget *int, emit func(time.Time) error) error {
	opts, err := feedRuleOptions(raw, start)
	if err != nil {
		return err
	}
	date := civilAt(start, time.UTC).Truncate(24 * time.Hour)
	period := date
	switch opts.Freq {
	case rrule.YEARLY:
		period = time.Date(date.Year(), 1, 1, 0, 0, 0, 0, time.UTC)
	case rrule.MONTHLY:
		period = date.AddDate(0, 0, 1-date.Day())
	case rrule.WEEKLY:
		period = date.AddDate(0, 0, -((weekday(date) - opts.Wkst.Day() + 7) % 7))
	}
	end := civilAt(before.In(start.Location()), time.UTC)
	if !opts.Until.IsZero() && opts.Until.Before(before) {
		end = civilAt(opts.Until.In(start.Location()), time.UTC)
	}
	hour, minute, second := start.Clock()
	remaining := opts.Count
	var candidates [366]time.Time
	var selected [366]bool
	for !period.After(end) {
		if err := ctx.Err(); err != nil {
			return err
		}
		periodEnd := advancePeriod(period, opts.Freq, 1)
		days := int(periodEnd.Sub(period) / (24 * time.Hour))
		simple := opts.Freq <= rrule.MONTHLY && len(opts.Bymonthday)+len(opts.Byweekday)+len(opts.Byyearday) == 0
		if simple {
			days = 1
			if opts.Freq == rrule.YEARLY && len(opts.Bymonth) > 0 {
				days = 12
			}
		}
		cost := 1 + days*(1+len(opts.Bymonth)+len(opts.Bymonthday)+len(opts.Byweekday)+len(opts.Byyearday)) + len(opts.Bysetpos)
		if cost > *budget {
			return errRecurrence
		}
		*budget -= cost
		n := 0
		addDay := func(day time.Time) {
			if !ruleDay(opts, date, day) {
				return
			}
			occurrence := time.Date(day.Year(), day.Month(), day.Day(), hour, minute, second, 0, start.Location())
			if occurrence.Day() == day.Day() && occurrence.Hour() == hour && occurrence.Minute() == minute {
				candidates[n] = occurrence
				n++
			}
		}
		switch {
		case simple && opts.Freq == rrule.YEARLY && len(opts.Bymonth) == 0:
			addMonthDay(period.Year(), date.Month(), date.Day(), addDay)
		case simple:
			for month := period; month.Before(periodEnd); month = month.AddDate(0, 1, 0) {
				addMonthDay(month.Year(), month.Month(), date.Day(), addDay)
			}
		default:
			for day := period; day.Before(periodEnd); day = day.AddDate(0, 0, 1) {
				addDay(day)
			}
		}
		clear(selected[:n])
		for _, pos := range opts.Bysetpos {
			if pos > 0 {
				pos--
			} else {
				pos += n
			}
			if pos >= 0 && pos < n {
				selected[pos] = true
			}
		}
		for i, at := range candidates[:n] {
			if len(opts.Bysetpos) != 0 && !selected[i] || at.Before(start) {
				continue
			}
			if !at.Before(before) || !opts.Until.IsZero() && at.After(opts.Until) {
				return nil
			}
			if err := emit(at); err != nil {
				return err
			}
			if remaining > 0 {
				remaining--
				if remaining == 0 {
					return nil
				}
			}
		}
		period = advancePeriod(period, opts.Freq, opts.Interval)
	}
	return nil
}

func addMonthDay(year int, month time.Month, day int, add func(time.Time)) {
	candidate := time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	if candidate.Month() == month {
		add(candidate)
	}
}

func weekday(day time.Time) int { return (int(day.Weekday()) + 6) % 7 }

func advancePeriod(first time.Time, freq rrule.Frequency, count int) time.Time {
	switch freq {
	case rrule.YEARLY:
		return first.AddDate(count, 0, 0)
	case rrule.MONTHLY:
		return first.AddDate(0, count, 0)
	case rrule.WEEKLY:
		return first.AddDate(0, 0, count*7)
	default:
		return first.AddDate(0, 0, count)
	}
}

func feedRuleOptions(raw string, start time.Time) (*rrule.ROption, error) {
	seen := map[string]bool{}
	for _, part := range strings.Split(raw, ";") {
		key, _, ok := strings.Cut(part, "=")
		if !ok || seen[key] {
			return nil, errRecurrence
		}
		seen[key] = true
		switch key {
		case "FREQ", "UNTIL", "COUNT", "INTERVAL", "BYDAY", "BYMONTH", "BYMONTHDAY", "BYYEARDAY", "BYSETPOS", "WKST":
		default:
			return nil, errRecurrence
		}
	}
	opts, err := rrule.StrToROptionInLocation(raw, start.Location())
	if err != nil || !seen["FREQ"] || opts.Freq > rrule.DAILY ||
		opts.Interval < 0 || opts.Interval > 10000 || seen["INTERVAL"] && opts.Interval == 0 ||
		seen["COUNT"] && (opts.Count <= 0 || seen["UNTIL"]) ||
		!opts.Until.IsZero() && opts.Until.Before(start) || opts.Wkst.N() != 0 ||
		len(opts.Bysetpos) > 0 && !(seen["BYDAY"] || seen["BYMONTH"] || seen["BYMONTHDAY"] || seen["BYYEARDAY"]) ||
		len(opts.Bymonthday) > 0 && opts.Freq == rrule.WEEKLY ||
		len(opts.Byyearday) > 0 && opts.Freq != rrule.YEARLY {
		return nil, errRecurrence
	}
	if opts.Interval == 0 {
		opts.Interval = 1
	}
	for _, check := range []struct {
		values   []int
		min, max int
	}{
		{opts.Bymonth, 1, 12}, {opts.Bymonthday, -31, 31}, {opts.Byyearday, -366, 366}, {opts.Bysetpos, -366, 366},
	} {
		for _, n := range check.values {
			if n == 0 || n < check.min || n > check.max {
				return nil, errRecurrence
			}
		}
	}
	for _, day := range opts.Byweekday {
		if n := day.N(); n != 0 && (opts.Freq > rrule.MONTHLY || n < -53 || n > 53) {
			return nil, errRecurrence
		}
	}
	return opts, nil
}

func ruleDay(opts *rrule.ROption, start, day time.Time) bool {
	if len(opts.Bymonth) > 0 && !slices.Contains(opts.Bymonth, int(day.Month())) {
		return false
	}
	monthDays := time.Date(day.Year(), day.Month()+1, 0, 0, 0, 0, 0, time.UTC).Day()
	yearDays := time.Date(day.Year(), 12, 31, 0, 0, 0, 0, time.UTC).YearDay()
	if !matchesDayNumber(opts.Bymonthday, day.Day(), monthDays) || !matchesDayNumber(opts.Byyearday, day.YearDay(), yearDays) {
		return false
	}
	if len(opts.Byweekday) != 0 {
		for _, rule := range opts.Byweekday {
			if rule.Day() != weekday(day) {
				continue
			}
			if rule.N() == 0 {
				return true
			}
			pos, days := day.Day(), monthDays
			if opts.Freq == rrule.YEARLY && len(opts.Bymonth) == 0 {
				pos, days = day.YearDay(), yearDays
			}
			if rule.N() == (pos-1)/7+1 || rule.N() == -((days-pos)/7+1) {
				return true
			}
		}
		return false
	}
	if len(opts.Bymonthday) == 0 && len(opts.Byyearday) == 0 {
		switch opts.Freq {
		case rrule.YEARLY:
			return day.Day() == start.Day() && (len(opts.Bymonth) > 0 || day.Month() == start.Month())
		case rrule.MONTHLY:
			return day.Day() == start.Day()
		case rrule.WEEKLY:
			return day.Weekday() == start.Weekday()
		}
	}
	return true
}

func matchesDayNumber(options []int, day, days int) bool {
	return len(options) == 0 || slices.Contains(options, day) || slices.Contains(options, day-days-1)
}
