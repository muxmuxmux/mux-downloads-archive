// Package devicecalendar writes the phone's own calendar (Android CalendarContract, later macOS
// EventKit) as event conversations and items (calendar-meetings.md "Phone calendar on Android"). The
// platform reads the calendars and every event instance in a window and sends them whole; Sync makes
// the store match that window exactly. Each event series is one conversation of kind "event"; each
// instance is one "event" item whose ts is its start. Attendees join the item as email identities,
// so an event lands in its attendee's person thread, and its keys feed dedup.Attach, so the
// invitation email, the event and the meeting are one activity.
package devicecalendar

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"most/core/dedup"
	"most/core/people"
	"most/core/store"
)

// Networks of the device calendars.
const (
	NetworkAndroid = "androidcalendar"
	NetworkMac     = "maccalendar"
)

// IdentityNetwork is the network of attendee identities: plain email addresses (data-model.md).
const IdentityNetwork = "email"

// PrefScope holds the calendar settings in most_pref: "cal/<id>" = "on" or "off" overrides a
// calendar's default, and "reminders" = "on" turns event reminders on.
const PrefScope = "calendar"

// Access levels of Android's CalendarContract.Calendars.CALENDAR_ACCESS_LEVEL.
const accessContributor = 500

// MaxDescription caps the stored description (calendar-meetings.md).
const MaxDescription = 2000

// Calendar is one calendar as the platform reads it.
type Calendar struct {
	ID           string `json:"id"`
	AccountName  string `json:"account_name"`
	AccountLabel string `json:"account_label,omitempty"`
	AccountType  string `json:"account_type"`
	Name         string `json:"name"`
	// Color is the calendar's colour as 0xAARRGGBB.
	Color   int64  `json:"color"`
	Owner   string `json:"owner"`
	Access  int    `json:"access"`
	Visible bool   `json:"visible"`
}

// Attendee is one attendee of an event.
type Attendee struct {
	Name  string `json:"name,omitempty"`
	Email string `json:"email"`
	// Status is Android's ATTENDEE_STATUS: 0 none, 1 accepted, 2 declined, 3 invited, 4 tentative.
	Status int `json:"status,omitempty"`
	// Organizer is true for the event's organizer.
	Organizer bool `json:"organizer,omitempty"`
	// Resource is a provider-designated room or other calendar resource.
	Resource bool `json:"resource,omitempty"`
}

// Instance is one occurrence of an event as the platform reads it.
type Instance struct {
	EventID    string `json:"event_id"`
	SeriesID   string `json:"series_id,omitempty"` // the recurring event an exception belongs to
	CalendarID string `json:"calendar_id"`
	Begin      int64  `json:"begin"`
	End        int64  `json:"end"`
	AllDay     bool   `json:"all_day,omitempty"`
	TZ         string `json:"tz,omitempty"`
	Title      string `json:"title"`
	Location   string `json:"location,omitempty"`
	// Description is the event's notes.
	Description string `json:"description,omitempty"`
	Organizer   string `json:"organizer,omitempty"`
	// Status is Android's event STATUS: 0 tentative, 1 confirmed, 2 cancelled.
	Status int `json:"status,omitempty"`
	// SelfStatus is the user's own ATTENDEE_STATUS.
	SelfStatus int  `json:"self_status,omitempty"`
	Recurring  bool `json:"recurring,omitempty"`
	// FirstOfSeries marks the first instance of a recurring series (its begin is the series' start).
	FirstOfSeries bool   `json:"first_of_series,omitempty"`
	UID           string `json:"uid,omitempty"`
	// Daily marks an instance of a series that repeats every day (RRULE FREQ=DAILY).
	Daily bool `json:"daily,omitempty"`
}

// Request is one full read of the device calendar.
type Request struct {
	Network     string `json:"network"`
	WindowStart int64  `json:"window_start"`
	WindowEnd   int64  `json:"window_end"`
	// Zone is the phone's time zone, for the midnight a daily meeting surfaces at.
	Zone      string     `json:"zone,omitempty"`
	Calendars []Calendar `json:"calendars"`
	Instances []Instance `json:"instances"`
	// Attendees and Reminders are keyed by event ID (an instance's EventID).
	Attendees map[string][]Attendee `json:"attendees,omitempty"`
	Reminders map[string][]int      `json:"reminders,omitempty"`
}

