package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"most/core/sources/gmail"
	"most/core/store"
)

// TestUnsubscribe (email.md "Unsubscribe") with fictional headers and fake servers: a DMARC fail
// offers nothing; one-click POSTs with no cookies; mailto goes out through the account only after
// the user confirmed; a web page is handed to the app, never fetched; the state and mute stick.
func TestUnsubscribe(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	const me = "me@example.com"
	accountID := "gmail:" + me
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: accountID, Kind: "email", Network: "gmail", RemoteName: me}); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var posts []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		posts = append(posts, r.Method+" "+r.URL.Path+" "+string(b)+" cookie="+r.Header.Get("Cookie"))
		mu.Unlock()
		http.SetCookie(w, &http.Cookie{Name: "seen", Value: "1", Path: "/"})
	}))
	defer srv.Close()
	c.unsub.http = gmail.NewUnsubscribeClient()
	c.unsub.http.Transport = srv.Client().Transport
	var mails []string
	c.unsub.mail = func(_ context.Context, account string, m gmail.MailtoMessage) error {
		mails = append(mails, account+" → "+m.To+" / "+m.Subject+" / "+m.Body)
		return nil
	}

	n := 0
	thread := func(from, auth, extra string, ts int64) int64 {
		t.Helper()
		n++
		convID, _, err := c.Store.EnsureConversation(ctx, fmt.Sprintf("thr%d", n), accountID, "email_thread")
		if err != nil {
			t.Fatal(err)
		}
		_, addr, _ := strings.Cut(from, "<")
		addr = strings.TrimSuffix(addr, ">")
		ident, _, err := c.Store.EnsureIdentity(ctx, "gmail", strings.ToLower(addr), "")
		if err != nil {
			t.Fatal(err)
		}
		raw := "Authentication-Results: mx.google.com; " + auth + "\r\nFrom: " + from + "\r\nTo: " + me + "\r\n" + extra +
			fmt.Sprintf("Subject: Issue %d\r\nMessage-ID: <m%d@example.com>\r\n\r\nHello\r\n", n, n)
		ref, err := c.blobs.Put([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		payload, _ := json.Marshal(gmail.Payload{MessageID: fmt.Sprintf("m%d@example.com", n), Subject: "Issue",
			From: gmail.Address{Name: "Weekly News", Addr: addr}})
		it := &store.Item{AccountID: accountID, ConversationID: convID, Kind: "email", NativeID: fmt.Sprintf("m%d", n),
			SenderIdentityID: &ident, TS: ts, Summary: "Issue", Payload: payload, BlobRef: ref}
		if _, err = c.Store.InsertItem(ctx, it, false); err != nil {
			t.Fatal(err)
		}
		return convID
	}
	call := func(method string, params any) Response {
		t.Helper()
		p, _ := json.Marshal(params)
		var resp Response
		_ = json.Unmarshal(c.Call([]byte(`{"method":"`+method+`","params":`+string(p)+`}`)), &resp)
		return resp
	}
	info := func(convID int64) unsubSender {
		t.Helper()
		r := call("email.unsubscribe.info", map[string]any{"conversation_id": convID})
		if !r.OK {
			t.Fatalf("info: %s", r.Error)
		}
		var s unsubSender
		raw, _ := json.Marshal(r.Result)
		_ = json.Unmarshal(raw, &s)
		return s
	}
	pass := func(d string) string { return "dkim=pass header.i=@" + d + "; dmarc=pass (p=REJECT) header.from=" + d }
	now := time.Now().UnixMilli()
	oneClick := "List-Unsubscribe: <mailto:leave@news.example.com>, <" + srv.URL + "/u/tok-one>\r\nList-Unsubscribe-Post: List-Unsubscribe=One-Click\r\n"

	// A DMARC fail, a pass for another domain and no verdict offer nothing.
	spoof := thread("Bank <alerts@bank.example>", "dmarc=fail (p=REJECT) header.from=bank.example", oneClick, now-5000)
	if s := info(spoof); s.Method != "" || s.Reason != "not_authenticated" {
		t.Fatalf("a DMARC fail offers %+v", s)
	}
	unaligned := thread("Shop <deals@shop.example>", pass("other.example"), oneClick, now-5000)
	if s := info(unaligned); s.Method != "" {
		t.Fatalf("an unaligned pass offers %+v", s)
	}
	if r := call("email.unsubscribe", map[string]any{"conversation_id": spoof, "confirmed": true}); r.OK {
		t.Fatal("unsubscribing from a spoofed email ran")
	}
	if len(posts) != 0 || len(mails) != 0 {
		t.Fatalf("a spoofed email sent something: %v %v", posts, mails)
	}

	// One-click: offered, confirmed, POSTed without cookies, recorded.
	news := thread("Weekly News <digest@mail.news.example.com>", pass("news.example.com"), oneClick, now-4000)
	s := info(news)
	if s.Method != gmail.UnsubOneClick || s.Domain != "example.com" || s.Account != me || s.Unsubscribed != nil {
		t.Fatalf("one-click info: %+v", s)
	}
	if raw, _ := json.Marshal(call("email.unsubscribe.info", map[string]any{"conversation_id": news}).Result); strings.Contains(string(raw), "tok-one") {
		t.Fatalf("the info carries the URI: %s", raw)
	}
	if r := call("email.unsubscribe", map[string]any{"conversation_id": news}); r.OK || len(posts) != 0 {
		t.Fatal("unsubscribing ran without the user's confirmation")
	}
	r := call("email.unsubscribe", map[string]any{"conversation_id": news, "confirmed": true})
	if raw, _ := json.Marshal(r.Result); !r.OK || !strings.Contains(string(raw), `"status":"done"`) || strings.Contains(string(raw), "tok-one") {
		t.Fatalf("one-click: %s %s", raw, r.Error)
	}
	if len(posts) != 1 || posts[0] != "POST /u/tok-one List-Unsubscribe=One-Click cookie=" || len(mails) != 0 {
		t.Fatalf("posts %v, mails %v", posts, mails)
	}
	if s = info(news); s.Unsubscribed == nil || s.Unsubscribed.Method != gmail.UnsubOneClick || s.StillReceiving || s.Unsubscribed.Muted {
		t.Fatalf("after one-click: %+v", s)
	}

	// Mailto: only after confirmation, from the receiving account, with the URI's subject.
	list := thread("List <owner@lists.example.org>", pass("lists.example.org"),
		"List-Unsubscribe: <https://lists.example.org/opt-out/tok-two>, <mailto:leave-tok@lists.example.org?subject=unsubscribe%20me>\r\n", now-3000)
	if s = info(list); s.Method != gmail.UnsubMailto {
		t.Fatalf("mailto info: %+v", s)
	}
	if r = call("email.unsubscribe", map[string]any{"conversation_id": list, "confirmed": false}); r.OK || len(mails) != 0 {
		t.Fatalf("mailto went out without confirmation: %v", mails)
	}
	if r = call("email.unsubscribe", map[string]any{"conversation_id": list, "confirmed": true, "mute": true}); !r.OK {
		t.Fatal(r.Error)
	}
	if len(mails) != 1 || mails[0] != accountID+" → leave-tok@lists.example.org / unsubscribe me / unsubscribe" || len(posts) != 1 {
		t.Fatalf("mails %v posts %v", mails, posts)
	}

	// A web page: handed to the app for the single thread, never fetched; skipped in a bulk run.
	page := thread("Store <hello@store.example.net>", pass("store.example.net"), "List-Unsubscribe: <"+srv.URL+"/page/tok-three>\r\n", now-2000)
	if s = info(page); s.Method != gmail.UnsubBrowser {
		t.Fatalf("page info: %+v", s)
	}
	bulk := call("email.unsubscribe.senders", map[string]any{"conversation_ids": []int64{spoof, news, list, page, unaligned}})
	var senders struct {
		Senders []unsubSender `json:"senders"`
	}
	raw, _ := json.Marshal(bulk.Result)
	_ = json.Unmarshal(raw, &senders)
	if !bulk.OK || len(senders.Senders) != 3 || strings.Contains(string(raw), "bank.example") {
		t.Fatalf("bulk senders: %s %s", raw, bulk.Error)
	}
	r = call("email.unsubscribe", map[string]any{"conversation_ids": []int64{page, spoof}, "confirmed": true})
	if raw, _ := json.Marshal(r.Result); !r.OK || !strings.Contains(string(raw), `"status":"skipped"`) || strings.Contains(string(raw), "open_url") {
		t.Fatalf("bulk page: %s %s", raw, r.Error)
	}
	r = call("email.unsubscribe", map[string]any{"conversation_id": page, "confirmed": true})
	if raw, _ := json.Marshal(r.Result); !r.OK || !strings.Contains(string(raw), `"open_url":"`+srv.URL+`/page/tok-three"`) || !strings.Contains(string(raw), `"status":"opened"`) {
		t.Fatalf("page: %s %s", raw, r.Error)
	}
	if len(posts) != 1 {
		t.Fatalf("the web page was fetched: %v", posts)
	}

	// Mute: a muted sender's new email does not notify; "still receiving" after 7 days.
	u, _ := c.Store.UnsubscribedSender(ctx, "owner@lists.example.org")
	if u == nil || !u.Muted {
		t.Fatalf("mute was not kept: %+v", u)
	}
	later := thread("List <owner@lists.example.org>", pass("lists.example.org"), "", u.TS+stillReceivingMS+1000)
	if s = info(later); !s.StillReceiving || s.Unsubscribed == nil {
		t.Fatalf("still receiving: %+v", s)
	}
	it, _ := c.Store.LatestEmailFromOthers(ctx, later)
	if !c.emailSenderMuted(ctx, it) {
		t.Fatal("a muted sender's email would notify")
	}
	if r = call("email.unsubscribe.mute", map[string]any{"address": "owner@lists.example.org", "muted": false}); !r.OK || c.emailSenderMuted(ctx, it) {
		t.Fatalf("unmute: %s", r.Error)
	}
	if r = call("email.unsubscribe.mute", map[string]any{"address": "nobody@example.com", "muted": true}); r.OK {
		t.Fatal("muted a sender never unsubscribed from")
	}
}
