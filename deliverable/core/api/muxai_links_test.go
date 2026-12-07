package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"most/core/store"
	tb "most/core/toolbroker"
)

func TestMuxAILinksResolveExactTargets(t *testing.T) {
	f := newMCPFixture(t)
	ctx := context.Background()
	if err := f.s.UpsertAccount(ctx, &store.Account{ID: "gmail:me", Kind: "email", Network: "gmail"}); err != nil {
		t.Fatal(err)
	}
	thread, _, err := f.s.EnsureConversation(ctx, "synthetic-mail", "gmail:me", "email_thread")
	if err != nil {
		t.Fatal(err)
	}
	email := &store.Item{AccountID: "gmail:me", ConversationID: thread, Kind: "email", NativeID: "mail-1",
		TS: 3000, Summary: "Quarterly budget", Payload: json.RawMessage(`{"subject":"Quarterly budget","text":"Fictional numbers"}`)}
	if _, err := f.s.InsertItem(ctx, email, false); err != nil {
		t.Fatal(err)
	}
	// Seed the existing person/thread association without invoking a connector.
	res, err := f.s.DB.ExecContext(ctx, "INSERT INTO most_person(display_name) VALUES ('Alice')")
	if err != nil {
		t.Fatal(err)
	}
	personID, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.SetConversationThreadPerson(ctx, f.signal, personID); err != nil {
		t.Fatal(err)
	}
	const calendarAccount = "calendar:fixture"
	if err := f.s.UpsertAccount(ctx, &store.Account{ID: calendarAccount, Kind: "calendar", Network: "calendar"}); err != nil {
		t.Fatal(err)
	}
	eventChat, _, err := f.s.EnsureConversation(ctx, "booking", calendarAccount, store.ConversationKindEvent)
	if err != nil {
		t.Fatal(err)
	}
	event := &store.Item{AccountID: calendarAccount, ConversationID: eventChat, Kind: "event", NativeID: "event-1",
		TS: time.Now().Add(-time.Hour).UnixMilli(), Summary: "Planning",
		Payload: json.RawMessage(`{"calendar_id":"work","title":"Planning"}`)}
	if _, err := f.s.InsertItem(ctx, event, false); err != nil {
		t.Fatal(err)
	}
	profile := store.GlobalProfile
	grant := tb.Grant{Profiles: []string{profile}, AllAccounts: true, Scopes: tb.ReadScopes}
	p, err := f.c.broker.Open(tb.Session{Source: tb.SourceMuxAI, ID: "fixture-turn", Grant: grant})
	if err != nil {
		t.Fatal(err)
	}
	resolve := func(c *Core, url, profile string) (muxAILinkDestination, error) {
		raw, _ := json.Marshal(map[string]string{"link": url, "profile_id": profile})
		result, err := c.handle("muxai.resolve_link", raw)
		if err != nil {
			return muxAILinkDestination{}, err
		}
		return result.(muxAILinkDestination), nil
	}

	cases := []struct {
		tool, kind string
		args       map[string]any
		chat       int64
		person     int64
	}{
		{"mux.search_chats", "chat", map[string]any{"query": "Alice"}, f.signal, 0},
		{"mux.search_messages", "message", map[string]any{"query": "lunch", "chat_ids": []string{idStr(f.signal)}}, f.signal, 0},
		{"mux.search_email", "email", map[string]any{"query": "quarterly"}, thread, 0},
		{"mux.get_calendar_event", "event", map[string]any{"calendar_ref": calendarAccount + "|work", "event_ref": idStr(event.ID)}, eventChat, 0},
		{"mux.get_person", "person", map[string]any{"person_id": idStr(personID)}, 0, personID},
	}
	var messageLink, emailLink string
	for _, tc := range cases {
		t.Run(tc.kind, func(t *testing.T) {
			tc.args["profile_id"] = profile
			r := f.call(t, p, tc.tool, tc.args)
			if r.Error != nil || len(r.Records) == 0 {
				t.Fatalf("tool result: %v, records %d", r.Error, len(r.Records))
			}
			rec := r.Records[0]
			if !strings.HasPrefix(rec.LocalLink, muxAILinkPrefix) {
				t.Fatal("tool result has no local link")
			}
			// An uninitialized Core with the same local Store can still open a stored reply.
			reopened := &Core{Store: f.s, reads: f.s, ctx: ctx}
			d, err := resolve(reopened, rec.LocalLink, profile)
			if err != nil || d.ConversationID != tc.chat || d.PersonID != tc.person {
				t.Fatalf("resolve = %+v, %v", d, err)
			}
			if tc.kind == "message" || tc.kind == "email" || tc.kind == "event" {
				if d.Item == nil || idStr(d.Item.ID) != rec.ItemID || d.Item.Kind != tc.kind {
					t.Fatal("resolved the wrong stored item")
				}
				// Exact native timeline anchoring, including at an old timestamp.
				page, err := f.s.ChannelTimeline(ctx, tc.chat, store.TimelineQuery{AfterTS: d.Item.TS, AfterID: d.Item.ID, Limit: 1})
				if err != nil || len(page) != 1 || page[0].ID != d.Item.ID {
					t.Fatalf("timeline could not address the exact item: %v", err)
				}
			}
			if _, err := resolve(f.c, rec.LocalLink, store.EverythingProfile); err == nil {
				t.Fatal("link crossed profile boundaries")
			}
			if tc.kind == "message" {
				messageLink = rec.LocalLink
			}
			if tc.kind == "email" {
				emailLink = rec.LocalLink
			}
		})
	}
	if messageLink == "" || emailLink == "" {
		t.Fatal("missing fixture links")
	}
	token, _, _ := strings.Cut(strings.TrimPrefix(messageLink, muxAILinkPrefix), ".")
	if _, err := resolve(f.c, muxAILinkPrefix+token+"."+strings.Repeat("A", 43), profile); err == nil {
		t.Fatal("accepted a forged target")
	}
	if err := f.s.DeleteItem(ctx, email.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := resolve(f.c, emailLink, profile); err == nil {
		t.Fatal("opened a deleted item")
	}
	moved, err := f.s.CreateProfile(ctx, "Work", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.SetAccountMember(ctx, moved.ID, "signal:me", true); err != nil {
		t.Fatal(err)
	}
	if _, err := resolve(f.c, messageLink, profile); err == nil {
		t.Fatal("opened an item that moved out of its original profile")
	}
	if err := f.s.SetAccountMember(ctx, moved.ID, "signal:me", false); err != nil {
		t.Fatal(err)
	}
	if _, err := resolve(f.c, messageLink, profile); err != nil {
		t.Fatal("item should be accessible again in its original profile")
	}
	if err := f.s.DeleteAccountData(ctx, "signal:me"); err != nil {
		t.Fatal(err)
	}
	if _, err := resolve(f.c, messageLink, profile); err == nil {
		t.Fatal("opened a removed account's item")
	}
	external := f.open(t, grant)
	r := f.call(t, external, "mux.search_chats", map[string]any{"profile_id": profile})
	if r.Error != nil || len(r.Records) == 0 || r.Records[0].LocalLink != "" {
		t.Fatal("external MCP did not retain its original projection")
	}
}
