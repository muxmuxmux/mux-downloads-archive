package localmx

import (
	"context"
	"testing"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/format"
	"maunium.net/go/mautrix/id"

	"most/core/store"
)

// The bodies mautrix-whatsapp v0.2611.0 bridges with its undecryptable marker (pkg/connector/events.go).
const (
	waUndecryptableNotice = "Decrypting message from WhatsApp failed, waiting for sender to re-send... " +
		"([learn more](https://faq.whatsapp.com/general/security-and-privacy/seeing-waiting-for-this-message-this-may-take-a-while))"
	waViewOnceReceived = "You received a view once message. For added privacy, you can only open it on the WhatsApp app."
	waViewOnceSent     = "You sent a view once message from another device."
)

// TestMapUndecryptable: the WhatsApp placeholder is a pending item with a quiet text, a view-once
// notice is a final message, and an edit carries com.beeper.dont_render_edited.
func TestMapUndecryptable(t *testing.T) {
	notice := format.RenderMarkdown(waUndecryptableNotice, true, false)
	notice.MsgType = event.MsgNotice
	pending, _ := (&event.Content{Parsed: &notice, Raw: map[string]any{"fi.mau.whatsapp.undecryptable": true}}).MarshalJSON()
	cases := []struct {
		name, content string
		want          Mapped
	}{
		{"pending", string(pending), Mapped{Kind: store.KindPending, Summary: PendingSummary}},
		{"view once received", `{"msgtype":"m.notice","body":"` + waViewOnceReceived + `","fi.mau.whatsapp.undecryptable":true}`,
			Mapped{Kind: "message", Summary: ViewOnceSummary}},
		{"view once sent elsewhere", `{"msgtype":"m.notice","body":"` + waViewOnceSent + `","fi.mau.whatsapp.undecryptable":true}`,
			Mapped{Kind: "message", Summary: ViewOnceSentSummary}},
		{"Matrix message waiting for its key", `{"msgtype":"m.notice","body":"Waiting for this message's key","io.most.undecryptable":true}`,
			Mapped{Kind: store.KindPending, Summary: PendingKeySummary}},
		{"same notice without the marker stays a message", `{"msgtype":"m.notice","body":"Decrypting message from WhatsApp failed"}`,
			Mapped{Kind: "message", Summary: "Decrypting message from WhatsApp failed"}},
		{"recovery edit", `{"msgtype":"m.image","body":"* a.jpg","m.new_content":{"msgtype":"m.image","body":"a.jpg","filename":"a.jpg","url":"mxc://most.local/p"},` +
			`"m.relates_to":{"rel_type":"m.replace","event_id":"$p"},"com.beeper.dont_render_edited":true}`,
			Mapped{Kind: "message", Summary: "Photo", RelatesTo: "$p", RelationType: "edit", MediaURL: "mxc://most.local/p", DontRenderEdited: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := MapEvent("m.room.message", []byte(tc.content), "")
			if !ok || got != tc.want {
				t.Fatalf("MapEvent = %+v, %v; want %+v", got, ok, tc.want)
			}
		})
	}
}

// remote delivers a remote event from alice into a fake group and waits until bridgev2 handled it.
func (fb *fakeBridge) remote(t *testing.T, evt bridgev2.RemoteEvent) {
	t.Helper()
	if res := fb.br.QueueRemoteEvent(fb.login, evt); res.Error != nil {
		t.Fatal(res.Error)
	}
}

func (fb *fakeBridge) notice(key networkid.PortalKey, msgID, body string) *simplevent.Message[string] {
	return &simplevent.Message[string]{
		EventMeta: simplevent.EventMeta{
			Type: bridgev2.RemoteEventMessage, PortalKey: key, CreatePortal: true,
			Sender: bridgev2.EventSender{Sender: "alice"}, Timestamp: time.Now(),
		},
		ID: networkid.MessageID(msgID), Data: body,
		ConvertMessageFunc: func(_ context.Context, _ *bridgev2.Portal, _ bridgev2.MatrixAPI, data string) (*bridgev2.ConvertedMessage, error) {
			content := format.RenderMarkdown(data, true, false)
			content.MsgType = event.MsgNotice
			return &bridgev2.ConvertedMessage{Parts: []*bridgev2.ConvertedMessagePart{{
				Type: event.EventMessage, Content: &content, Extra: map[string]any{"fi.mau.whatsapp.undecryptable": true},
			}}}, nil
		},
	}
}

