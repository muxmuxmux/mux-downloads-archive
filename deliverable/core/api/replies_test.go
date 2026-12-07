package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"most/core/store"
)

// A fictional history with Alice (English) and Bob (Slovak): their messages and the user's short
// replies.
func seedReplyHistory(t *testing.T, c *Core) (alice, bob int64) {
	t.Helper()
	ctx := context.Background()
	var err error
	if alice, _, err = c.Store.EnsureConversation(ctx, "!alice:most.local", "whatsapp:1", "dm"); err != nil {
		t.Fatal(err)
	}
	if bob, _, err = c.Store.EnsureConversation(ctx, "!bob:most.local", "whatsapp:1", "dm"); err != nil {
		t.Fatal(err)
	}
	n := 0
	at := c.now().Add(-90 * 24 * time.Hour)
	say := func(conv int64, fromMe bool, text string) {
		n++
		at = at.Add(7 * time.Minute)
		raw, _ := json.Marshal(map[string]any{"msgtype": "m.text", "body": text})
		it := &store.Item{AccountID: "whatsapp:1", ConversationID: conv, Kind: "message", NativeID: fmt.Sprintf("$r%d", n),
			TS: at.UnixMilli(), Summary: text, Payload: raw, FromMe: fromMe}
		if _, err := c.Store.InsertItem(ctx, it, false); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 4; i++ {
		say(alice, false, "Are you coming tonight?")
		say(alice, true, "Yes!")
		say(alice, false, "Can you bring the cake?")
		say(alice, true, "No")
		say(alice, false, "Thanks so much")
		say(alice, true, "You're welcome")
		say(alice, false, "See you at the station")
		say(alice, true, "ok")
		say(alice, true, "Call me at +1 613 555 0142")
		say(bob, false, "Prídeš zajtra?")
		say(bob, true, "Áno")
		say(bob, false, "Ďakujem!")
		say(bob, true, "Nemáš za čo")
		say(bob, false, "Pošli mi to prosím")
		say(bob, true, "Dobre")
	}
	say(alice, true, "okay")
	say(alice, true, "Okay!")
	// An email reply is never read.
	raw, _ := json.Marshal(map[string]any{"body": "ok"})
	mail := &store.Item{AccountID: "gmail:1", ConversationID: alice, Kind: "email", NativeID: "<m1@example.com>",
		TS: at.UnixMilli(), Summary: "ok", Payload: raw, FromMe: true}
	if _, err := c.Store.InsertItem(ctx, mail, false); err != nil {
		t.Fatal(err)
	}
	return alice, bob
}

func waitReplies(t *testing.T, c *Core) map[string]any {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		var st map[string]any
		_ = json.Unmarshal(call(t, c, "replies.status", nil), &st)
		if st["running"] == false && st["built_ts"].(float64) > 0 {
			return st
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the reply bank was not built")
	return nil
}

// replyTables dumps the bank's tables by group name, without IDs, for comparing two rebuilds.
func replyTables(t *testing.T, c *Core) string {
	t.Helper()
	var b strings.Builder
	for _, q := range []string{
		`SELECT norm, intent, lang, uses, round(score, 6), score_ts, last_ts, pinned, pin_text, suppressed FROM most_reply_group ORDER BY norm`,
		`SELECT g.norm, v.text, v.uses, v.last_ts FROM most_reply_variant v JOIN most_reply_group g ON g.id = v.group_id ORDER BY g.norm, v.text`,
		`SELECT g.norm, s.kind, s.key, s.uses FROM most_reply_stat s JOIN most_reply_group g ON g.id = s.group_id ORDER BY g.norm, s.kind, s.key`,
		`SELECT u.item_native_id, g.norm, u.ts FROM most_reply_use u JOIN most_reply_group g ON g.id = u.group_id ORDER BY u.item_native_id`,
	} {
		rows, err := c.Store.DB.Query(q)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			_ = rows.Scan(ptrs...)
			fmt.Fprintln(&b, vals...)
		}
		rows.Close()
	}
	return b.String()
}

type listedGroup struct {
	ID      int64  `json:"id"`
	Text    string `json:"text"`
	Uses    int    `json:"uses"`
	Lang    string `json:"lang"`
	State   string `json:"state"`
	Pinned  bool   `json:"pinned"`
	Deleted bool   `json:"deleted"`
}

func listReplies(t *testing.T, c *Core, all bool) map[string]listedGroup {
	t.Helper()
	var l []listedGroup
	if err := json.Unmarshal(call(t, c, "replies.list", map[string]any{"all": all}), &l); err != nil {
		t.Fatal(err)
	}
	out := map[string]listedGroup{}
	for _, g := range l {
		out[g.Text] = g
	}
	return out
}

func suggestTexts(t *testing.T, c *Core, params map[string]any) []string {
	t.Helper()
	var res struct {
		Suggestions []struct {
			Text string   `json:"text"`
			Why  []string `json:"why"`
		} `json:"suggestions"`
	}
	if err := json.Unmarshal(call(t, c, "replies.suggest", params), &res); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, s := range res.Suggestions {
		out = append(out, s.Text)
	}
	return out
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func TestRepliesBackfillRebuildAndCuration(t *testing.T) {
	// A fixed clock and zone: the time of day and the gap since the last reply are features, so a
	// real clock would make the ranking depend on when the test runs.
	clock := time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC)
	c, _ := newBareCoreWith(t, func() time.Time { return clock }, time.UTC)
	// On by default, and the backfill ran at start, in the background (on an empty store here).
	waitReplies(t, c)
	if s := c.replySettings(c.ctx); !s.Learned || !s.System || !s.Notifications || s.Candidates != 20 || s.Show != 5 ||
		s.HalfLifeDays != 60 || s.MinConfidence != 10 || s.ModelVersion != replyModelVersion {
		t.Fatalf("defaults: %+v", s)
	}
	alice, _ := seedReplyHistory(t, c)
	// Turned off, nothing is suggested.
	call(t, c, "replies.set", map[string]any{"learned": false})
	if got := suggestTexts(t, c, map[string]any{"text": "Are you free?"}); len(got) != 0 {
		t.Fatalf("suggested while off: %v", got)
	}
	call(t, c, "replies.set", map[string]any{"learned": true})
	call(t, c, "replies.rebuild", nil)
	st := waitReplies(t, c)
	if st["eligible"].(float64) != 7 {
		t.Fatalf("status: %v", st)
	}
	all := listReplies(t, c, true)
	ok := all["ok"]
	if ok.Uses != 6 || ok.State != "candidate" {
		t.Fatalf("ok (four ok, okay, Okay!; the email never read): %+v", ok)
	}
	if _, has := all["Call me at +1 613 555 0142"]; has {
		t.Fatal("a phone number entered the bank")
	}
	if all["Áno"].Lang != "sk" || all["Yes!"].Lang != "en" {
		t.Fatalf("languages: %+v %+v", all["Áno"], all["Yes!"])
	}

	// Curation: pin a phrase, delete a group.
	call(t, c, "replies.pin", map[string]any{"text": "Talk soon"})
	call(t, c, "replies.delete", map[string]any{"group_id": all["Dobre"].ID})
	before := replyTables(t, c)

	call(t, c, "replies.rebuild", nil)
	waitReplies(t, c)
	first := replyTables(t, c)
	call(t, c, "replies.rebuild", nil)
	waitReplies(t, c)
	if second := replyTables(t, c); second != first {
		t.Fatalf("rebuild is not idempotent:\n%s\n---\n%s", first, second)
	}
	if first != before {
		t.Fatalf("a rebuild changed the bank:\n%s\n---\n%s", before, first)
	}
	all = listReplies(t, c, true)
	if !all["Talk soon"].Pinned || all["Talk soon"].State != "pinned" || !all["Dobre"].Deleted {
		t.Fatalf("curation lost: %+v %+v", all["Talk soon"], all["Dobre"])
	}
	if _, in := listReplies(t, c, false)["Dobre"]; in {
		t.Fatal("a deleted group is a candidate")
	}

	// Suggestions for the chat: Alice asks a yes/no question.
	ctx := context.Background()
	raw, _ := json.Marshal(map[string]any{"msgtype": "m.text", "body": "Will you be there?"})
	q := &store.Item{AccountID: "whatsapp:1", ConversationID: alice, Kind: "message", NativeID: "$q1", TS: c.now().UnixMilli(),
		Summary: "Will you be there?", Payload: raw}
	if _, err := c.Store.InsertItem(ctx, q, false); err != nil {
		t.Fatal(err)
	}
	got := suggestTexts(t, c, map[string]any{"conversation_id": alice})
	if !contains(got, "Yes!") || !contains(got, "No") || contains(got, "Áno") {
		t.Fatalf("yes/no question in an English chat: %v", got)
	}
	// Settings' live examples: Alice's chat (her message is the latest), not Bob's (his is the
	// user's), with every candidate and its confidence, unthresholded.
	var ex []struct {
		ConversationID int64  `json:"conversation_id"`
		Text           string `json:"text"`
		Candidates     []struct {
			Text       string  `json:"text"`
			Confidence float64 `json:"confidence"`
			Supported  bool    `json:"supported"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(call(t, c, "replies.examples", map[string]any{"limit": 10}), &ex); err != nil {
		t.Fatal(err)
	}
	if len(ex) != 1 || ex[0].ConversationID != alice || ex[0].Text != "Will you be there?" || len(ex[0].Candidates) < 2 {
		t.Fatalf("examples: %+v", ex)
	}
	if top := ex[0].Candidates[0]; top.Confidence <= 0 || top.Confidence > 1 || !top.Supported {
		t.Fatalf("top candidate: %+v", top)
	}
	// The notification carries them, the system flag and no note in Normal mode.
	conv, _ := c.Store.GetConversation(ctx, alice)
	evt := map[string]any{}
	c.notificationReplies(ctx, conv, evt)
	if evt["system_replies"] != true || evt["reply_note"] != "" || !contains(evt["replies"].([]string), "Yes!") {
		t.Fatalf("notification fields: %v", evt)
	}
	// Settings shows what it learned from, by network, and counts the message as shown once,
	// however often it is ranked again.
	c.notificationReplies(ctx, conv, map[string]any{})
	suggestTexts(t, c, map[string]any{"conversation_id": alice})
	var diag struct {
		LearnedFrom int `json:"learned_from"`
		ByNetwork   []struct {
			Network string `json:"network"`
			Uses    int    `json:"uses"`
		} `json:"learned_by_network"`
		ShownWeek int `json:"shown_week"`
	}
	if err := json.Unmarshal(call(t, c, "replies.status", nil), &diag); err != nil {
		t.Fatal(err)
	}
	if diag.ShownWeek != 1 || diag.LearnedFrom == 0 || len(diag.ByNetwork) != 1 || diag.ByNetwork[0].Network != "whatsapp" ||
		diag.ByNetwork[0].Uses != diag.LearnedFrom {
		t.Fatalf("diagnostic: %+v", diag)
	}
	call(t, c, "replies.set", map[string]any{"notifications": false, "system": false})
	evt = map[string]any{}
	c.notificationReplies(ctx, conv, evt)
	if evt["system_replies"] != false || evt["replies"] != nil {
		t.Fatalf("switched off: %v", evt)
	}

	// The user answers: the bank counts it once, live, and no suggestion follows his own message.
	raw, _ = json.Marshal(map[string]any{"msgtype": "m.text", "body": "Yes!"})
	mine := &store.Item{AccountID: "whatsapp:1", ConversationID: alice, Kind: "message", NativeID: "$a1", TS: c.now().UnixMilli() + 1000,
		Summary: "Yes!", Payload: raw, FromMe: true}
	if _, err := c.Store.InsertItem(ctx, mine, false); err != nil {
		t.Fatal(err)
	}
	c.noteSentItem(mine)
	c.noteSentItem(mine)
	if got := listReplies(t, c, true)["Yes!"].Uses; got != 5 {
		t.Fatalf("live count: %d", got)
	}
	if got := suggestTexts(t, c, map[string]any{"conversation_id": alice}); len(got) != 0 {
		t.Fatalf("suggested after the user's own message: %v", got)
	}

	// Clear deletes everything learned.
	call(t, c, "replies.clear", nil)
	var n int
	for _, tbl := range []string{"most_reply_group", "most_reply_variant", "most_reply_stat", "most_reply_use", "most_reply_shown"} {
		_ = c.Store.DB.QueryRow(`SELECT COUNT(*) FROM ` + tbl).Scan(&n)
		if n != 0 {
			t.Fatalf("%s keeps %d rows", tbl, n)
		}
	}
}

func TestReplyNoteOmitsUnsupportedOrPendingChats(t *testing.T) {
	c, _ := newBareCore(t)
	conv := &store.Conversation{ID: 1, AccountID: "steam:example", Network: "steam", Kind: "dm"}
	if got := c.replyNote(conv); got != "" {
		t.Fatalf("normal: %q", got)
	}
	if err := c.setIncognito(true); err != nil {
		t.Fatal(err)
	}
	if got := c.replyNote(conv); got != "" {
		t.Fatalf("unsupported receipt warning: %q", got)
	}
	conv.Request = true
	if got := c.replyNote(conv); got != "" {
		t.Fatalf("pending request receipt warning: %q", got)
	}
}
