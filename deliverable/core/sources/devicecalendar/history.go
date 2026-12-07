package devicecalendar

import (
	"context"
	"sort"
	"strconv"
	"strings"

	"most/core/people"
	"most/core/store"
)

// HistoryResult is what one history page counted.
type HistoryResult struct {
	// Events is the instances read in included calendars; Counted those new to their account.
	Events  int `json:"events"`
	Counted int `json:"counted"`
}

// History counts one page of older instances for the graph history pass (directory.md "History
// pass"): who attended together, never the events themselves. Only calendars the user reads count.
// An instance that was cancelled, that the user declined or that starts after now is counted for no
// one. It writes no item, conversation or account.
func History(ctx context.Context, st *store.Store, req *Request, now int64) (*HistoryResult, error) {
	if req.Network == "" {
		req.Network = NetworkAndroid
	}
	prefs, err := st.Prefs(ctx, PrefScope)
	if err != nil {
		return nil, err
	}
	cals := map[string]Calendar{}
	for _, cal := range req.Calendars {
		if Included(cal, prefs) {
			cals[cal.ID] = cal
		}
	}
	res := &HistoryResult{}
	byAccount := map[string][]store.CalendarHistoryEvent{}
	idents := map[string]int64{}
	for i := range req.Instances {
		in := &req.Instances[i]
		cal, ok := cals[in.CalendarID]
		if !ok || in.EventID == "" {
			continue
		}
		res.Events++
		acc := AccountID(req.Network, cal.AccountType, cal.AccountName)
		ev, err := historyEvent(ctx, st, req, acc, cal, in, now, idents)
		if err != nil {
			return res, err
		}
		byAccount[acc] = append(byAccount[acc], ev)
	}
	accs := make([]string, 0, len(byAccount))
	for acc := range byAccount {
		accs = append(accs, acc)
	}
	sort.Strings(accs)
	for _, acc := range accs {
		n, err := st.RecordCalendarHistory(ctx, acc, byAccount[acc])
		if err != nil {
			return res, err
		}
		res.Counted += n
	}
	return res, nil
}

// historyEvent is one instance as the history pass counts it, keyed like its stored item.
func historyEvent(ctx context.Context, st *store.Store, req *Request, acc string, cal Calendar, in *Instance, now int64,
	idents map[string]int64) (store.CalendarHistoryEvent, error) {
	series := in.SeriesID
	if series == "" {
		series = in.EventID
	}
	ev := store.CalendarHistoryEvent{Key: convNativeID(acc, cal.ID, series) + "@" + strconv.FormatInt(in.Begin, 10), TS: in.Begin}
	organizer := strings.TrimSpace(in.Organizer)
	ev.FromMe = organizer == "" || isSelf(cal, organizer)
	selfStatus := statusName(in.SelfStatus)
	attendees := req.Attendees[in.EventID]
	resources := resourceAddresses(attendees)
	// Addresses by their normalized form, each with the address as the event gives it.
	emails := map[string]string{}
	if norm := people.NormalizeEmail(organizer); !ev.FromMe && norm != "" && !resources[norm] {
		emails[norm] = organizer
	}
	for _, a := range attendees {
		email := strings.TrimSpace(a.Email)
		norm := people.NormalizeEmail(email)
		if norm == "" || resources[norm] {
			continue
		}
		if isSelf(cal, email) {
			if selfStatus == "" {
				selfStatus = statusName(a.Status)
			}
			continue
		}
		emails[norm] = email
	}
	ev.Skip = in.Status == 2 || selfStatus == "declined" || in.Begin > now || len(emails) > store.CalendarMaxAttendees
	if ev.Skip {
		return ev, nil
	}
	for _, email := range emails {
		id, err := identity(ctx, st, idents, email, attendeeName(attendees, email))
		if err != nil {
			return ev, err
		}
		if id != 0 {
			ev.Others = append(ev.Others, id)
		}
	}
	return ev, nil
}

// attendeeName is the name an event's attendee list gives an address, "" when none.
func attendeeName(list []Attendee, email string) string {
	for _, a := range list {
		if strings.EqualFold(strings.TrimSpace(a.Email), email) {
			return a.Name
		}
	}
	return ""
}
