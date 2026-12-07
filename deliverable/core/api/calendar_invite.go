package api

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"most/core/calendarinvite"
	"most/core/sources/devicecalendar"
	"most/core/sources/gmail"
	"most/core/store"
)

type emailCalendarCard struct {
	ItemID   int64                `json:"item_id"`
	Key      string               `json:"key"`
	Revision string               `json:"revision"`
	Event    calendarinvite.Event `json:"event"`
	Attendee string               `json:"attendee,omitempty"`
	Choice   string               `json:"choice,omitempty"`
	State    string               `json:"state,omitempty"`
	Reason   string               `json:"reason,omitempty"`
	CanReply bool                 `json:"can_reply"`
}

type calendarReplyTransport interface {
	Address() string
	CanSend() bool
	CalendarReplyID() string
	SubmitCalendarReply(calendarinvite.Event, string, string, time.Time) (string, error)
}

func (c *Core) calendarTransport(accountID string) calendarReplyTransport {
	if c.calendarReplyTransport != nil {
		return c.calendarReplyTransport(accountID)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if h := c.gmail[accountID]; h != nil {
		return h.acc
	}
	return nil
}

func (c *Core) handleEmailCalendar(method string, raw json.RawMessage) (any, error) {
	switch method {
	case "calendar.email_invites":
		p, err := parse[struct {
			ItemID int64 `json:"item_id"`
		}](raw)
		if err != nil {
			return nil, err
		}
		return c.emailCalendarCards(p.ItemID)
	case "calendar.email_invite_for_event":
		p, err := parse[struct {
			CalendarID    string `json:"calendar_id"`
			UID           string `json:"uid"`
			Organizer     string `json:"organizer"`
			OriginalStart int64  `json:"original_start"`
			AllDay        bool   `json:"all_day"`
		}](raw)
		if err != nil {
			return nil, err
		}
		return c.emailInviteForCalendarEvent(p.CalendarID, p.UID, p.Organizer, p.OriginalStart, p.AllDay)
	case "calendar.email_reply":
		p, err := parse[struct {
			ItemID    int64  `json:"item_id"`
			Key       string `json:"key"`
			Revision  string `json:"revision"`
			Choice    string `json:"choice"`
			Confirmed bool   `json:"confirmed"`
		}](raw)
		if err != nil {
			return nil, err
		}
		if !p.Confirmed || p.Choice != "accepted" && p.Choice != "tentative" && p.Choice != "declined" {
			return nil, errors.New("confirm the invitation response first")
		}
		return c.respondToCalendarInvite(p.ItemID, p.Key, p.Revision, p.Choice)
	}
	return nil, errors.New("unknown invitation action")
}

// readCalendarInvites indexes older cached MIME lazily without fetching remote content.
func (c *Core) readCalendarInvites(itemID int64) ([]store.CalendarInvite, error) {
	rows, err := c.Store.CalendarInvitesAt(c.ctx, itemID)
	if err != nil || len(rows) > 0 {
		return rows, err
	}
	it, p, err := c.emailItem(itemID)
	if err != nil || it.FromMe || it.Redacted || p.Truncated || (!p.Calendar && !hasCalendarAttachment(p)) {
		return nil, err
	}
	acc, err := c.Store.GetAccount(c.ctx, it.AccountID)
	if err != nil || acc == nil {
		return nil, err
	}
	raw := c.cachedRaw(it)
	if len(raw) == 0 {
		return nil, nil
	}
	parsed, err := gmail.Parse(raw)
	if err != nil {
		return nil, nil
	}
	rows = gmail.CalendarInvites(parsed, acc.LoginID, acc.Network)
	if err = c.Store.PutCalendarInvites(c.ctx, it, rows); err != nil {
		return nil, err
	}
	return c.Store.CalendarInvitesAt(c.ctx, itemID)
}

func hasCalendarAttachment(p *gmail.Payload) bool {
	for _, attachment := range p.Attachments {
		if strings.HasPrefix(strings.ToLower(attachment.Type), "text/calendar") ||
			strings.EqualFold(attachment.Type, "application/ics") ||
			strings.HasSuffix(strings.ToLower(attachment.Name), ".ics") {
			return true
		}
	}
	return false
}

func (c *Core) indexRelatedCalendarInvites(uid, account string) error {
	ids, err := c.Store.RelatedCalendarEmails(c.ctx, uid, account)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if _, err = c.readCalendarInvites(id); err != nil {
			// An email can be removed between the activity query and its read.
			if it, e := c.Store.GetItem(c.ctx, id); e == nil && it == nil {
				continue
			}
			return err
		}
	}
	return nil
}

