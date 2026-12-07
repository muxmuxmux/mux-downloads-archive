package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"most/core/store"
)

func emailWithLink(t *testing.T, c *Core, native, dmarc string) int64 {
	t.Helper()
	ctx := context.Background()
	raw := "Authentication-Results: mx.google.com;\r\n       dmarc=" + dmarc + " (p=REJECT) header.from=bank.example\r\n" +
		"From: Bank <alerts@bank.example>\r\nTo: alice@example.com\r\nSubject: Your account\r\n" +
		"MIME-Version: 1.0\r\nContent-Type: text/html; charset=utf-8\r\n\r\n" +
		`<p>Sign in at <a href="https://bank-login.example/verify?id=1&amp;x=2">https://www.bank.example/account</a>` +
		` or <a href="https://www.bank.example/help">help</a></p>` + "\r\n"
	hash, err := c.blobs.Put([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	convID, _, err := c.Store.EnsureConversation(ctx, "gmail-thread-"+native, "gmail:alice@example.com", "dm")
	if err != nil {
		t.Fatal(err)
	}
	it := &store.Item{AccountID: "gmail:alice@example.com", ConversationID: convID, Kind: "email", NativeID: native,
		TS: time.Now().UnixMilli(), Summary: "Sign in", BlobRef: hash}
	if _, err := c.Store.InsertItem(ctx, it, false); err != nil {
		t.Fatal(err)
	}
	got, err := c.Store.ItemByNativeID(ctx, native)
	if err != nil || got == nil {
		t.Fatalf("item: %v", err)
	}
	return got.ID
}

type checkResult struct {
	Kind       string `json:"kind"`
	TextDomain string `json:"text_domain"`
	Reasons    []struct {
		Code   string `json:"code"`
		Danger bool   `json:"danger"`
	} `json:"reasons"`
	Settings struct {
		Warn         bool   `json:"warn"`
		OpenIn       string `json:"open_in"`
		Unwrap       bool   `json:"unwrap"`
		SafeBrowsing bool   `json:"safe_browsing"`
	} `json:"settings"`
	SafeBrowsing string `json:"safe_browsing"`
}

func checkCall(t *testing.T, c *Core, params map[string]any) checkResult {
	t.Helper()
	var r checkResult
	if err := json.Unmarshal(call(t, c, "link.check", params), &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func reasonCodes(r checkResult) []string {
	var out []string
	for _, x := range r.Reasons {
		out = append(out, x.Code)
	}
	return out
}

// links.md "Suspicious links": the core finds an email link's text in the email itself, and a
// failed DMARC verdict makes every link of the email warn.
func TestLinkCheckEmail(t *testing.T) {
	c, _ := newBareCore(t)
	pass := emailWithLink(t, c, "m1", "pass")
	fail := emailWithLink(t, c, "m2", "fail")

	r := checkCall(t, c, map[string]any{"url": "https://bank-login.example/verify?id=1&x=2", "item_id": pass})
	if r.TextDomain != "bank.example" || len(r.Reasons) != 1 || r.Reasons[0].Code != "text_mismatch" {
		t.Fatalf("mismatch from the email's own text: %+v", r)
	}
	r = checkCall(t, c, map[string]any{"url": "https://www.bank.example/help", "item_id": pass})
	if len(r.Reasons) != 0 {
		t.Fatalf("an honest link warns: %+v", r)
	}
	r = checkCall(t, c, map[string]any{"url": "https://www.bank.example/help", "item_id": fail})
	if got := reasonCodes(r); len(got) != 1 || got[0] != "sender_failed" || !r.Reasons[0].Danger {
		t.Fatalf("failed DMARC: %+v", r)
	}
	// Defaults (links.md "Settings").
	if !r.Settings.Warn || r.Settings.OpenIn != "custom_tab" || !r.Settings.Unwrap || r.Settings.SafeBrowsing || r.SafeBrowsing != "off" {
		t.Fatalf("defaults: %+v", r)
	}
}

func TestLinkSettings(t *testing.T) {
	c, _ := newBareCore(t)
	call(t, c, "settings.set_links", map[string]any{"warn": false, "open_in": "browser", "unwrap": false, "safe_browsing": true})
	r := checkCall(t, c, map[string]any{"url": "https://example.com/", "reputation": true})
	if r.Settings.Warn || r.Settings.OpenIn != "browser" || r.Settings.Unwrap || !r.Settings.SafeBrowsing {
		t.Fatalf("settings: %+v", r.Settings)
	}
	// On without a key: the check is unavailable and the link opens as usual.
	if r.SafeBrowsing != "unavailable" || len(r.Reasons) != 0 {
		t.Fatalf("no key: %+v", r)
	}
	var view struct {
		Links map[string]any `json:"links"`
	}
	_ = json.Unmarshal(call(t, c, "settings.get", nil), &view)
	if view.Links["open_in"] != "browser" {
		t.Fatalf("settings.get: %+v", view)
	}
	raw, _ := json.Marshal(map[string]any{"method": "settings.set_links", "params": map[string]any{"open_in": "tabs"}})
	if resp := string(c.Call(raw)); resp == "" || strings.Contains(resp, `"ok":true`) {
		t.Fatalf("a bad open_in was accepted: %s", resp)
	}
}

func TestAnchorText(t *testing.T) {
	frag := `<a href="https://x.example/a?b=1&amp;c=2"><b>Pay</b> now</a><a href="https://x.example/a?b=1&c=2">https://bank.example</a>`
	if got := anchorText(frag, "https://x.example/a?b=1&c=2"); got != "https://bank.example" {
		t.Fatalf("the claiming text wins: %q", got)
	}
	if got := anchorText(frag, "https://other.example/"); got != "" {
		t.Fatalf("no anchor: %q", got)
	}
}