// Person is an organizer or attendee as stored in the payload.
type Person struct {
	Name     string `json:"name,omitempty"`
	Email    string `json:"email"`
	Status   string `json:"status,omitempty"`
	Resource bool   `json:"resource,omitempty"`
}

// Payload is what an event item stores (data-model.md "Item").
type Payload struct {
	CalendarID  string   `json:"calendar_id"`
	Calendar    string   `json:"calendar"`
	Color       string   `json:"color,omitempty"`
	EventID     string   `json:"event_id"`
	Title       string   `json:"title"`
	Start       int64    `json:"start"`
	End         int64    `json:"end"`
	AllDay      bool     `json:"all_day,omitempty"`
	TZ          string   `json:"tz,omitempty"`
	Location    string   `json:"location,omitempty"`
	Description string   `json:"description,omitempty"`
	Organizer   *Person  `json:"organizer,omitempty"`
	Attendees   []Person `json:"attendees,omitempty"`
	// SelfStatus is the user's RSVP: accepted, tentative, declined, invited or "".
	SelfStatus string `json:"self_status,omitempty"`
	FromMe     bool   `json:"organized_by_me,omitempty"`
	Reminders  []int  `json:"reminders,omitempty"`
	Cancelled  bool   `json:"cancelled,omitempty"`
	Recurring  bool   `json:"recurring,omitempty"`
	UID        string `json:"uid,omitempty"`
	JoinURL    string `json:"join_url,omitempty"`
	JoinKind   string `json:"join_kind,omitempty"`
	Daily      bool   `json:"daily,omitempty"`
	// SurfaceAt is when the event enters the inbox (calendar-meetings.md "Surfacing").
	SurfaceAt int64 `json:"surface_at"`
}

// SurfaceAt is when an instance enters the inbox (calendar-meetings.md "Surfacing"): an all-day
// event at the midnight its day starts, any other instance at its earliest alert (reminders are
// minutes before the start), or at its start when it has none. A daily series is no exception.
func SurfaceAt(in *Instance, reminders []int, loc *time.Location) int64 {
	if in.AllDay {
		t := time.UnixMilli(in.Begin).In(loc)
		return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc).UnixMilli()
	}
	return in.Begin - int64(SurfaceLeadMinutes(reminders))*time.Minute.Milliseconds()
}

// SurfaceLeadMinutes is how many minutes before its start a timed instance surfaces: its earliest
// alert, or 0 without one. Negative minutes are not alerts.
func SurfaceLeadMinutes(reminders []int) int {
	lead := 0
	for _, m := range reminders {
		lead = max(lead, m)
	}
	return lead
}

// Result says what a sync changed.
type Result struct {
	Calendars int `json:"calendars"`
	Events    int `json:"events"`
	Added     int `json:"added"`
	Changed   int `json:"changed"`
	Removed   int `json:"removed"`
	// Accounts lists the calendar accounts the sync wrote or removed.
	Accounts []string `json:"accounts"`
}

// Account states of a device calendar (calendar-meetings.md).
const (
	StateSynced    = "CONNECTED"
	StateAccessOff = "CALENDAR_OFF"
	StateError     = "UNKNOWN_ERROR"
)

// AccountID is the most account of one phone account's calendars.
func AccountID(network, accountType, accountName string) string {
	return network + ":" + accountType + "/" + accountName
}

func statusName(s int) string {
	switch s {
	case 1:
		return "accepted"
	case 2:
		return "declined"
	case 3:
		return "invited"
	case 4:
		return "tentative"
	}
	return ""
}

func colorHex(argb int64) string {
	if argb == 0 {
		return ""
	}
	return fmt.Sprintf("#%06X", argb&0xFFFFFF)
}

// Included reports whether a calendar is read: the user's switch, else visible calendars the user
// owns or can edit (calendar-meetings.md "Which calendars").
func Included(cal Calendar, prefs map[string]string) bool {
	switch prefs["cal/"+cal.ID] {
	case "on":
		return true
	case "off":
		return false
	}
	return cal.Visible && cal.Access >= accessContributor
}

