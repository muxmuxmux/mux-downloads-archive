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
	"maunium.net/go/mautrix/id"

	"most/core/store"
)

// The fake connector records every message action it receives.

func (c *fakeClient) HandleMatrixReadReceipt(_ context.Context, msg *bridgev2.MatrixReadReceipt) error {
	c.net.events <- msg
	return nil
}

func (c *fakeClient) HandleMatrixTyping(_ context.Context, msg *bridgev2.MatrixTyping) error {
	c.net.events <- msg
	return nil
}

func (c *fakeClient) HandleMatrixEdit(_ context.Context, msg *bridgev2.MatrixEdit) error {
	c.net.events <- msg
	return nil
}

func (c *fakeClient) HandleMatrixMessageRemove(_ context.Context, msg *bridgev2.MatrixMessageRemove) error {
	c.net.events <- msg
	return nil
}

func (c *fakeClient) PreHandleMatrixReaction(_ context.Context, msg *bridgev2.MatrixReaction) (bridgev2.MatrixReactionPreResponse, error) {
	return bridgev2.MatrixReactionPreResponse{SenderID: "me", Emoji: msg.Content.RelatesTo.Key, MaxReactions: 1}, nil
}

func (c *fakeClient) HandleMatrixReaction(_ context.Context, msg *bridgev2.MatrixReaction) (*database.Reaction, error) {
	c.net.events <- msg
	return &database.Reaction{}, nil
}

func (c *fakeClient) HandleMatrixReactionRemove(_ context.Context, msg *bridgev2.MatrixReactionRemove) error {
	c.net.events <- msg
	return nil
}

func nextEvent[T any](t *testing.T, fb *fakeBridge) T {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case e := <-fb.net.events:
			if v, ok := e.(T); ok {
				return v
			}
		case <-deadline:
			var zero T
			t.Fatalf("connector never received a %T", zero)
			return zero
		}
	}
}

func TestOwnerEventsNameTheOwner(t *testing.T) {
	room := id.RoomID("!r:" + ServerName)
	for name, evt := range map[string]*event.Event{
		"text": TextEvent(room, "hi", "$t"), "reaction": ReactionEvent(room, "$t", "👍"), "edit": EditEvent(room, "$t", "x"),
		"redaction": RedactionEvent(room, "$t"), "receipt": ReadReceiptEvent(room, "$t"), "typing": TypingEvent(room, true),
	} {
		if evt.Sender != OwnerMXID {
			t.Errorf("%s event has sender %q", name, evt.Sender)
		}
	}
	for _, evt := range []*event.Event{ReadReceiptEvent(room, "$t"), TypingEvent(room, false)} {
		if evt.Mautrix.EventSource&event.SourceEphemeral == 0 || evt.Type.Class != event.EphemeralEventType {
			t.Errorf("%s is not ephemeral", evt.Type.Type)
		}
	}
}

// TestReadReceiptReachesConnector covers the outbound receipt in a DM and in a group, where it
// used to reach bridgev2 without a user.
func TestReadReceiptReachesConnector(t *testing.T) {
	fb := startFakeBridge(t)
	for _, portal := range []string{"alice", "group1"} {
		room := fb.message(t, portal, "m-"+portal, "hello")
		target := DeterministicEventID(room, networkid.PortalKey{ID: networkid.PortalID(portal), Receiver: "me"}, networkid.MessageID("m-"+portal), "")
		res := fb.br.QueueMatrixEvent(context.Background(), ReadReceiptEvent(room, target))
		if res.Error != nil {
			t.Fatal(res.Error)
		}
		rr := nextEvent[*bridgev2.MatrixReadReceipt](t, fb)
		if rr.Portal.MXID != room || rr.EventID != target {
			t.Fatalf("receipt for %s/%s, want %s/%s", rr.Portal.MXID, rr.EventID, room, target)
		}
	}
}

// TestSendReadReceiptReachesConnector covers exact owner, target, and duplicate handling.
func TestSendReadReceiptReachesConnector(t *testing.T) {
	ctx := context.Background()
	fb := startFakeBridge(t)
	room := fb.dm(t, "m1", "hello")
	key := networkid.PortalKey{ID: "alice", Receiver: fb.login.ID}
	target := DeterministicEventID(room, key, "m1", "")
	portal, err := fb.br.GetExistingPortalByKey(ctx, key)
	if err != nil || portal == nil {
		t.Fatal(portal, err)
	}
	if err = SendAccountReadReceipt(ctx, portal, nil, target); err == nil {
		t.Fatal("a receipt selected a fallback login")
	}
	if err = SendAccountReadReceipt(ctx, portal, fb.login, RandomEventID()); err == nil {
		t.Fatal("a receipt selected a fallback native event")
	}
	if err = SendAccountReadReceipt(ctx, portal, fb.login, target); err != nil {
		t.Fatal(err)
	}
	rr := nextEvent[*bridgev2.MatrixReadReceipt](t, fb)
	if rr.EventID != target || rr.ExactMessage == nil || rr.ExactMessage.ID != "m1" || !rr.ReadUpTo.After(rr.LastRead) {
		t.Fatalf("receipt: %+v", rr)
	}
	if err = SendAccountReadReceipt(ctx, portal, fb.login, target); err != nil {
		t.Fatal(err)
	}
	select {
	case repeated := <-fb.net.events:
		t.Fatalf("duplicated a receipt: %+v", repeated)
	default:
	}
}

