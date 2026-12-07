package localmx

import (
	"context"
	"testing"
	"time"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"most/core/store"
)

func pollStart(question string, options ...string) map[string]any {
	answers := make([]map[string]any, len(options))
	for i, o := range options {
		answers[i] = map[string]any{"id": o, "org.matrix.msc1767.text": "Option " + o}
	}
	return map[string]any{"kind": "org.matrix.msc3381.poll.disclosed", "max_selections": 1,
		"question": map[string]any{"org.matrix.msc1767.text": question}, "answers": answers}
}

// TestPollsUpdateInPlace: a poll is one item. Meta's snapshot edits update its options without an
// "edited" mark, votes count toward its results with each voter's latest vote, and a poll end
// closes it (chat-networks.md "Polls").
func TestPollsUpdateInPlace(t *testing.T) {
	ctx := context.Background()
	c, sink := newTestConnector(t)
	key := networkid.PortalKey{ID: "120363000000000000@g.us", Receiver: "491700"}
	alice, bob := c.GhostIntent("alice"), c.GhostIntent("bob")
	room, err := c.BotIntent().CreateRoom(ctx, &mautrix.ReqCreateRoom{
		BeeperLocalRoomID:    c.GenerateDeterministicRoomID(key),
		BeeperInitialMembers: []id.UserID{OwnerMXID, alice.GetMXID(), bob.GetMXID()},
	})
	if err != nil {
		t.Fatal(err)
	}
	convID, _, _ := c.Store.ConversationIDByNativeID(ctx, string(room))
	now := time.Now()
	send := func(intent bridgev2.MatrixAPI, typ event.Type, content *event.Content, msgID networkid.MessageID, part networkid.PartID, ts time.Time) id.EventID {
		t.Helper()
		resp, err := intent.SendMessage(ctx, room, typ, content, &bridgev2.MatrixSendExtra{Timestamp: ts,
			MessageMeta: &database.Message{ID: msgID, PartID: part}})
		if err != nil {
			t.Fatal(err)
		}
		return resp.EventID
	}
	pollType := event.Type{Type: "org.matrix.msc3381.poll.start", Class: event.MessageEventType}
	voteType := event.Type{Type: "org.matrix.msc3381.poll.response", Class: event.MessageEventType}
	endType := event.Type{Type: "org.matrix.msc3381.poll.end", Class: event.MessageEventType}

	start := send(alice, pollType, &event.Content{
		Parsed: &event.MessageEventContent{MsgType: event.MsgText, Body: "Lunch?\n\n1. Option a"},
		Raw:    map[string]any{"org.matrix.msc3381.poll.start": pollStart("Lunch?", "a")},
	}, "poll1", "", now)

	// Meta's snapshot: an m.replace of the poll.start that adds an option.
	for i := range 2 {
		edit := &event.MessageEventContent{MsgType: event.MsgText, Body: "Lunch?\n\n1. Option a\n2. Option b"}
		edit.SetEdit(start)
		send(alice, pollType, &event.Content{Parsed: edit, Raw: map[string]any{
			"m.new_content": map[string]any{"org.matrix.msc3381.poll.start": pollStart("Lunch?", "a", "b")},
		}}, "poll1", "", now.Add(time.Duration(i+1)*time.Second))
	}
	vote := func(intent bridgev2.MatrixAPI, part string, ts time.Time, answers ...string) {
		send(intent, voteType, &event.Content{
			Parsed: &event.MessageEventContent{RelatesTo: &event.RelatesTo{Type: event.RelReference, EventID: start}},
			Raw:    map[string]any{"org.matrix.msc3381.poll.response": map[string]any{"answers": answers}},
		}, "poll1", networkid.PartID(part), ts)
	}
	vote(bob, "pollvote:bob:1", now, "a")
	vote(alice, "pollvote:alice:1", now, "b")
	vote(bob, "pollvote:bob:2", now, "b")

	items, err := c.Store.ListItems(ctx, convID, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	var polls []*store.Item
	for _, it := range items {
		if it.RelationType == "" {
			polls = append(polls, it)
		}
	}
	if len(polls) != 1 {
		t.Fatalf("poll snapshots and votes made %d timeline items, want 1: %+v", len(polls), polls)
	}
	p := polls[0]
	if p.Summary != "Poll: Lunch?" || p.Edited || p.Poll == nil || p.Poll.Question != "Lunch?" || len(p.Poll.Options) != 2 {
		t.Fatalf("poll item = %+v poll %+v", p, p.Poll)
	}
	if p.Poll.Voters != 2 || p.Poll.Options[0].Votes != 0 || p.Poll.Options[1].Votes != 2 || p.Poll.Closed {
		t.Fatalf("results = %+v", p.Poll)
	}
	for i, n := range sink.notified {
		if n && sink.added[i].RelationType != "" {
			t.Fatalf("a vote or snapshot notified: %+v", sink.added[i])
		}
	}

	send(alice, endType, &event.Content{
		Parsed: &event.MessageEventContent{RelatesTo: &event.RelatesTo{Type: event.RelReference, EventID: start}},
		Raw:    map[string]any{"org.matrix.msc3381.poll.end": map[string]any{}},
	}, "end1", "", now.Add(time.Minute))
	items, _ = c.Store.ListItems(ctx, convID, 0, 50)
	for _, it := range items {
		if it.NativeID == string(start) && (it.Poll == nil || !it.Poll.Closed) {
			t.Fatalf("poll end did not close the poll: %+v", it.Poll)
		}
	}
}

// TestMessagePollFromWhatsApp: WhatsApp and Signal put the poll on an m.room.message; the summary
// is the question, not the connector's "open the app to vote" note.
func TestMessagePollFromWhatsApp(t *testing.T) {
	raw := []byte(`{"msgtype":"m.text","body":"Lunch?\n\n1. a\n\n(This message is a poll. Please open WhatsApp to vote.)",
		"org.matrix.msc3381.poll.start":{"question":{"org.matrix.msc1767.text":"Lunch?"},"max_selections":1,
		"answers":[{"id":"h1","org.matrix.msc1767.text":"a"}]}}`)
	m, ok := MapEvent("m.room.message", raw, "")
	if !ok || m.Summary != "Poll: Lunch?" || m.RelationType != "" {
		t.Fatalf("mapped = %+v", m)
	}
	p := store.PollOf(raw)
	if p == nil || len(p.Options) != 1 || p.Options[0].ID != "h1" {
		t.Fatalf("poll = %+v", p)
	}
	if m, ok := MapEvent("org.matrix.msc3381.poll.response", []byte(`{"m.relates_to":{"rel_type":"m.reference","event_id":"$p"},
		"org.matrix.msc3381.poll.response":{"answers":["h1"]}}`), ""); !ok || m.RelationType != store.RelationVote || m.RelatesTo != "$p" {
		t.Fatalf("vote mapped = %+v", m)
	}
}

// TestTelegramPollResultsAndReadTick: Telegram's results arrive as a quiet edit that carries only
// counts; the poll keeps its text. A group read outbox, which names no reader, marks the user's
// own messages read and creates no reader position.
func TestTelegramPollResultsAndReadTick(t *testing.T) {
	ctx := context.Background()
	c, _ := newTestConnector(t)
	key := networkid.PortalKey{ID: "chat:42", Receiver: "491700"}
	alice := c.GhostIntent("alice")
	room, err := c.BotIntent().CreateRoom(ctx, &mautrix.ReqCreateRoom{
		BeeperLocalRoomID:    c.GenerateDeterministicRoomID(key),
		BeeperInitialMembers: []id.UserID{OwnerMXID, alice.GetMXID()},
	})
	if err != nil {
		t.Fatal(err)
	}
	convID, _, _ := c.Store.ConversationIDByNativeID(ctx, string(room))
	now := time.Now()
	resp, err := alice.SendMessage(ctx, room, event.EventMessage, &event.Content{
		Parsed: &event.MessageEventContent{MsgType: event.MsgText, Body: "Poll: Lunch?\n1. Pizza"},
		Raw:    map[string]any{"org.matrix.msc3381.poll.start": pollStart("Lunch?", "a")},
	}, &bridgev2.MatrixSendExtra{Timestamp: now, MessageMeta: &database.Message{ID: "7"}})
	if err != nil {
		t.Fatal(err)
	}
	edit := &event.MessageEventContent{MsgType: event.MsgText}
	edit.SetEdit(resp.EventID)
	if _, err = alice.SendMessage(ctx, room, event.EventMessage, &event.Content{Parsed: edit, Raw: map[string]any{
		"com.beeper.dont_render_edited": true,
		"m.new_content": map[string]any{"msgtype": "m.text", "body": "",
			"io.most.poll.results": map[string]any{"total_voters": 5, "answers": []map[string]any{{"id": "a", "voters": 5}}}},
	}}, &bridgev2.MatrixSendExtra{Timestamp: now.Add(time.Second), MessageMeta: &database.Message{ID: "7"}}); err != nil {
		t.Fatal(err)
	}
	own := &store.Item{ConversationID: convID, AccountID: AccountID("whatsapp", "491700"), Kind: "message", FromMe: true,
		NativeID: string(DeterministicEventID(room, key, "8", "")), TS: now.Add(2 * time.Second).UnixMilli(), SendStatus: "sent"}
	if _, err := c.Store.InsertItem(ctx, own, false); err != nil {
		t.Fatal(err)
	}
	c.MarkOwnReadUpTo(ctx, key, "8")

	items, _ := c.Store.ListItems(ctx, convID, 0, 50)
	for _, it := range items {
		switch it.NativeID {
		case string(resp.EventID):
			if it.Summary != "Poll: Lunch?" || it.Edited || it.Poll == nil || it.Poll.Voters != 5 || it.Poll.Options[0].Votes != 5 {
				t.Fatalf("poll after results = %+v %+v", it, it.Poll)
			}
		case own.NativeID:
			if it.SendStatus != "read" {
				t.Fatalf("own message status = %q, want read", it.SendStatus)
			}
		}
	}
}