// Sync writes one full read of the device calendar.
func Sync(ctx context.Context, st *store.Store, req *Request) (*Result, error) {
	if req.Network == "" {
		req.Network = NetworkAndroid
	}
	prefs, err := st.Prefs(ctx, PrefScope)
	if err != nil {
		return nil, err
	}
	loc := time.Local
	if req.Zone != "" {
		if l, err := time.LoadLocation(req.Zone); err == nil {
			loc = l
		}
	}
	res := &Result{Accounts: []string{}}
	cals := map[string]Calendar{}
	accounts := map[string]Calendar{} // account ID → one of its calendars, for the names
	for _, cal := range req.Calendars {
		accounts[AccountID(req.Network, cal.AccountType, cal.AccountName)] = cal
		if Included(cal, prefs) {
			cals[cal.ID] = cal
		}
	}
	res.Calendars = len(cals)

	// Remove accounts that the provider no longer has. An account with hidden calendars remains configurable.
	existing, err := st.ListAccountsByNetwork(ctx, req.Network)
	if err != nil {
		return nil, err
	}
	for _, a := range existing {
		if _, ok := accounts[a.ID]; !ok {
			if err = st.DeleteAccountData(ctx, a.ID); err != nil {
				return res, err
			}
			res.Accounts = append(res.Accounts, a.ID)
		}
	}
	for id, cal := range accounts {
		label := cal.AccountName
		if req.Network == NetworkMac && cal.AccountLabel != "" {
			label = cal.AccountLabel
		}
		if err = st.UpsertAccount(ctx, &store.Account{ID: id, Kind: "calendar", Network: req.Network,
			LoginID: cal.AccountName, RemoteName: label}); err != nil {
			return res, err
		}
	}

	seen := map[string]bool{}
	counts := map[string]int{}
	byAccount := map[string][]Instance{}
	for _, in := range req.Instances {
		cal, ok := cals[in.CalendarID]
		if !ok || in.EventID == "" {
			continue
		}
		acc := AccountID(req.Network, cal.AccountType, cal.AccountName)
		byAccount[acc] = append(byAccount[acc], in)
	}
	idents := map[string]int64{}
	for acc, list := range byAccount {
		// Later instances last, so a series' title is its latest instance's.
		sort.Slice(list, func(i, j int) bool { return list[i].Begin < list[j].Begin })
		for i := range list {
			in := &list[i]
			cal := cals[in.CalendarID]
			native, err := writeInstance(ctx, st, req, loc, acc, cal, in, idents, res)
			if err != nil {
				return res, err
			}
			seen[native] = true
			counts[acc]++
			res.Events++
		}
	}

	// Instances in the window that are no longer on the phone, and conversations of calendars that
	// are off, go; older instances stay as history.
	for acc := range accounts {
		refs, err := st.AccountItemsBetween(ctx, acc, req.WindowStart, req.WindowEnd)
		if err != nil {
			return res, err
		}
		for _, r := range refs {
			if !seen[r.NativeID] {
				if err = st.DeleteItem(ctx, r.ID); err != nil {
					return res, err
				}
				res.Removed++
			}
		}
		convs, err := st.ConversationNativeIDsOfAccount(ctx, acc)
		if err != nil {
			return res, err
		}
		for native, id := range convs {
			if _, ok := cals[calendarOf(native)]; !ok {
				if err = st.DeleteConversation(ctx, id); err != nil {
					return res, err
				}
			}
		}
		if _, err = st.DeleteEmptyConversations(ctx, acc); err != nil {
			return res, err
		}
		noun := "events"
		if counts[acc] == 1 {
			noun = "event"
		}
		if _, err = st.SetAccountState(ctx, acc, StateSynced, "", fmt.Sprintf("Synced %d %s", counts[acc], noun), ""); err != nil {
			return res, err
		}
		res.Accounts = append(res.Accounts, acc)
	}
	if _, err = st.RefreshEventActivity(ctx, time.Now().UnixMilli()); err != nil {
		return res, err
	}
	sort.Strings(res.Accounts)
	return res, nil
}

// convNativeID names an event series: "<account>/<calendar>/<series>".
func convNativeID(acc, calendarID, seriesID string) string {
	return acc + "/" + calendarID + "/" + seriesID
}

// calendarOf reads the calendar ID back from a conversation native ID.
func calendarOf(native string) string {
	parts := strings.Split(native, "/")
	if len(parts) < 3 {
		return ""
	}
	return parts[len(parts)-2]
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s + "…"
}

