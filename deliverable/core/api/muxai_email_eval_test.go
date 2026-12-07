package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"most/core/muxai"
	"most/core/store"
)

// seedEvalMailbox stores a small fictional mailbox (mux-ai.md "Tools and approvals").
func seedEvalMailbox(t *testing.T, c *Core) {
	t.Helper()
	ctx := context.Background()
	now := time.Now()
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: "gmail:me@example.com", Kind: "email", Network: "gmail",
		RemoteName: "me@example.com", State: "CONNECTED"}); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("Notes from the weekly sync. ", 30) + "Your parking permit number is in the attachment."
	mails := []struct {
		native, fromName, fromAddr, subject, text string
		age                                       time.Duration
	}{
		{"e1", "Alice Example", "alice@example.com", "Lunch on Friday", "Shall we meet at noon?", 30 * time.Hour},
		{"e2", "Bob Example", "bob@example.com", "Invoice 4471", "Please find the invoice attached.", 20 * 24 * time.Hour},
		{"e3", "Facilities", "facilities@example.com", "Weekly notes", long, 10 * 24 * time.Hour},
		{"e4", "Shop", "orders@shop.example.com", "Your order has shipped", "Tracking inside.", 2 * time.Hour},
	}
	for _, m := range mails {
		conv, _, err := c.Store.EnsureConversation(ctx, "gmail:me@example.com/thread/"+m.native, "gmail:me@example.com", "email_thread")
		if err != nil {
			t.Fatal(err)
		}
		sender, _, _ := c.Store.EnsureIdentity(ctx, "email", m.fromAddr, "")
		_ = c.Store.SetIdentityName(ctx, sender, m.fromName)
		payload, _ := json.Marshal(map[string]any{"subject": m.subject, "text": m.text,
			"from": map[string]string{"name": m.fromName, "addr": m.fromAddr}, "to": []map[string]string{{"addr": "me@example.com"}}})
		summary := m.subject + " — " + m.text
		if len(summary) > 320 {
			summary = summary[:320]
		}
		it := &store.Item{AccountID: "gmail:me@example.com", ConversationID: conv, Kind: "email", NativeID: m.native,
			TS: now.Add(-m.age).UnixMilli(), Summary: summary, Payload: payload, SenderIdentityID: &sender}
		if _, err := c.Store.InsertItem(ctx, it, false); err != nil {
			t.Fatal(err)
		}
	}
}

// TestMuxAIEmailSearchEval replays the query shapes that found nothing on a real device, through
// Core, the broker and mux.search_email, with a scripted model.
func TestMuxAIEmailSearchEval(t *testing.T) {
	c, _ := newBareCore(t)
	seedEvalMailbox(t, c)
	script := &muxAIScript{}
	srv := httptest.NewServer(http.HandlerFunc(script.serve))
	defer srv.Close()
	var opened struct {
		ConversationID int64 `json:"conversation_id"`
	}
	_ = json.Unmarshal(call(t, c, "muxai.open", nil), &opened)
	call(t, c, "muxai.add_endpoint", map[string]string{"base_url": srv.URL + "/v1", "model": "m", "key": "sk-test"})

	cases := []struct {
		name, args string
		want       []string // subjects that must be in the result
		not        []string
	}{
		{"wildcard means latest", `{"query":"*"}`, []string{"Your order has shipped", "Lunch on Friday"}, nil},
		{"no arguments lists newest", `{}`, []string{"Your order has shipped"}, nil},
		{"gmail age operator", `{"query":"newer_than:2d"}`, []string{"Your order has shipped", "Lunch on Friday"}, []string{"Invoice 4471"}},
		{"natural language sentence", `{"query":"the email from Alice about lunch"}`, []string{"Lunch on Friday"}, nil},
		{"sender field by first name", `{"from":"alice"}`, []string{"Lunch on Friday"}, []string{"Invoice 4471"}},
		{"operator plus keyword", `{"query":"from:bob invoice"}`, []string{"Invoice 4471"}, []string{"Lunch on Friday"}},
		{"word deep in the body", `{"query":"parking permit"}`, []string{"Weekly notes"}, nil},
		{"bare date range", `{"time_range":{"start":"` + time.Now().Add(-3*24*time.Hour).Format("2006-01-02") + `"}}`, []string{"Lunch on Friday"}, []string{"Invoice 4471"}},
		{"model passes a wrong profile", `{"profile_id":"default","from":"bob"}`, []string{"Invoice 4471"}, nil},
	}
	for i, tc := range cases {
		script.replies = append(script.replies, sseCall("m", fmt.Sprintf("c%d", i), "mux__search_email", tc.args), sseText("m", "Done."))
		call(t, c, "channel.send", map[string]any{"conversation_id": opened.ConversationID,
			"text": "Find that email", "profile_id": "everything"})
		var result *muxai.Item
		until(t, tc.name, func() bool {
			c.muxai.mu.Lock()
			running := c.muxai.running != nil
			c.muxai.mu.Unlock()
			if running {
				return false
			}
			for _, it := range muxAIItems(t, c) {
				if it.Kind == muxai.KindToolResult && it.CallID == fmt.Sprintf("c%d", i) {
					it := it
					result = &it
				}
			}
			return result != nil
		})
		raw := string(result.Result)
		if result.IsError {
			t.Errorf("%s: tool error %s", tc.name, raw)
			continue
		}
		for _, w := range tc.want {
			if !strings.Contains(raw, w) {
				t.Errorf("%s: %q missing from %.300s", tc.name, w, raw)
			}
		}
		for _, n := range tc.not {
			if strings.Contains(raw, n) {
				t.Errorf("%s: %q should not match", tc.name, n)
			}
		}
		if !strings.Contains(raw, "untrusted_data") || !strings.Contains(raw, `"item_id"`) {
			t.Errorf("%s: provenance or ids missing", tc.name)
		}
	}
	// The model never sees profile_id, list_profiles or search_docs.
	script.mu.Lock()
	first := script.bodies[0]
	script.mu.Unlock()
	if strings.Contains(first, "profile_id") || strings.Contains(first, "mux__list_profiles") || strings.Contains(first, "mux__search_docs") {
		t.Fatal("profile plumbing offered to the model")
	}
	if !strings.Contains(first, "Try at least three different searches") {
		t.Fatal("search guidance missing from the instructions")
	}
}