func TestMessageActionsReachConnector(t *testing.T) {
	ctx := context.Background()
	fb := startFakeBridge(t)
	room := fb.dm(t, "msg1", "hello")
	theirs := DeterministicEventID(room, networkid.PortalKey{ID: "alice", Receiver: "me"}, "msg1", "")

	// A reply of the user's own.
	reply := TextEvent(room, "hi back", theirs)
	if res := fb.br.QueueMatrixEvent(ctx, reply); res.Error != nil {
		t.Fatal(res.Error)
	}
	msg := <-fb.net.sent
	if msg.ReplyTo == nil || msg.ReplyTo.MXID != theirs {
		t.Fatalf("reply target = %+v", msg.ReplyTo)
	}

	react := ReactionEvent(room, theirs, "👍")
	if res := fb.br.QueueMatrixEvent(ctx, react); res.Error != nil {
		t.Fatal(res.Error)
	}
	if r := nextEvent[*bridgev2.MatrixReaction](t, fb); r.Content.RelatesTo.Key != "👍" || r.TargetMessage.ID != "msg1" {
		t.Fatalf("reaction = %+v", r.Content)
	}
	if res := fb.br.QueueMatrixEvent(ctx, RedactionEvent(room, react.ID)); res.Error != nil {
		t.Fatal(res.Error)
	}
	nextEvent[*bridgev2.MatrixReactionRemove](t, fb)

	if res := fb.br.QueueMatrixEvent(ctx, EditEvent(room, reply.ID, "hi again")); res.Error != nil {
		t.Fatal(res.Error)
	}
	if e := nextEvent[*bridgev2.MatrixEdit](t, fb); e.Content.Body != "hi again" {
		t.Fatalf("edit body = %q", e.Content.Body)
	}
	if res := fb.br.QueueMatrixEvent(ctx, RedactionEvent(room, reply.ID)); res.Error != nil {
		t.Fatal(res.Error)
	}
	nextEvent[*bridgev2.MatrixMessageRemove](t, fb)

	if res := fb.br.QueueMatrixEvent(ctx, TypingEvent(room, true)); res.Error != nil {
		t.Fatal(res.Error)
	}
	if ty := nextEvent[*bridgev2.MatrixTyping](t, fb); !ty.IsTyping {
		t.Fatal("typing start arrived as stop")
	}
}

// TestTheirReceiptsAndTyping: delivery and read receipts move the user's message forward, and a
// contact's typing reaches the sink.
func TestTheirReceiptsAndTyping(t *testing.T) {
	ctx := context.Background()
	fb := startFakeBridge(t)
	room := fb.dm(t, "msg1", "hello")
	convID, _, _ := fb.st.ConversationIDByNativeID(ctx, string(room))
	conv, _ := fb.st.GetConversation(ctx, convID)
	key := networkid.PortalKey{ID: "alice", Receiver: "me"}

	mine := TextEvent(room, "are you there?", "")
	_, _ = fb.st.InsertItem(ctx, &store.Item{AccountID: conv.AccountID, ConversationID: convID, Kind: "message",
		NativeID: string(mine.ID), EventType: "m.room.message", FromMe: true, TS: mine.Timestamp, Summary: "are you there?", SendStatus: "pending"}, false)
	if res := fb.br.QueueMatrixEvent(ctx, mine); res.Error != nil {
		t.Fatal(res.Error)
	}
	sent := <-fb.net.sent
	remoteID := networkid.MessageID("remote-" + string(sent.Event.ID))
	status := func() string {
		it, _ := fb.st.ItemByNativeID(ctx, string(mine.ID))
		return it.SendStatus
	}
	waitFor(t, "sent", func() bool { return status() == "sent" })

	fb.br.QueueRemoteEvent(fb.login, &simplevent.Receipt{
		EventMeta: simplevent.EventMeta{Type: bridgev2.RemoteEventDeliveryReceipt, PortalKey: key, Sender: bridgev2.EventSender{Sender: "alice"}},
		Targets:   []networkid.MessageID{remoteID},
	})
	waitFor(t, "delivered", func() bool { return status() == "delivered" })

	fb.br.QueueRemoteEvent(fb.login, &simplevent.Receipt{
		EventMeta:  simplevent.EventMeta{Type: bridgev2.RemoteEventReadReceipt, PortalKey: key, Sender: bridgev2.EventSender{Sender: "alice"}, Timestamp: time.Now()},
		LastTarget: remoteID,
	})
	waitFor(t, "read", func() bool { return status() == "read" })

	// A late success status never moves read back.
	if n, _ := fb.st.SetItemSendStatus(ctx, string(mine.ID), "sent", ""); n != 0 || status() != "read" {
		t.Fatalf("late sent changed the status to %q", status())
	}

	fb.br.QueueRemoteEvent(fb.login, &simplevent.Typing{
		EventMeta: simplevent.EventMeta{Type: bridgev2.RemoteEventTyping, PortalKey: key, Sender: bridgev2.EventSender{Sender: "alice"}},
		Timeout:   5 * time.Second,
	})
	waitFor(t, "typing", func() bool {
		fb.sink.mu.Lock()
		defer fb.sink.mu.Unlock()
		return len(fb.sink.typing) == 1 && fb.sink.typing[0].Typing && fb.sink.typing[0].ConversationID == convID
	})
}

