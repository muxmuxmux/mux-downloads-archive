package api

import (
	"encoding/json"
	"testing"
	"time"

	"most/core/store"
	trk "most/core/tracking"
)

func TestNotificationCategoryTypedItemsAndLocalOTP(t *testing.T) {
	c, events := newBareCore(t)
	ctx := c.ctx
	categories, err := c.notificationCategories(ctx)
	if err != nil || len(categories.Categories) != 7 {
		t.Fatalf("category defaults: %+v %v", categories, err)
	}
	for _, key := range noticeCategories {
		if !categories.allows(key, 0) {
			t.Fatalf("missing key disabled %s", key)
		}
	}
	setNoticeCategory(t, c, noticeChat, false)
	setNoticeCategory(t, c, noticeStays, false)
	for _, f := range []struct {
		network, conversation, item, kind, category string
		notify                                      bool
	}{
		{"gmessages", "dm", "message", "", noticeChat, false},
		{"gmail", "email_thread", "email", "", noticeEmail, true},
		{"tracking", "tracking", "tracking", trk.KindLodging, noticeStays, false},
		{"tracking", "tracking", "tracking", trk.KindDelivery, noticeShopping, true},
		{"tracking", "tracking", "tracking", trk.KindFlight, noticeFlights, true},
		{"tracking", "tracking", "tracking", trk.KindRide, noticeRides, true},
		{"tracking", "tracking", "tracking", trk.KindTrain, "", true},
	} {
		account := f.network + ":fixture"
		if err = c.Store.UpsertAccount(ctx, &store.Account{ID: account, Kind: f.conversation, Network: f.network}); err != nil {
			t.Fatal(err)
		}
		id, _, err := c.Store.EnsureConversation(ctx, f.network+"/"+f.kind, account, f.conversation)
		if err != nil {
			t.Fatal(err)
		}
		if f.kind != "" {
			if _, err = c.Store.DB.ExecContext(ctx, `INSERT INTO most_tracking(conversation_id, kind, created_ts, updated_ts)
				VALUES (?, ?, 1, 1)`, id, f.kind); err != nil {
				t.Fatal(err)
			}
		}
		item := &store.Item{AccountID: account, ConversationID: id, NativeID: "$" + f.network + "/" + f.kind, Kind: f.item,
			TS: time.Now().UnixMilli(), Summary: "Fixture message", Payload: json.RawMessage(`{}`)}
		if f.item == "message" {
			item.Payload = json.RawMessage(`{"msgtype":"m.text","body":"Your Example verification code is 654321. Do not share it."}`)
		}
		if inserted, err := c.Store.InsertItem(ctx, item, true); err != nil || !inserted {
			t.Fatalf("insert source fixture %s: %v", f.category, err)
		}
		(*sink)(c).ItemAdded(ctx, item, true)
		evt := lastEvent(events(), "item.added")
		category, _ := evt["category"].(string)
		if evt["notify"] != f.notify || category != f.category || evt["delivery"] != "loud" {
			t.Fatalf("master/category/delegated delivery for %s: %v %q %v", f.kind, evt["notify"], category, evt["delivery"])
		}
		if f.item == "message" && evt["otp"] == nil {
			t.Fatal("chat master removed the local code offer")
		}
		if conv, err := c.Store.GetConversation(ctx, id); err != nil || conv.UnreadCount != 1 {
			t.Fatalf("notice policy changed unread state: %v", err)
		}
	}
}

func setNoticeCategory(t *testing.T, c *Core, category string, enabled bool) {
	t.Helper()
	call(t, c, "notifications.category.set", map[string]any{"category": category, "enabled": enabled})
}

