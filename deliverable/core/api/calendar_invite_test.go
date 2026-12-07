package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"most/core/calendarinvite"
	"most/core/sources/devicecalendar"
	"most/core/sources/gmail"
	"most/core/store"
)

type fakeCalendarSMTP struct {
	calls      int
	status     string
	lastID     string
	last       calendarinvite.Event
	lastChoice string
}

func (f *fakeCalendarSMTP) Address() string { return "alice@example.net" }
func (f *fakeCalendarSMTP) CanSend() bool   { return true }
func (f *fakeCalendarSMTP) CalendarReplyID() string {
	f.lastID = fmt.Sprintf("response-%d@example.net", f.calls+1)
	return f.lastID
}
func (f *fakeCalendarSMTP) SubmitCalendarReply(event calendarinvite.Event, choice, id string, at time.Time) (string, error) {
	f.calls++
	f.last, f.lastChoice = event, choice
	if f.status != "" {
		return f.status, errors.New("synthetic mail transport outcome")
	}
	return "sent", nil
}

func emailCalendarFixture(t *testing.T, c *Core, account, kind, uid, organizer string, seq int, stamp, start string) (*store.Item, emailCalendarCard) {
	t.Helper()
	var err error
	if acc, _ := c.Store.GetAccount(c.ctx, account); acc == nil {
		if err = c.Store.UpsertAccount(c.ctx, &store.Account{ID: account, Kind: "email", Network: "gmail", LoginID: "alice@example.net"}); err != nil {
			t.Fatal(err)
		}
	}
	conv, _, err := c.Store.EnsureConversation(c.ctx, account+"/fixture", account, "email_thread")
	if err != nil {
		t.Fatal(err)
	}
	item := &store.Item{
		AccountID: account, ConversationID: conv, Kind: "email", TS: time.Now().UnixMilli(),
		NativeID: fmt.Sprintf("%s/%s/%s/%s/%d", account, uid, organizer, kind, seq), Payload: json.RawMessage(`{"calendar":true}`),
	}
	if _, err = c.Store.InsertItem(c.ctx, item, false); err != nil {
		t.Fatal(err)
	}
	ics := fmt.Sprintf("BEGIN:VCALENDAR\r\nMETHOD:%s\r\nBEGIN:VEVENT\r\nUID:%s\r\nSEQUENCE:%d\r\n"+
		"DTSTAMP:%s\r\nDTSTART:%s\r\nORGANIZER:mailto:%s\r\nATTENDEE:mailto:alice@example.net\r\n"+
		"SUMMARY:Studio planning\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n", kind, uid, seq, stamp, start, organizer)
	rows := gmail.CalendarInvites(&gmail.Parsed{
		From: []gmail.Address{{Addr: organizer}}, To: []gmail.Address{{Addr: "alice@example.net"}},
		Auth:      gmail.AuthResult{DMARC: "pass", Domain: "example.com", Server: gmail.GmailAuthServID},
		Calendars: [][]byte{[]byte(ics)},
	}, "alice@example.net", "gmail")
	if len(rows) != 1 || !rows[0].Authoritative {
		t.Fatalf("invalid fixture: %+v", rows)
	}
	if err = c.Store.PutCalendarInvites(c.ctx, item, rows); err != nil {
		t.Fatal(err)
	}
	cards, err := c.emailCalendarCards(item.ID)
	if err != nil || len(cards) != 1 {
		t.Fatalf("cards: %+v %v", cards, err)
	}
	return item, cards[0]
}

func callEmailCalendarReply(t *testing.T, c *Core, card emailCalendarCard, choice string) emailCalendarCard {
	t.Helper()
	var response emailCalendarCard
	if err := json.Unmarshal(call(t, c, "calendar.email_reply", map[string]any{
		"item_id": card.ItemID, "key": card.Key, "revision": card.Revision, "choice": choice, "confirmed": true,
	}), &response); err != nil {
		t.Fatal(err)
	}
	return response
}