// isSelf reports whether an address is the calendar's own (its owner or account).
func isSelf(cal Calendar, email string) bool {
	m := people.MatchEmail(email)
	if m == "" {
		return false
	}
	return m == people.MatchEmail(cal.Owner) || m == people.MatchEmail(cal.AccountName)
}

// resourceAddresses keeps the provider's explicit resource flag for each attendee address.
func resourceAddresses(attendees []Attendee) map[string]bool {
	resources := map[string]bool{}
	for _, a := range attendees {
		if key := people.NormalizeEmail(a.Email); a.Resource && key != "" {
			resources[key] = true
		}
	}
	return resources
}

// writeInstance stores one instance and returns its item native ID.
func writeInstance(ctx context.Context, st *store.Store, req *Request, loc *time.Location, acc string, cal Calendar, in *Instance,
	idents map[string]int64, res *Result) (string, error) {
	series := in.SeriesID
	if series == "" {
		series = in.EventID
	}
	convNative := convNativeID(acc, cal.ID, series)
	native := convNative + "@" + strconv.FormatInt(in.Begin, 10)
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = "(no title)"
	}

	p := Payload{
		CalendarID: cal.ID, Calendar: cal.Name, Color: colorHex(cal.Color), EventID: in.EventID, Title: title,
		Start: in.Begin, End: in.End, AllDay: in.AllDay, TZ: in.TZ, Location: strings.TrimSpace(in.Location),
		Description: truncate(strings.TrimSpace(in.Description), MaxDescription),
		SelfStatus:  statusName(in.SelfStatus), Cancelled: in.Status == 2, Recurring: in.Recurring || in.SeriesID != "",
		UID: strings.TrimSpace(in.UID), Reminders: req.Reminders[in.EventID], Daily: in.Daily, SurfaceAt: SurfaceAt(in, req.Reminders[in.EventID], loc),
	}
	p.JoinURL, p.JoinKind = dedup.JoinLink(in.Location, in.Description)
	organizer := strings.TrimSpace(in.Organizer)
	attendees := req.Attendees[in.EventID]
	resources := resourceAddresses(attendees)
	organizerIsResource := resources[people.NormalizeEmail(organizer)]
	p.FromMe = organizer == "" || isSelf(cal, organizer)
	var others []Person
	var organizerName string
	for _, a := range attendees {
		email := strings.TrimSpace(a.Email)
		if people.NormalizeEmail(email) == "" {
			continue
		}
		if a.Organizer || strings.EqualFold(email, organizer) {
			organizerName = a.Name
		}
		if isSelf(cal, email) {
			if p.SelfStatus == "" {
				p.SelfStatus = statusName(a.Status)
			}
			continue
		}
		others = append(others, Person{Name: strings.TrimSpace(a.Name), Email: email, Status: statusName(a.Status),
			Resource: resources[people.NormalizeEmail(email)]})
	}
	sort.SliceStable(others, func(i, j int) bool { return strings.ToLower(others[i].Email) < strings.ToLower(others[j].Email) })
	p.Attendees = others
	if organizer != "" {
		p.Organizer = &Person{Name: organizerName, Email: organizer, Resource: organizerIsResource}
	}
	if p.FromMe {
		// The user's own event: the RSVP is implied.
		if p.SelfStatus == "" || p.SelfStatus == "invited" {
			p.SelfStatus = "accepted"
		}
	}
	payload, err := json.Marshal(p)
	if err != nil {
		return "", err
	}

	convID, created, err := st.EnsureConversation(ctx, convNative, acc, store.ConversationKindEvent)
	if err != nil {
		return "", err
	}
	if conv, err := st.GetConversation(ctx, convID); err != nil {
		return "", err
	} else if created || (conv != nil && conv.Title != title) {
		if err = st.SetConversationTitle(ctx, convID, title); err != nil {
			return "", err
		}
	}

	summary := "📅 " + title
	if p.Cancelled {
		summary = "📅 Cancelled: " + title
	}
	var senderID int64
	if !p.FromMe && organizer != "" && !organizerIsResource {
		if senderID, err = identity(ctx, st, idents, organizer, organizerName); err != nil {
			return "", err
		}
	}
	existing, err := st.ItemByNativeID(ctx, native)
	if err != nil {
		return "", err
	}
	var itemID int64
	if existing == nil {
		it := &store.Item{AccountID: acc, ConversationID: convID, Kind: "event", NativeID: native,
			FromMe: p.FromMe, TS: in.Begin, Summary: summary, Payload: payload}
		if senderID != 0 {
			it.SenderIdentityID = &senderID
		}
		if _, err = st.InsertItem(ctx, it, false); err != nil {
			return "", err
		}
		itemID = it.ID
		res.Added++
	} else {
		itemID = existing.ID
		if existing.Summary == summary && string(existing.Payload) == string(payload) {
			return native, nil
		}
		if err = st.UpdateItemContent(ctx, itemID, summary, payload, ""); err != nil {
			return "", err
		}
		if err = st.ClearItemIdentities(ctx, itemID); err != nil {
			return "", err
		}
		if organizerIsResource && existing.SenderIdentityID != nil {
			if _, err = st.DB.ExecContext(ctx, `UPDATE most_item SET sender_identity_id = NULL WHERE id = ?`, itemID); err != nil {
				return "", err
			}
		}
		if senderID != 0 {
			if err = st.AddItemIdentity(ctx, itemID, senderID, "from"); err != nil {
				return "", err
			}
		}
		res.Changed++
	}
	if senderID != 0 {
		if err = st.AddItemIdentity(ctx, itemID, senderID, "host"); err != nil {
			return "", err
		}
	}
	for _, a := range others {
		if a.Resource {
			continue
		}
		id, err := identity(ctx, st, idents, a.Email, a.Name)
		if err != nil {
			return "", err
		}
		if id != 0 && id != senderID {
			if err = st.AddItemIdentity(ctx, itemID, id, "attendee"); err != nil {
				return "", err
			}
		}
	}
	st.MarkThreadsDirty()
	activity, err := dedup.Attach(ctx, st, itemID, title, in.Begin, Keys(&p, in))
	if err != nil {
		return "", err
	}
	if activity != 0 && p.Cancelled {
		if err = dedup.MarkCancelled(ctx, st, activity); err != nil {
			return "", err
		}
	}
	return native, nil
}