func TestNotificationCategorySummaryKeepsOtherCategoryAndSkipsBacklog(t *testing.T) {
	clock := newTestClock(time.Now().Truncate(time.Second))
	dir := t.TempDir()
	first := openCore(t, dir, clock, nil)
	setNoticeCategory(t, first.Core, noticeEmail, false)
	first.Shutdown()

	c := openCore(t, dir, clock, nil)
	defer c.Shutdown()
	if c.noticeAllowed(c.ctx, noticeEmail, 0) || !c.noticeAllowed(c.ctx, noticeChat, 0) {
		t.Fatal("the restored masters must be independent")
	}
	var profile store.Profile
	if err := json.Unmarshal(call(t, c.Core, "profiles.create", map[string]any{"name": "Work"}), &profile); err != nil {
		t.Fatal(err)
	}
	day := (int(clock.Now().In(c.location()).Weekday())+3)%7 + 1
	call(t, c.Core, "profiles.update", map[string]any{"id": profile.ID, "outside": "summary",
		"schedule": []map[string]any{{"days": []int{day}, "start": "10:00", "end": "11:00"}}})
	initial := clock.Now()
	var mailID int64
	for _, f := range []struct{ kind, network, item string }{{"dm", "whatsapp", "message"}, {"email_thread", "gmail", "email"}} {
		account := f.network + ":fixture"
		if err := c.Store.UpsertAccount(c.ctx, &store.Account{ID: account, Kind: f.item, Network: f.network}); err != nil {
			t.Fatal(err)
		}
		call(t, c.Core, "profiles.set_account", map[string]any{"profile_id": profile.ID, "account_id": account, "member": true})
		id, _, err := c.Store.EnsureConversation(c.ctx, "!"+f.network, account, f.kind)
		if err != nil {
			t.Fatal(err)
		}
		if inserted, err := c.Store.InsertItem(c.ctx, &store.Item{AccountID: account, ConversationID: id, Kind: f.item,
			NativeID: "$fixture/" + f.network, TS: initial.UnixMilli(), Summary: "Fixture message"}, true); err != nil || !inserted {
			t.Fatalf("insert held fixture %s: %v", f.network, err)
		}
		if f.item == "email" {
			mailID = id
		}
	}
	p, err := c.Store.GetProfile(c.ctx, profile.ID)
	if err != nil || p == nil {
		t.Fatalf("missing summary fixture: %v", err)
	}
	clock.Advance(time.Minute)
	c.announceSummary(c.ctx, p, false, initial.Add(-time.Second).UnixMilli(), clock.Now().UnixMilli())
	summary := lastEvent(c.Events(), "profiles.summary")
	if summary == nil || summary["total"] != float64(1) {
		t.Fatalf("Email off should leave the one Chat item: %+v", summary)
	}
	setNoticeCategory(t, c.Core, noticeEmail, true)
	if c.noticeAllowed(c.ctx, noticeEmail, initial.UnixMilli()) || !c.noticeAllowed(c.ctx, noticeEmail, clock.Now().UnixMilli()) {
		t.Fatal("Email re-enabled with an incorrect replay cutoff")
	}
	clock.Advance(time.Minute)
	c.announceSummary(c.ctx, p, false, initial.Add(-time.Second).UnixMilli(), clock.Now().UnixMilli())
	summary = lastEvent(c.Events(), "profiles.summary")
	if summary == nil || summary["total"] != float64(1) {
		t.Fatalf("old Email backlog returned on re-enable: %+v", summary)
	}
	if _, err := c.Store.InsertItem(c.ctx, &store.Item{AccountID: "gmail:fixture", ConversationID: mailID, Kind: "email",
		NativeID: "$new", TS: clock.Now().UnixMilli(), Summary: "New fixture email"}, true); err != nil {
		t.Fatal(err)
	}
	clock.Advance(time.Minute)
	c.announceSummary(c.ctx, p, false, initial.Add(-time.Second).UnixMilli(), clock.Now().UnixMilli())
	summary = lastEvent(c.Events(), "profiles.summary")
	if summary == nil || summary["total"] != float64(2) {
		t.Fatalf("new Email after re-enable did not join the summary: %+v", summary)
	}
}