func (c *Core) emailCalendarCards(itemID int64) ([]emailCalendarCard, error) {
	rows, err := c.readCalendarInvites(itemID)
	if err != nil {
		return nil, err
	}
	out := []emailCalendarCard{}
	for _, i := range rows {
		card, err := c.emailCalendarCard(i)
		if err != nil {
			return nil, err
		}
		out = append(out, card)
	}
	return out, nil
}

func (c *Core) emailCalendarCard(i store.CalendarInvite) (emailCalendarCard, error) {
	e := i.Event
	card := emailCalendarCard{ItemID: i.ItemID, Key: e.Key(), Revision: e.Revision(), Event: e, Attendee: i.Attendee}
	if e.Method == "CANCEL" {
		card.State = "cancelled"
		card.Reason = "This email is a cancellation."
		return card, nil
	}
	if !i.Authoritative {
		card.Reason = "mux couldn’t verify the organizer and invited account. Respond in your calendar app."
		return card, nil
	}
	if e.Unsupported {
		card.Reason = "This invitation uses timing or recurrence details mux can’t verify. Respond in your calendar app."
		return card, nil
	}
	if err := c.indexRelatedCalendarInvites(e.UID, i.AccountID); err != nil {
		return card, err
	}
	rows, err := c.Store.CalendarInviteVersions(c.ctx, i.AccountID, e.SeriesKey())
	if err != nil {
		return card, err
	}
	card.State, card.Reason = calendarRevisionState(e, rows)
	if card.State != "" {
		return card, nil
	}
	r, err := c.Store.CalendarReply(c.ctx, i.AccountID, e.Key())
	if err != nil {
		return card, err
	}
	card.Choice = e.Attendance[strings.ToLower(i.Attendee)]
	if r.SentRevision == e.Revision() {
		card.Choice = r.SentChoice
	}
	if r.Status == "sending" || r.Status == "uncertain" {
		card.State = "uncertain"
		card.Reason = "Delivery is unconfirmed. Check your sent mail or calendar before responding again."
		return card, nil
	}
	if r.Revision == e.Revision() && r.Status == "failed" {
		card.State = "failed"
		card.Reason = "The mail server did not accept the response. You can try again."
	}
	transport := c.calendarTransport(i.AccountID)
	if transport == nil || !transport.CanSend() || !strings.EqualFold(transport.Address(), i.Attendee) {
		card.Reason = "This account can’t send an invitation reply. Respond in your calendar app."
		return card, nil
	}
	card.CanReply = true
	return card, nil
}

func calendarRevisionState(e calendarinvite.Event, rows []store.CalendarInviteVersion) (string, string) {
	for _, other := range rows {
		sameEvent := e.Key() == other.Key
		cancelsSeries := e.Recurrence.Kind != "" && other.RecurrenceKind == "" && other.Method == "CANCEL"
		cancelsFuture := e.Recurrence.Kind != "" && other.Future && other.Method == "CANCEL" &&
			comparableRecurrence(e.Recurrence.Kind, other.RecurrenceKind) && e.Recurrence.Time >= other.RecurrenceTime
		if !sameEvent && !cancelsSeries && !cancelsFuture {
			continue
		}
		if other.Sequence < e.Sequence || other.Sequence == e.Sequence && other.Stamp < e.Stamp {
			continue
		}
		if other.Method == "CANCEL" {
			return "cancelled", "The organizer cancelled this meeting."
		}
		if other.Sequence > e.Sequence || other.Stamp > e.Stamp {
			return "updated", "The organizer sent a newer invitation. Respond to the latest request."
		}
		if sameEvent && other.Revision != e.Revision() {
			return "unavailable", "There are conflicting versions of this invitation. Respond in your calendar app."
		}
	}
	return "", ""
}