// edit replaces msgID's content as mautrix-whatsapp does; quiet adds com.beeper.dont_render_edited.
func (fb *fakeBridge) edit(key networkid.PortalKey, msgID, text string, quiet bool) *simplevent.Message[string] {
	return &simplevent.Message[string]{
		EventMeta: simplevent.EventMeta{
			Type: bridgev2.RemoteEventEdit, PortalKey: key, Sender: bridgev2.EventSender{Sender: "alice"}, Timestamp: time.Now(),
		},
		ID: networkid.MessageID(msgID), TargetMessage: networkid.MessageID(msgID), Data: text,
		ConvertEditFunc: func(_ context.Context, _ *bridgev2.Portal, _ bridgev2.MatrixAPI, existing []*database.Message, data string) (*bridgev2.ConvertedEdit, error) {
			part := &bridgev2.ConvertedEditPart{Part: existing[0], Type: event.EventMessage, Content: &event.MessageEventContent{MsgType: event.MsgText, Body: data}}
			if quiet {
				part.TopLevelExtra = map[string]any{"com.beeper.dont_render_edited": true}
			}
			return &bridgev2.ConvertedEdit{ModifiedParts: []*bridgev2.ConvertedEditPart{part}}, nil
		},
	}
}

func (r *recordingSink) lastAdded(nativeID id.EventID) (*store.Item, bool, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := len(r.added) - 1; i >= 0; i-- {
		if r.added[i].NativeID == string(nativeID) {
			return r.added[i], r.notified[i], true
		}
	}
	return nil, false, false
}

func (r *recordingSink) addedCount(nativeID id.EventID) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, it := range r.added {
		if it.NativeID == string(nativeID) {
			n++
		}
	}
	return n
}

// TestUndecryptableLifecycle runs mautrix-whatsapp's placeholder flow through a real bridgev2 portal: a
// placeholder is silent (no notification, unread count, activity or preview) and the re-sent message
// replaces it in place as a new incoming message that is not marked edited (chat-networks.md
// "WhatsApp messages waiting for decryption").
func TestUndecryptableLifecycle(t *testing.T) {
	ctx := context.Background()
	fb := startFakeBridge(t)
	key := networkid.PortalKey{ID: "group-wa", Receiver: fb.login.ID}
	room := fb.message(t, "group-wa", "first", "hello all")
	convID, _, _ := fb.st.ConversationIDByNativeID(ctx, string(room))
	_ = fb.st.MarkConversationRead(ctx, convID)
	before, _ := fb.st.GetConversation(ctx, convID)

	pendingID := DeterministicEventID(room, key, "undecryptable", "")
	fb.remote(t, fb.notice(key, "undecryptable", waUndecryptableNotice))
	waitFor(t, "the placeholder", func() bool { it, _ := fb.st.ItemByNativeID(ctx, string(pendingID)); return it != nil })

	it, _ := fb.st.ItemByNativeID(ctx, string(pendingID))
	if it.Kind != store.KindPending || it.Summary != PendingSummary {
		t.Fatalf("placeholder = %q %q", it.Kind, it.Summary)
	}
	if _, notified, ok := fb.sink.lastAdded(pendingID); !ok || notified {
		t.Fatalf("placeholder announced %v, notified %v", ok, notified)
	}
	conv, _ := fb.st.GetConversation(ctx, convID)
	if conv.UnreadCount != 0 || conv.Preview != "hello all" || conv.LastActivityTS != before.LastActivityTS {
		t.Fatalf("pending placeholder moved the conversation: unread %d, preview %q, activity %d -> %d",
			conv.UnreadCount, conv.Preview, before.LastActivityTS, conv.LastActivityTS)
	}
	if latest, _, _ := fb.st.LatestIncomingItem(ctx, convID); latest == string(pendingID) {
		t.Fatal("a read receipt would be sent for the placeholder")
	}

	// The sender's phone re-sends it: an edit marked com.beeper.dont_render_edited.
	fb.remote(t, fb.edit(key, "undecryptable", "the real message", true))
	waitFor(t, "the recovered message", func() bool {
		it, _ := fb.st.ItemByNativeID(ctx, string(pendingID))
		return it != nil && it.Kind == "message"
	})
	it, _ = fb.st.ItemByNativeID(ctx, string(pendingID))
	if it.Summary != "the real message" || it.EventType != "m.room.message" {
		t.Fatalf("recovered item = %+v", it)
	}
	if _, notified, _ := fb.sink.lastAdded(pendingID); !notified || fb.sink.addedCount(pendingID) != 2 {
		t.Fatalf("recovery notified %v, announced %d times", notified, fb.sink.addedCount(pendingID))
	}
	conv, _ = fb.st.GetConversation(ctx, convID)
	if conv.UnreadCount != 1 || conv.Preview != "the real message" || conv.LastActivityTS < it.TS {
		t.Fatalf("recovery did not count as a new message: unread %d, preview %q, activity %d", conv.UnreadCount, conv.Preview, conv.LastActivityTS)
	}
	items, _ := fb.st.ListItems(ctx, convID, 0, 10)
	var shown *store.Item
	for _, x := range items {
		if x.NativeID == string(pendingID) {
			shown = x
		}
	}
	if len(items) != 2 || shown == nil || shown.Edited || shown.Summary != "the real message" {
		t.Fatalf("timeline = %d items, recovered %+v", len(items), shown)
	}
	var rows int
	_ = fb.st.DB.QueryRow(`SELECT COUNT(*) FROM most_item WHERE relates_to = ?`, string(pendingID)).Scan(&rows)
	if rows != 0 {
		t.Fatalf("recovery stored %d edit rows", rows)
	}

	// A later edit of the recovered message is a normal edit.
	fb.remote(t, fb.edit(key, "undecryptable", "the real message, fixed", false))
	waitFor(t, "the later edit", func() bool {
		items, _ := fb.st.ListItems(ctx, convID, 0, 10)
		for _, x := range items {
			if x.NativeID == string(pendingID) {
				return x.Edited && x.Summary == "the real message, fixed"
			}
		}
		return false
	})
}