func TestCalendarEmailInvitationRSVPAndRevision(t *testing.T) {
	c, _ := newBareCore(t)
	fake := &fakeCalendarSMTP{}
	const account = "gmail:fixture"
	c.calendarReplyTransport = func(id string) calendarReplyTransport {
		if id == account {
			return fake
		}
		return nil
	}
	old, first := emailCalendarFixture(t, c, account, "REQUEST", "fixt@example.com", "bob@example.com", 1, "20261121T090000Z", "20261127T140000Z")
	if !first.CanReply || fake.calls != 0 {
		t.Fatalf("first card: %+v", first)
	}
	if got := callEmailCalendarReply(t, c, first, "accepted"); got.Choice != "accepted" || fake.calls != 1 || fake.last.Organizer != "bob@example.com" {
		t.Fatalf("accepted: %+v calls=%d", got, fake.calls)
	}
	callEmailCalendarReply(t, c, first, "accepted")
	if fake.calls != 1 {
		t.Fatal("duplicate acceptance was sent")
	}
	_, newer := emailCalendarFixture(t, c, account, "REQUEST", "fixt@example.com", "bob@example.com", 2, "20261123T090000Z", "20261128T140000Z")
	_, other := emailCalendarFixture(t, c, account, "REQUEST", "fixt@example.com", "alice2@example.com", 99, "20261124T090000Z", "20261128T140000Z")
	if !newer.CanReply || !other.CanReply {
		t.Fatalf("independent organizer/new revision: %+v %+v", newer, other)
	}
	if got := callEmailCalendarReply(t, c, first, "declined"); got.State != "updated" || fake.calls != 1 {
		t.Fatalf("old invitation was actionable: %+v", got)
	}
	cancelled, _ := emailCalendarFixture(t, c, account, "CANCEL", "fixt@example.com", "bob@example.com", 3, "20261125T090000Z", "20261128T140000Z")
	if got := callEmailCalendarReply(t, c, newer, "tentative"); got.State != "cancelled" || fake.calls != 1 {
		t.Fatalf("cancelled invitation was actionable: %+v", got)
	}
	if err := c.Store.DeleteItem(c.ctx, cancelled.ID); err != nil {
		t.Fatal(err)
	}
	if got := callEmailCalendarReply(t, c, newer, "tentative"); got.State != "cancelled" || fake.calls != 1 {
		t.Fatalf("removing the cancellation restored an old reply action: %+v", got)
	}
	event := first.Event
	if ok, err := c.Store.BeginCalendarReply(c.ctx, store.CalendarInvite{ItemID: old.ID, AccountID: account, Event: event}, "declined", "race-test@example.net"); err != nil || ok {
		t.Fatalf("stale revision was reserved: %v %v", ok, err)
	}
}

func TestCalendarEmailReplyUncertainAndNativeCalendarBinding(t *testing.T) {
	c, _ := newBareCore(t)
	fake := &fakeCalendarSMTP{status: "failed"}
	account := "gmail:fixture"
	c.calendarReplyTransport = func(string) calendarReplyTransport { return fake }
	_, card := emailCalendarFixture(t, c, account, "REQUEST", "one@example.com", "bob@example.com", 1, "20261121T090000Z", "20261127T140000Z")
	if got := callEmailCalendarReply(t, c, card, "tentative"); got.State != "failed" || !got.CanReply {
		t.Fatalf("definitive failure: %+v", got)
	}
	fake.status = "uncertain"
	if got := callEmailCalendarReply(t, c, card, "tentative"); got.State != "uncertain" || got.CanReply {
		t.Fatalf("uncertain delivery: %+v", got)
	}
	if got := callEmailCalendarReply(t, c, card, "declined"); got.CanReply || fake.calls != 2 {
		t.Fatalf("unknown submission allowed another reply: %+v calls=%d", got, fake.calls)
	}
	if changed, err := c.Store.FinishCalendarReply(c.ctx, account, fake.lastID, "sent"); err != nil || !changed {
		t.Fatalf("sent reconciliation: %v %v", changed, err)
	}
	cals := []devicecalendar.Calendar{
		{ID: "1", Owner: "alice@example.net", AccountName: "alice@example.net"},
		{ID: "2", Owner: "alice@example.net", AccountName: "bob@example.net"},
	}
	if err := c.Store.SetSourceStateJSON(c.ctx, devicecalendar.NetworkAndroid, "calendars", cals); err != nil {
		t.Fatal(err)
	}
	if got, err := c.emailInviteForCalendarEvent("1", card.Event.UID, "bob@example.com", card.Event.Start.Time, false); err != nil || got == nil || got.Choice != "tentative" || !got.CanReply {
		t.Fatalf("native match: %+v %v", got, err)
	}
	if got, err := c.emailInviteForCalendarEvent("2", card.Event.UID, "bob@example.com", card.Event.Start.Time, false); err != nil || got != nil {
		t.Fatalf("unowned calendar matched: %+v %v", got, err)
	}
}
