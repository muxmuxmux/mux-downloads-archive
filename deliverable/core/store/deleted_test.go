package store

import (
	"context"
	"encoding/json"
	"testing"
)

func deletedFixture(t *testing.T) (*Store, context.Context, int64) {
	t.Helper()
	s := openTest(t)
	ctx := context.Background()
	if err := s.UpsertAccount(ctx, &Account{ID: "signal:alice", Kind: "chat", Network: "signal"}); err != nil {
		t.Fatal(err)
	}
	conv, _, err := s.EnsureConversation(ctx, "!chat:most.local", "signal:alice", "dm")
	if err != nil {
		t.Fatal(err)
	}
	return s, ctx, conv
}

func addDeletionFixture(t *testing.T, s *Store, ctx context.Context, conv int64, item *Item) {
	t.Helper()
	item.AccountID, item.ConversationID, item.Kind = "signal:alice", conv, "message"
	if item.EventType == "" {
		item.EventType = "m.room.message"
	}
	if ok, err := s.InsertItem(ctx, item, true); err != nil || !ok {
		t.Fatalf("insert %s: %t, %v", item.NativeID, ok, err)
	}
}

func TestDeletedContentIsOnlyAvailableFromReveal(t *testing.T) {
	s, ctx, conv := deletedFixture(t)
	message := &Item{NativeID: "$message", Summary: "original fictional note", TS: 1,
		Payload: json.RawMessage(`{"msgtype":"m.text","body":"original fictional note"}`)}
	addDeletionFixture(t, s, ctx, conv, message)
	addDeletionFixture(t, s, ctx, conv, &Item{NativeID: "$edit", Summary: "edited fictional note", TS: 3,
		RelationType: "edit", RelatesTo: message.NativeID})
	if _, err := s.PutItemText(ctx, &ItemText{ItemID: message.ID, Kind: "transcript", Text: "derivedfiction"}); err != nil {
		t.Fatal(err)
	}
	// Deletion arrives with an older timestamp than the stored edit.
	revoke := &Item{NativeID: "$revoke", EventType: "m.room.redaction", RelationType: "redaction", RelatesTo: message.NativeID, TS: 2}
	addDeletionFixture(t, s, WithMessageDeletion(ctx, "", true, false, nil), conv, revoke)
	addDeletionFixture(t, s, ctx, conv, &Item{NativeID: "$lateedit", Summary: "late fictional note", TS: 4,
		RelationType: "edit", RelatesTo: message.NativeID})

	items, err := s.ListItems(ctx, conv, 0, 10)
	if err != nil || len(items) != 1 || !items[0].Redacted || !items[0].HasDeletedContent ||
		items[0].Summary != "" || string(items[0].Payload) != "{}" {
		t.Fatalf("timeline = %+v, %v", items, err)
	}
	for _, nativeID := range []string{message.NativeID, "$edit", "$lateedit"} {
		stored, err := s.ItemByNativeID(ctx, nativeID)
		if err != nil || stored == nil || stored.Summary != "" || stored.BlobRef != "" || string(stored.Payload) != "{}" {
			t.Fatalf("canonical %s = %+v, %v", nativeID, stored, err)
		}
	}
	if _, err = s.PutItemText(ctx, &ItemText{ItemID: message.ID, Kind: "transcript", Text: "derivedfiction"}); err != nil {
		t.Fatal(err)
	}
	if texts, err := s.ItemTexts(ctx, []int64{message.ID}); err != nil || len(texts) != 0 {
		t.Fatalf("cached text = %v, %v", texts, err)
	}
	for _, query := range []string{"fictional", "derivedfiction"} {
		if hits, err := s.Search(ctx, query, 10); err != nil || len(hits) != 0 {
			t.Fatalf("search = %v, %v", hits, err)
		}
	}
	if chat, err := s.GetConversation(ctx, conv); err != nil || chat.UnreadCount != 1 || chat.LastActivityTS != 1 {
		t.Fatalf("chat = %+v, %v", chat, err)
	}
	if got, err := s.RevealDeletedContent(ctx, conv+1, message.ID); err != nil || got != nil {
		t.Fatalf("wrong conversation reveal = %+v, %v", got, err)
	}
	if got, err := s.RevealDeletedContent(ctx, conv, message.ID); err != nil || got == nil || got.Body != "edited fictional note" {
		t.Fatalf("reveal = %+v, %v", got, err)
	}
	if err = s.DeleteItemForMe(ctx, message.NativeID); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = s.DB.QueryRow(`SELECT COUNT(*) FROM most_deleted_content`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("retained rows after local deletion = %d, %v", count, err)
	}
}