// TestRemoteEdits: an edit from the network is stored next to its message (it used to share the
// message's event ID), shows "edited", and com.beeper.dont_render_edited replaces the text quietly.
func TestRemoteEdits(t *testing.T) {
	ctx := context.Background()
	fb := startFakeBridge(t)
	key := networkid.PortalKey{ID: "group-edits", Receiver: fb.login.ID}
	room := fb.message(t, "group-edits", "loud", "typo")
	fb.message(t, "group-edits", "quiet", "preview")
	convID, _, _ := fb.st.ConversationIDByNativeID(ctx, string(room))
	fb.remote(t, fb.edit(key, "loud", "fixed", false))
	fb.remote(t, fb.edit(key, "quiet", "full quality", true))
	byText := map[string]*store.Item{}
	waitFor(t, "both edits", func() bool {
		items, _ := fb.st.ListItems(ctx, convID, 0, 10)
		for _, x := range items {
			byText[x.Summary] = x
		}
		return byText["fixed"] != nil && byText["full quality"] != nil
	})
	if !byText["fixed"].Edited || byText["full quality"].Edited {
		t.Fatalf("edited flags: fixed %v, full quality %v", byText["fixed"].Edited, byText["full quality"].Edited)
	}
}

// TestViewOnce: a view-once notice is a final message with the quiet text; it notifies and counts as
// unread like any message from that person.
func TestViewOnce(t *testing.T) {
	ctx := context.Background()
	fb := startFakeBridge(t)
	key := networkid.PortalKey{ID: "group-vo", Receiver: fb.login.ID}
	room := RoomIDFor("fake", key)
	evtID := DeterministicEventID(room, key, "vo", "")
	fb.remote(t, fb.notice(key, "vo", waViewOnceReceived))
	waitFor(t, "the view-once item", func() bool { it, _ := fb.st.ItemByNativeID(ctx, string(evtID)); return it != nil })
	it, _ := fb.st.ItemByNativeID(ctx, string(evtID))
	if it.Kind != "message" || it.Summary != ViewOnceSummary {
		t.Fatalf("view-once item = %q %q", it.Kind, it.Summary)
	}
	if _, notified, _ := fb.sink.lastAdded(evtID); !notified {
		t.Fatal("view-once message did not notify")
	}
	conv, _ := fb.st.GetConversation(ctx, it.ConversationID)
	if conv.UnreadCount != 1 || conv.Preview != ViewOnceSummary {
		t.Fatalf("conversation unread %d, preview %q", conv.UnreadCount, conv.Preview)
	}
}