func (c *fakeClient) HandleMute(_ context.Context, msg *bridgev2.MatrixMute) error {
	c.net.events <- msg
	return nil
}

func (c *fakeClient) HandleMarkedUnread(_ context.Context, msg *bridgev2.MatrixMarkedUnread) error {
	c.net.events <- msg
	return nil
}

func (c *fakeClient) HandleMatrixDeleteChat(_ context.Context, msg *bridgev2.MatrixDeleteChat) error {
	c.net.events <- msg
	return nil
}

// TestChatActionsReachConnector: mute, mark unread and delete chat reach the connector as the owner.
func TestChatActionsReachConnector(t *testing.T) {
	ctx := context.Background()
	fb := startFakeBridge(t)
	room := fb.message(t, "group1", "g1", "hello group")

	if res := fb.br.QueueMatrixEvent(ctx, MuteEvent(room, true)); res.Error != nil {
		t.Fatal(res.Error)
	}
	if m := nextEvent[*bridgev2.MatrixMute](t, fb); !m.Content.IsMuted() {
		t.Fatal("mute arrived unmuted")
	}
	if res := fb.br.QueueMatrixEvent(ctx, MarkedUnreadEvent(room, true)); res.Error != nil {
		t.Fatal(res.Error)
	}
	if u := nextEvent[*bridgev2.MatrixMarkedUnread](t, fb); !u.Content.Unread {
		t.Fatal("marked unread arrived as read")
	}
	// Connectors read the owner's membership without a nil check.
	if m, err := fb.mx.GetMemberInfo(ctx, "!unknown:"+ServerName, OwnerMXID); err != nil || m == nil || m.Membership != event.MembershipJoin {
		t.Fatalf("owner member info = %v, %v", m, err)
	}
	if res := fb.br.QueueMatrixEvent(ctx, DeleteChatEvent(room)); res.Error != nil {
		t.Fatal(res.Error)
	}
	nextEvent[*bridgev2.MatrixDeleteChat](t, fb)
}

// TestMediaReachesConnector: a photo stored as a blob reaches the connector, which can read the
// file back; a kind the network does not take is rejected by bridgev2.
func TestMediaReachesConnector(t *testing.T) {
	ctx := context.Background()
	fb := startFakeBridge(t)
	room := fb.dm(t, "msg1", "hello")
	hash, err := fb.mx.Blobs.Put([]byte("not really a jpeg"))
	if err != nil {
		t.Fatal(err)
	}
	photo := &event.MessageEventContent{MsgType: event.MsgImage, Body: "nice view", FileName: "view.jpg",
		URL: fb.mx.Blobs.URI(hash), Info: &event.FileInfo{MimeType: "image/jpeg", Size: 17}}
	if res := fb.br.QueueMatrixEvent(ctx, MessageEvent(room, photo, false)); res.Error != nil {
		t.Fatal(res.Error)
	}
	msg := <-fb.net.sent
	if msg.Content.MsgType != event.MsgImage || msg.Content.URL != photo.URL {
		t.Fatalf("connector got %+v", msg.Content)
	}
	data, err := fb.mx.BotIntent().DownloadMedia(ctx, msg.Content.URL, nil)
	if err != nil || string(data) != "not really a jpeg" {
		t.Fatalf("download = %q, %v", data, err)
	}

	voice := &event.MessageEventContent{MsgType: event.MsgAudio, Body: "Voice message.ogg", URL: photo.URL,
		MSC3245Voice: &event.MSC3245Voice{}, Info: &event.FileInfo{MimeType: "audio/ogg"}}
	if res := fb.br.QueueMatrixEvent(ctx, MessageEvent(room, voice, false)); res.Error == nil {
		t.Fatal("a voice note went to a network without voice notes")
	}
}

func TestForwardContentDropsRelations(t *testing.T) {
	c := ForwardContent([]byte(`{"msgtype":"m.image","body":"cat.jpg","url":"mxc://most.local/x","m.relates_to":{"m.in_reply_to":{"event_id":"$a"}}}`))
	if c == nil || c.RelatesTo != nil || c.URL != "mxc://most.local/x" {
		t.Fatalf("forward content = %+v", c)
	}
	if ForwardContent([]byte(`{"body":"no type"}`)) != nil {
		t.Fatal("content without msgtype forwarded")
	}
}