func comparableRecurrence(a, b string) bool {
	return a == b || (a == "zoned" || a == "utc") && (b == "zoned" || b == "utc")
}

func (c *Core) respondToCalendarInvite(itemID int64, key, revision, choice string) (*emailCalendarCard, error) {
	rows, err := c.readCalendarInvites(itemID)
	if err != nil {
		return nil, err
	}
	for _, i := range rows {
		if i.Event.Key() != key || i.Event.Revision() != revision {
			continue
		}
		card, err := c.emailCalendarCard(i)
		if err != nil {
			return nil, err
		}
		if card.Choice == choice {
			return &card, nil
		}
		if !card.CanReply {
			return &card, nil
		}
		transport := c.calendarTransport(i.AccountID)
		if transport == nil || !transport.CanSend() || !strings.EqualFold(transport.Address(), i.Attendee) {
			return nil, errors.New("the invited account can no longer send this response")
		}
		id := transport.CalendarReplyID()
		begun, err := c.Store.BeginCalendarReply(c.ctx, i, choice, id)
		if err != nil {
			return nil, err
		}
		if begun {
			status, submitErr := transport.SubmitCalendarReply(i.Event, choice, id, c.now())
			if submitErr != nil {
				c.log.Warn().Str("status", status).Msg("Calendar invitation reply was not confirmed")
			}
			if _, err = c.Store.FinishCalendarReply(c.ctx, i.AccountID, id, status); err != nil {
				return nil, err
			}
			c.publish(map[string]any{"type": "calendar.invites_changed"})
		}
		updated, err := c.emailCalendarCard(i)
		return &updated, err
	}
	return nil, errors.New("the reviewed invitation is no longer available")
}

func (c *Core) emailInviteForCalendarEvent(calendarID, uid, organizer string, originalStart int64, allDay bool) (*emailCalendarCard, error) {
	organizer = calendarinvite.Mailbox(organizer)
	if calendarID == "" || uid == "" || organizer == "" || originalStart <= 0 {
		return nil, nil
	}
	var calendars []devicecalendar.Calendar
	_, err := c.Store.SourceStateJSON(c.ctx, devicecalendar.NetworkAndroid, "calendars", &calendars)
	if err != nil {
		return nil, err
	}
	owner := ""
	for _, cal := range calendars {
		if cal.ID == calendarID && strings.EqualFold(cal.Owner, cal.AccountName) {
			owner = calendarinvite.Mailbox(cal.Owner)
			break
		}
	}
	if owner == "" {
		return nil, nil
	}
	if err = c.indexRelatedCalendarInvites(uid, ""); err != nil {
		return nil, err
	}
	rows, err := c.Store.CalendarInvitesForEvent(c.ctx, owner, uid, organizer)
	if err != nil {
		return nil, err
	}
	at := time.UnixMilli(originalStart).In(c.location())
	key := strconv.FormatInt(originalStart, 10)
	if allDay {
		key = at.Format("20060102")
	}
	floating := at.Format("20060102T150405")
	var candidate *store.CalendarInvite
	specific := false
	account := ""
	for _, row := range rows {
		e := row.Event
		match := e.Recurrence.Kind != "" && (e.Recurrence.Key() == key || e.Recurrence.Kind == "floating" && e.Recurrence.Key() == floating)
		startMatches := e.Start.Key() == key || e.Start.Kind == "floating" && e.Start.Key() == floating
		if !match && (e.Recurrence.Kind != "" || !e.Recurring && !startMatches && e.Method != "CANCEL") {
			continue
		}
		if account != "" && account != row.AccountID {
			return nil, nil
		}
		account = row.AccountID
		if candidate == nil || match && !specific {
			copy := row
			candidate = &copy
			specific = match
		}
	}
	if candidate == nil {
		return nil, nil
	}
	card, err := c.emailCalendarCard(*candidate)
	return &card, err
}
