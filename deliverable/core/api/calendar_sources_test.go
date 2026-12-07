package api

import (
	"encoding/json"
	"testing"
	"time"

	"most/core/dedup"
	"most/core/sources/devicecalendar"
	"most/core/store"
)

func TestCalendarSourcesUseExactOccurrenceAndProfile(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	const mailAccount = "fixture:mail"
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: mailAccount, Network: "gmail", Kind: "email"}); err != nil {
		t.Fatal(err)
	}
	mail, _, err := c.Store.EnsureConversation(ctx, "fixture-mail-thread", mailAccount, "email_thread")
	if err != nil {
		t.Fatal(err)
	}
	begin := time.Date(2026, time.June, 14, 15, 0, 0, 0, time.UTC).UnixMilli()
	invite := &store.Item{AccountID: mailAccount, ConversationID: mail,
		Kind: "email", NativeID: "fixture-invite", TS: begin - 1000}
	if _, err = c.Store.InsertItem(ctx, invite, false); err != nil {
		t.Fatal(err)
	}
	const ics = "BEGIN:VCALENDAR\nMETHOD:REQUEST\nBEGIN:VEVENT\nUID:fixture-uid\nDTSTART:20260614T150000Z\nEND:VEVENT\nEND:VCALENDAR\n"
	if _, err = dedup.Attach(ctx, c.Store, invite.ID, "Fixture invite", 0, dedup.KeysFromICS([]byte(ics))); err != nil {
		t.Fatal(err)
	}

	calendar := devicecalendar.Calendar{ID: "5", AccountName: "alex@example.com",
		AccountType: "com.google", Access: 700, Visible: true}
	request := &devicecalendar.Request{Network: devicecalendar.NetworkAndroid, Zone: "UTC",
		WindowStart: begin - 1000, WindowEnd: begin + 7_200_000, Calendars: []devicecalendar.Calendar{calendar},
		Instances: []devicecalendar.Instance{{EventID: "25", CalendarID: calendar.ID, Begin: begin,
			End: begin + 3_600_000, UID: "fixture-uid", Title: "Workshop"}}}
	if _, err = devicecalendar.Sync(ctx, c.Store, request); err != nil {
		t.Fatal(err)
	}
	if err = c.Store.SetSourceStateJSON(ctx, devicecalendar.NetworkAndroid, "calendars", request.Calendars); err != nil {
		t.Fatal(err)
	}
	account := devicecalendar.AccountID(devicecalendar.NetworkAndroid, calendar.AccountType, calendar.AccountName)
	itemID, err := c.Store.CalendarOccurrenceItemID(ctx, account, calendar.ID, "25", begin)
	if err != nil || itemID == 0 {
		t.Fatalf("occurrence %d: %v", itemID, err)
	}

	sources := func(params map[string]any) []store.ActivitySource {
		t.Helper()
		var result []store.ActivitySource
		if err := json.Unmarshal(call(t, c, "calendar.sources", params), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	occurrence := map[string]any{"account_id": account, "calendar_id": calendar.ID, "event_id": "25", "start": begin}
	for _, input := range []map[string]any{occurrence, {"item_id": itemID}} {
		if got := sources(input); len(got) != 1 || got[0].ItemID != invite.ID {
			t.Fatalf("sources for %v = %+v, want invite %d", input, got, invite.ID)
		}
	}
	occurrence["start"] = begin + 1000
	if got := sources(occurrence); len(got) != 0 {
		t.Fatalf("different occurrence returned %+v", got)
	}
	occurrence["start"] = begin
	profile, err := c.Store.CreateProfile(ctx, "Fixture profile", "", "")
	if err != nil {
		t.Fatal(err)
	}
	call(t, c, "profiles.set_account", map[string]any{"profile_id": profile.ID, "account_id": account, "member": true})
	occurrence["profile_id"] = store.GlobalProfile
	if got := sources(occurrence); len(got) != 0 {
		t.Fatalf("hidden calendar returned %+v", got)
	}
	occurrence["profile_id"] = profile.ID
	if got := sources(occurrence); len(got) != 0 {
		t.Fatalf("hidden invitation returned %+v", got)
	}
	call(t, c, "profiles.set_account", map[string]any{"profile_id": profile.ID, "account_id": mailAccount, "member": true})
	if got := sources(occurrence); len(got) != 1 || got[0].ItemID != invite.ID {
		t.Fatalf("profile-visible sources = %+v", got)
	}
}
