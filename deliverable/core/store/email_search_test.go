package store

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

type fakeMail struct {
	native, account, fromName, fromAddr, subject, text string
	to                                                 []string
	ts                                                 int64
}

func seedMail(t *testing.T, s *Store, mails []fakeMail) map[string]int64 {
	t.Helper()
	ctx := context.Background()
	ids := map[string]int64{}
	for _, a := range []string{"gmail:me@example.com", "imap:work@example.com"} {
		if err := s.UpsertAccount(ctx, &Account{ID: a, Kind: "email", Network: "gmail", RemoteName: a}); err != nil {
			t.Fatal(err)
		}
	}
	for _, m := range mails {
		conv, _, err := s.EnsureConversation(ctx, m.account+"/thread/"+m.native, m.account, "email_thread")
		if err != nil {
			t.Fatal(err)
		}
		sender, _, err := s.EnsureIdentity(ctx, "email", m.fromAddr, "")
		if err != nil {
			t.Fatal(err)
		}
		_ = s.SetIdentityName(ctx, sender, m.fromName)
		var to []map[string]string
		for _, addr := range m.to {
			to = append(to, map[string]string{"addr": addr})
		}
		payload, _ := json.Marshal(map[string]any{"subject": m.subject, "text": m.text,
			"from": map[string]string{"name": m.fromName, "addr": m.fromAddr}, "to": to})
		summary := m.subject + " — " + m.text
		if len(summary) > 320 {
			summary = summary[:320]
		}
		it := &Item{AccountID: m.account, ConversationID: conv, Kind: "email", NativeID: m.native, TS: m.ts,
			Summary: summary, Payload: payload, SenderIdentityID: &sender}
		if _, err := s.InsertItem(ctx, it, false); err != nil {
			t.Fatal(err)
		}
		for _, addr := range m.to {
			rid, _, _ := s.EnsureIdentity(ctx, "email", addr, "")
			_ = s.AddItemIdentity(ctx, it.ID, rid, "to")
		}
		ids[m.native] = it.ID
	}
	return ids
}

func syntheticMailbox(t *testing.T) (*Store, map[string]int64) {
	s := openTest(t)
	long := strings.Repeat("Weekly notes and filler text. ", 30) + "The parking permit number is in the attachment."
	return s, seedMail(t, s, []fakeMail{
		{"m1", "gmail:me@example.com", "Alice Example", "alice@example.com", "Lunch on Friday", "Shall we meet at noon?", []string{"me@example.com"}, 1000},
		{"m2", "gmail:me@example.com", "Bob Example", "bob@example.com", "Invoice 4471", "Please find the invoice attached.", []string{"me@example.com"}, 2000},
		{"m3", "imap:work@example.com", "Alice Example", "alice@example.com", "Quarterly report", long, []string{"work@example.com", "carol@example.com"}, 3000},
		{"m4", "gmail:me@example.com", "Me", "me@example.com", "Re: Lunch on Friday", "Noon works.", []string{"alice@example.com"}, 4000},
		{"m5", "gmail:me@example.com", "Shop", "orders@shop.example.com", "Your order has shipped", "Tracking inside.", []string{"me@example.com"}, 5000},
	})
}

func hitNatives(ids map[string]int64, h EmailHits) []string {
	by := map[int64]string{}
	for k, v := range ids {
		by[v] = k
	}
	var out []string
	for _, id := range h.IDs {
		out = append(out, by[id])
	}
	return out
}

func TestSearchEmailShapes(t *testing.T) {
	s, ids := syntheticMailbox(t)
	ctx := context.Background()
	cases := []struct {
		name string
		q    EmailQuery
		want string
	}{
		{"newest with no query", EmailQuery{Limit: 2}, "m5,m4"},
		{"sender by first name", EmailQuery{From: "alice"}, "m3,m1"},
		{"sender by address", EmailQuery{From: "bob@example.com"}, "m2"},
		{"sender by domain", EmailQuery{From: "shop.example.com"}, "m5"},
		{"recipient", EmailQuery{To: "carol"}, "m3"},
		{"subject", EmailQuery{Subject: "invoice"}, "m2"},
		{"natural language words", EmailQuery{Words: "the email from Alice about lunch"}, "m4,m1"},
		{"word deep in a long body", EmailQuery{Words: "parking permit"}, "m3"},
		{"address as a word", EmailQuery{Words: "bob@example.com"}, "m2"},
		{"account filter", EmailQuery{From: "alice", AccountIDs: []string{"gmail:me@example.com"}}, "m1"},
		{"date range", EmailQuery{SinceTS: 2000, UntilTS: 4000}, "m3,m2"},
		{"punctuation and case", EmailQuery{Words: "INVOICE #4471!"}, "m2"},
	}
	for _, c := range cases {
		h, err := s.SearchEmail(ctx, c.q)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := strings.Join(hitNatives(ids, h), ","); got != c.want {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}

func TestSearchEmailRelaxesToAnyWord(t *testing.T) {
	s, ids := syntheticMailbox(t)
	h, err := s.SearchEmail(context.Background(), EmailQuery{Words: "invoice from Zed"})
	if err != nil {
		t.Fatal(err)
	}
	if !h.AnyWord || strings.Join(hitNatives(ids, h), ",") != "m2" {
		t.Fatalf("relaxed %v hits %v", h.AnyWord, hitNatives(ids, h))
	}
}

func TestSearchEmailPages(t *testing.T) {
	s, ids := syntheticMailbox(t)
	ctx := context.Background()
	first, _ := s.SearchEmail(ctx, EmailQuery{Limit: 2})
	last, _ := s.GetItem(ctx, first.IDs[1])
	next, _ := s.SearchEmail(ctx, EmailQuery{Limit: 2, BeforeTS: last.TS, BeforeID: last.ID})
	if got := strings.Join(hitNatives(ids, next), ","); got != "m3,m2" {
		t.Fatalf("page 2 %q", got)
	}
}

func TestEmailWords(t *testing.T) {
	got := strings.Join(EmailWords("Find the latest EMAIL from alice@example.com about 'Invoice', please!"), "|")
	if got != "alice@example.com|invoice" {
		t.Fatalf("%q", got)
	}
}
