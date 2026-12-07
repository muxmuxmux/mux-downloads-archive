package api

import (
	"encoding/json"
	"testing"

	"most/core/store"
)

func TestDirectSeenUsesLatestKnownRecipientAndProfile(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	for _, account := range []store.Account{
		{ID: "signal:personal", Network: "signal", LoginID: "self-personal", Kind: "chat"},
		{ID: "signal:work", Network: "signal", LoginID: "self-work", Kind: "chat"},
	} {
		if err := c.Store.UpsertAccount(ctx, &account); err != nil {
			t.Fatal(err)
		}
	}
	write := func(sql string, args ...any) {
		t.Helper()
		if _, err := c.Store.DB.ExecContext(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	write(`INSERT INTO most_identity (id, network, native_id, display_name, avatar) VALUES
		(1, 'signal', 'alice', 'Alice', 'mxc://fixture/raw'),
		(2, 'signal', 'bob', 'Bob', ''),
		(3, 'signal', 'self-personal', 'Self', '')`)
	write(`INSERT INTO most_person (id, display_name, avatar) VALUES (11, 'Alice', 'mxc://fixture/chosen')`)
	write(`INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (11, 1, 'manual')`)

	makeConversation := func(name, account, kind string, identities ...int64) int64 {
		t.Helper()
		id, _, err := c.Store.EnsureConversation(ctx, name, account, kind)
		if err != nil {
			t.Fatal(err)
		}
		for _, identity := range identities {
			if err := c.Store.AddConversationIdentity(ctx, id, identity); err != nil {
				t.Fatal(err)
			}
		}
		return id
	}
	own := makeConversation("personal", "signal:personal", "dm", 1, 3)
	work := makeConversation("work", "signal:work", "dm", 1)
	ambiguous := makeConversation("ambiguous", "signal:personal", "dm", 1, 2)
	group := makeConversation("group", "signal:personal", "group", 1)
	makeItem := func(id int64, account, native, status string, ts int64, outgoing bool) int64 {
		t.Helper()
		item := &store.Item{ConversationID: id, AccountID: account, NativeID: native, Kind: "message", TS: ts, FromMe: outgoing, SendStatus: status}
		if _, err := c.Store.InsertItem(ctx, item, false); err != nil {
			t.Fatal(err)
		}
		return item.ID
	}
	makeItem(own, "signal:personal", "older", "read", 10, true)
	personalAnchor := makeItem(own, "signal:personal", "read", "read", 10, true)
	makeItem(own, "signal:personal", "delivered", "delivered", 20, true)
	makeItem(own, "signal:personal", "incoming", "read", 30, false)
	workAnchor := makeItem(work, "signal:work", "work-read", "read", 10, true)
	makeItem(group, "signal:personal", "group-read", "read", 10, true)
	makeItem(ambiguous, "signal:personal", "ambiguous-read", "read", 10, true)

	positions := func(profile string) []store.GroupReadPosition {
		t.Helper()
		var rows []store.GroupReadPosition
		if err := json.Unmarshal(call(t, c, "chat.direct_seen", map[string]any{
			"conversation_ids": []int64{own, work, own, ambiguous, group}, "profile_id": profile,
		}), &rows); err != nil {
			t.Fatal(err)
		}
		return rows
	}
	all := positions("")
	if len(all) != 2 || all[0].ItemID != personalAnchor || all[1].ItemID != workAnchor {
		t.Fatalf("direct positions escaped their exact conversation or read status: %+v", all)
	}
	if all[0].IdentityID != 1 || all[0].Avatar != "mxc://fixture/chosen" || all[0].FallbackAvatar != "mxc://fixture/raw" {
		t.Fatalf("direct reader lost their known contact or network picture: %+v", all[0])
	}
	profile, err := c.Store.CreateProfile(ctx, "Work", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = c.Store.SetAccountMember(ctx, profile.ID, "signal:work", true); err != nil {
		t.Fatal(err)
	}
	if got := positions(profile.ID); len(got) != 1 || got[0].ItemID != workAnchor {
		t.Fatalf("direct positions escaped account scope: %+v", got)
	}
}
