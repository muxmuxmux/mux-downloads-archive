package gmail

import (
	"context"
	"strings"
	"testing"

	"most/core/sources/gmail/gmailtest"
)

// TestLookbackStoresOnlyMatchesOnce: the targeted lookback searches with X-GM-RAW, stores only the
// matching messages, silently and once, and skips what is already stored (tracking.md "Lookback").
func TestLookbackStoresOnlyMatchesOnce(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, "")
	f := h.f
	f.Add(&gmailtest.Msg{ThrID: 10, Labels: []string{`\Inbox`}, Raw: mkMail(`Example Air <info@air.example.com>`, me, "", "Your itinerary", "b1@air.example.com", "",
		"Booking reference: QX7K2B")})
	f.Add(&gmailtest.Msg{ThrID: 11, Labels: []string{`\Inbox`}, Raw: mkMail(`Bob <bob@example.com>`, me, "", "Lunch?", "b2@example.com", "", "Noon at the usual place")})
	f.Add(&gmailtest.Msg{ThrID: 12, Raw: mkMail(`Example Shop <orders@shop.example.com>`, me, "", "Your order has shipped", "b3@shop.example.com", "",
		"Tracking number: 1Z999AA10123456784")})
	res, err := h.acc.Lookback(ctx, 180, 300)
	if err != nil {
		t.Fatal(err)
	}
	if res.Matched != 2 || res.Stored != 2 || res.Known != 0 {
		t.Fatalf("lookback: %+v", res)
	}
	if s := f.Searches(); len(s) != 1 || !strings.Contains(s[0], "X-GM-RAW") {
		t.Fatalf("searches: %v", s)
	}
	h.sink.mu.Lock()
	for id, n := range h.sink.notified {
		if n {
			t.Fatalf("the lookback is silent: %s", id)
		}
	}
	added := len(h.sink.added)
	h.sink.mu.Unlock()
	if added != 2 {
		t.Fatalf("added %d", added)
	}
	if conv := h.conv(10); conv.Title != "Your itinerary" {
		t.Fatalf("stored under its thread: %+v", conv)
	}
	again, err := h.acc.Lookback(ctx, 180, 300)
	if err != nil || again.Stored != 0 || again.Known != 2 {
		t.Fatalf("second lookback: %+v %v", again, err)
	}
	if got := GmailLookbackQuery(180); !strings.HasPrefix(got, `newer_than:180d ("itinerary" OR `) {
		t.Fatalf("query %q", got)
	}
}

// TestOutlookLookbackUsesPlainSearch: without X-GM-RAW, the lookback is SINCE and an OR of phrases.
func TestOutlookLookbackUsesPlainSearch(t *testing.T) {
	h := newOutlookHarness(t, "", nil)
	h.f.Add(&gmailtest.Msg{Labels: []string{`\Inbox`}, Raw: mkMail(`Example Shop <orders@shop.example.com>`, outlookMe, "", "Out for delivery today", "c1@shop.example.com", "",
		"Tracking number: 1Z999AA10123456784")})
	h.f.Add(&gmailtest.Msg{Labels: []string{`\Inbox`}, Raw: mkMail(`Bob <bob@example.com>`, outlookMe, "", "Lunch?", "c2@example.com", "", "Noon")})
	res, err := h.acc.Lookback(context.Background(), 180, 300)
	if err != nil {
		t.Fatal(err)
	}
	if res.Matched != 1 || res.Stored != 1 {
		t.Fatalf("lookback: %+v", res)
	}
	if s := h.f.Searches(); len(s) != 1 || strings.Contains(s[0], "X-GM-RAW") || !strings.Contains(s[0], "SINCE") {
		t.Fatalf("searches: %v", s)
	}
}