func TestDeletedContentRequiresAvailableEligibleContent(t *testing.T) {
	for _, tc := range []struct {
		name         string
		payload      string
		missingMedia bool
		early        bool
		expiring     bool
		optOut       bool
		want         bool
	}{
		{name: "local photo", payload: `{"msgtype":"m.image","info":{"mimetype":"image/png"}}`, want: true},
		{name: "missing photo", payload: `{"msgtype":"m.image","info":{"mimetype":"image/png"}}`, missingMedia: true},
		{name: "view once", payload: `{"msgtype":"m.image","info":{"mimetype":"image/png"},"com.beeper.view_limited":{"max_views":1}}`},
		{name: "out of order", payload: `{"msgtype":"m.text","body":"fictional"}`, early: true},
		{name: "disappearing", payload: `{"msgtype":"m.text","body":"fictional"}`, expiring: true},
		{name: "preference off", payload: `{"msgtype":"m.text","body":"fictional"}`, optOut: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, ctx, conv := deletedFixture(t)
			if _, err := s.DB.Exec(`CREATE TABLE disappearing_message (bridge_id TEXT, mxid TEXT)`); err != nil {
				t.Fatal(err)
			}
			if tc.expiring {
				if _, err := s.DB.Exec(`INSERT INTO disappearing_message VALUES ('signal', '$message')`); err != nil {
					t.Fatal(err)
				}
			}
			if tc.optOut {
				if err := s.SetKeepDeletedMessages(ctx, false); err != nil {
					t.Fatal(err)
				}
			}
			message := &Item{NativeID: "$message", Summary: "fictional", BlobRef: "local", Payload: json.RawMessage(tc.payload)}
			remove := func() {
				addDeletionFixture(t, s, WithMessageDeletion(ctx, "signal", true, false,
					func(ref string) bool { return ref == "local" && !tc.missingMedia }), conv,
					&Item{NativeID: "$remove", EventType: "m.room.redaction", RelationType: "redaction", RelatesTo: message.NativeID})
			}
			if tc.early {
				remove()
			}
			addDeletionFixture(t, s, ctx, conv, message)
			if !tc.early {
				remove()
			}
			got, err := s.RevealDeletedContent(ctx, conv, message.ID)
			if err != nil || (got != nil) != tc.want || got != nil && (got.BlobRef != "local" || got.MIME != "image/png") {
				t.Fatalf("reveal = %+v, %v", got, err)
			}
			if tc.early {
				chat, err := s.GetConversation(ctx, conv)
				if err != nil || chat.UnreadCount != 0 || chat.LastActivityTS != 0 {
					t.Fatalf("late original changed unread/activity: %+v, %v", chat, err)
				}
			}
		})
	}
}

func TestDeletedContentAfterConfirmedSendOnly(t *testing.T) {
	s, ctx, conv := deletedFixture(t)
	message := &Item{NativeID: "$message", Summary: "fictional", Payload: json.RawMessage(`{"msgtype":"m.text"}`)}
	addDeletionFixture(t, s, ctx, conv, message)
	addDeletionFixture(t, s, ctx, conv, &Item{NativeID: "$delete", EventType: "m.room.redaction", SendStatus: "pending",
		RelationType: "redaction", RelatesTo: message.NativeID, FromMe: true})
	cc := WithMessageDeletion(ctx, "", true, false, nil)
	for _, status := range []string{"pending", "retrying", "failed"} {
		if _, err := s.SetItemSendStatus(cc, "$delete", status, ""); err != nil {
			t.Fatal(err)
		}
		items, err := s.ListItems(ctx, conv, 0, 10)
		if err != nil || len(items) != 1 || items[0].Redacted || items[0].HasDeletedContent || items[0].Summary != "fictional" {
			t.Fatalf("timeline before confirmation (%s) = %+v, %v", status, items, err)
		}
	}
	for _, status := range []string{"sent", "delivered", "failed"} {
		if _, err := s.SetItemSendStatus(cc, "$delete", status, ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetKeepDeletedMessages(ctx, false); err != nil {
		t.Fatal(err)
	}
	if got, err := s.RevealDeletedContent(ctx, conv, message.ID); err != nil || got != nil {
		t.Fatalf("reveal with preference off = %+v, %v", got, err)
	}
	if err := s.SetKeepDeletedMessages(ctx, true); err != nil {
		t.Fatal(err)
	}
	if got, err := s.RevealDeletedContent(ctx, conv, message.ID); err != nil || got == nil || got.Body != "fictional" {
		t.Fatalf("reveal after preference restored = %+v, %v", got, err)
	}
	addDeletionFixture(t, s, WithMessageDeletion(ctx, "", false, true, nil), conv,
		&Item{NativeID: "$expire", EventType: "m.room.redaction", RelationType: "redaction", RelatesTo: message.NativeID})
	if got, err := s.RevealDeletedContent(ctx, conv, message.ID); err != nil || got != nil {
		t.Fatalf("reveal after expiration = %+v, %v", got, err)
	}
}

func TestDeletedContentDoesNotSurviveProviderHistoryRemoval(t *testing.T) {
	s, ctx, conv := deletedFixture(t)
	message := &Item{NativeID: "$message", Summary: "fictional", Payload: json.RawMessage(`{"msgtype":"m.text"}`)}
	addDeletionFixture(t, s, ctx, conv, message)
	addDeletionFixture(t, s, WithMessageDeletion(ctx, "", true, false, nil), conv,
		&Item{NativeID: "$delete", EventType: "m.room.redaction", RelationType: "redaction", RelatesTo: message.NativeID})
	if err := s.ArchiveRemovedConversation(ctx, conv); err != nil {
		t.Fatal(err)
	}
	if got, err := s.RevealDeletedContent(ctx, conv, message.ID); err != nil || got != nil {
		t.Fatalf("reveal after provider removed chat = %+v, %v", got, err)
	}
	if chat, err := s.GetConversation(ctx, conv); err != nil || chat == nil || !chat.Archived {
		t.Fatalf("chat = %+v, %v", chat, err)
	}
}