// Keys are an instance's activity keys (calendar-meetings.md "Deduplication").
func Keys(p *Payload, in *Instance) []dedup.Key {
	var keys []dedup.Key
	start := time.UnixMilli(in.Begin)
	if p.UID != "" {
		if p.Recurring {
			keys = append(keys, dedup.ICalKey(p.UID, start))
			if in.FirstOfSeries {
				keys = append(keys, dedup.ICalKey(p.UID, time.Time{}))
			}
		} else {
			keys = append(keys, dedup.ICalKey(p.UID, time.Time{}))
		}
	}
	text := p.Location + "\n" + p.Description
	for _, id := range dedup.ZoomIDsFromText(text) {
		keys = append(keys, dedup.ZoomKey(id, start))
	}
	if !p.Recurring {
		for _, code := range dedup.MeetCodes(text) {
			keys = append(keys, dedup.MeetKey(code))
		}
	}
	return keys
}

// identity returns the email identity of an attendee, creating it with its email key.
func identity(ctx context.Context, st *store.Store, cache map[string]int64, email, name string) (int64, error) {
	norm := people.NormalizeEmail(email)
	if norm == "" || people.IsGitHubSystemAddress(norm) {
		return 0, nil
	}
	if id, ok := cache[norm]; ok {
		return id, nil
	}
	id, created, err := st.EnsureIdentity(ctx, IdentityNetwork, norm, "")
	if err != nil {
		return 0, err
	}
	if created {
		if err = st.AddIdentityKey(ctx, id, "email", norm); err != nil {
			return 0, err
		}
	}
	if name = strings.TrimSpace(name); name != "" && people.NormalizeEmail(name) == "" {
		if cur, err := st.GetIdentity(ctx, id); err == nil && cur != nil && cur.DisplayName == "" {
			if err = st.SetIdentityName(ctx, id, name); err != nil {
				return 0, err
			}
		}
	}
	cache[norm] = id
	return id, nil
}

// SetState records a state the platform reports for every calendar account of a network: access
// turned off (the accounts keep their history until access returns), or a failed sync.
func SetState(ctx context.Context, st *store.Store, network, state, msg string) ([]string, error) {
	accs, err := st.ListAccountsByNetwork(ctx, network)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, a := range accs {
		if _, err = st.SetAccountState(ctx, a.ID, state, "", msg, ""); err != nil {
			return ids, err
		}
		ids = append(ids, a.ID)
	}
	return ids, nil
}
