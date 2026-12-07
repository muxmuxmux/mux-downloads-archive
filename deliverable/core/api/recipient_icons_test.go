package api

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"most/core/logos"
	"most/core/sources/gmail"
	"most/core/store"
)

func TestScopedRecipientIconsFromStoredMail(t *testing.T) {
	c, events := newBareCore(t)
	ctx := c.ctx
	const (
		own       = "owner@inbox.example"
		author    = "writer@sender.example"
		to        = "alerts@shop.example"
		cc        = "invoices@office.example"
		bcc       = "billing@hidden.example"
		oldBcc    = "orders@earlier.example"
		notBcc    = "blind@unseen.example"
		replyTo   = "answers@reply.example"
		quoted    = "sales@quoted.example"
		accountID = "gmail:fixture"
	)
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: accountID, Kind: "email", Network: gmail.Network, LoginID: own}); err != nil {
		t.Fatal(err)
	}
	profile, err := c.Store.CreateProfile(ctx, "Work fixture", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = c.Store.SetAccountMember(ctx, profile.ID, accountID, true); err != nil {
		t.Fatal(err)
	}
	conv, _, err := c.Store.EnsureConversation(ctx, "recipient-icons-fixture", accountID, "email_thread")
	if err != nil {
		t.Fatal(err)
	}
	identity := func(address string) int64 {
		t.Helper()
		id, _, err := c.Store.EnsureIdentity(ctx, gmail.Network, address, "")
		if err != nil {
			t.Fatal(err)
		}
		if err = c.Store.AddIdentityKey(ctx, id, "email", address); err != nil {
			t.Fatal(err)
		}
		return id
	}
	senderID, toID, ccID := identity(author), identity(to), identity(cc)
	// Recipient icons need an authenticated domain (sender-logos.md "Website icons"): each recipient
	// domain has authenticated mail from another address.
	for _, domain := range []string{"shop.example", "office.example", "hidden.example", "earlier.example"} {
		if err := c.Store.RecordSenderAuth(ctx, "noreply@"+domain, domain, domain, "pass", 1); err != nil {
			t.Fatal(err)
		}
	}
	fixture := func(native, fromAddress, cachedBcc string, id int64, fromMe bool) *store.Item {
		t.Helper()
		raw, err := c.blobs.Put([]byte("From: " + fromAddress + "\r\nBcc: " + cachedBcc + "\r\n\r\n" + quoted))
		if err != nil {
			t.Fatal(err)
		}
		p, err := json.Marshal(gmail.Payload{
			From:    gmail.Address{Addr: fromAddress},
			To:      []gmail.Address{{Addr: to}},
			Cc:      []gmail.Address{{Addr: cc}, {Addr: own}, {Addr: to}},
			ReplyTo: []gmail.Address{{Addr: replyTo}},
			Quoted:  quoted,
		})
		if err != nil {
			t.Fatal(err)
		}
		it := &store.Item{AccountID: accountID, ConversationID: conv, NativeID: native, Kind: "email",
			TS: time.Now().UnixMilli(), FromMe: fromMe, SenderIdentityID: &id, BlobRef: raw, Payload: p}
		if _, err = c.Store.InsertItem(ctx, it, false); err != nil {
			t.Fatal(err)
		}
		for _, link := range []struct {
			id   int64
			role string
		}{{toID, "to"}, {ccID, "cc"}, {toID, "cc"}} {
			if err = c.Store.AddItemIdentity(ctx, it.ID, link.id, link.role); err != nil {
				t.Fatal(err)
			}
		}
		return it
	}
	incoming := fixture("recipient-in", author, notBcc, senderID, false)
	outgoing := fixture("recipient-out", own, bcc, identity(own), true)
	previous := fixture("stored-out", own, oldBcc, identity(own), true)
	for _, it := range []*store.Item{incoming, outgoing} {
		got, err := c.emailDisplayFor(it.ID, profile.ID)
		if err != nil || len(got.RecipientIcons) > 0 {
			t.Fatalf("recipient icons while disabled: %+v, %v", got.RecipientIcons, err)
		}
	}
	call(t, c, "logos.set_settings", map[string]any{"favicon": true, "bimi": false})
	var pngData bytes.Buffer
	if err = png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 96, 96))); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/icon.png" {
			_, _ = w.Write(pngData.Bytes())
		} else {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<link rel="icon" href="/icon.png">`))
		}
	}))
	defer server.Close()
	var mu sync.Mutex
	var requests []string
	c.logos.mu.Lock()
	c.logos.fetcher = &logos.Fetcher{HTTP: server.Client(), SiteURL: func(domain string) string {
		mu.Lock()
		defer mu.Unlock()
		if !strings.HasPrefix(domain, "www.") {
			requests = append(requests, domain)
		}
		return server.URL + "/"
	}}
	c.logos.next = c.now().Add(time.Hour)
	c.logos.mu.Unlock()
	// New items use the real event path, where the mail sync hands off its committed rows.
	(*sink)(c).ItemAdded(ctx, incoming, false)
	(*sink)(c).ItemAdded(ctx, outgoing, false)
	c.queueRecentRecipientLogos(ctx)
	c.logos.mu.Lock()
	queuedCount := len(c.logos.mail)
	c.logos.arrivalDue = c.now()
	c.logos.mu.Unlock()
	if queuedCount != 3 {
		t.Fatalf("expected new and bounded recent messages, queued %d", queuedCount)
	}
	c.runLogos()
	waitUntil(t, func() bool {
		c.logos.mu.Lock()
		defer c.logos.mu.Unlock()
		return !c.logos.running && len(c.logos.mail) == 0
	})
	mu.Lock()
	gotRequests := slices.Clone(requests)
	mu.Unlock()
	if !slices.Equal(gotRequests, []string{"earlier.example", "hidden.example", "office.example", "shop.example"}) {
		t.Fatalf("favicon sites = %v", gotRequests)
	}
	assertDisplay := func(it *store.Item, expected []string) {
		t.Helper()
		display, err := c.emailDisplayFor(it.ID, profile.ID)
		if err != nil || len(display.RecipientIcons) != len(expected) {
			t.Fatalf("scoped recipient icons = %v, %v", display.RecipientIcons, err)
		}
		for _, addr := range expected {
			if icon := display.RecipientIcons[addr]; !strings.HasPrefix(icon, "mxc://") {
				t.Fatal("missing local chip image")
			}
		}
		if display.Contacts[bcc].PersonID != 0 || display.Contacts[oldBcc].PersonID != 0 {
			t.Fatal("Bcc-only role produced a contact")
		}
	}
	assertDisplay(incoming, []string{to, cc})
	assertDisplay(outgoing, []string{to, cc, bcc})
	assertDisplay(previous, []string{to, cc, oldBcc})
	if done, err := c.Store.Meta(ctx, logoRecipientsBackfill); err != nil || done != "1" {
		t.Fatal("recent local mail was not marked as checked")
	}
	outside, err := c.emailDisplayFor(outgoing.ID, store.GlobalProfile)
	if err != nil || len(outside.BCC) > 0 || len(outside.RecipientIcons) > 0 {
		t.Fatal("Bcc or icon escaped its profile")
	}
	auth, err := c.Store.LoadAuthState(ctx)
	if err != nil || len(auth.Senders) != 4 {
		t.Fatal("recipient proof was treated as sender authentication")
	}
	for _, addr := range []string{to, cc, bcc, oldBcc} {
		if _, ok := auth.Senders[addr]; ok {
			t.Fatal("recipient proof was treated as sender authentication")
		}
	}
	if avatar, err := c.reads.PersonAvatarOfIdentity(ctx, toID); err != nil || !strings.HasPrefix(avatar, "mxc://") {
		t.Fatal("known recipient lost its canonical icon")
	}
	// A recipient's picture does not authorize the same unauthenticated address in From.
	later := fixture("unauthenticated-from", to, "", toID, false)
	from, err := c.emailDisplayFor(later.ID, "")
	if err != nil || from.Avatar != "" || from.Contacts[to].Avatar != "" || from.RecipientIcons[to] == "" {
		t.Fatal("recipient role crossed the From authentication gate")
	}
	if !slices.ContainsFunc(events(), func(evt map[string]any) bool { return evt["type"] == "email.recipient_icons_changed" }) {
		t.Fatal("visible email chips were not notified to reload")
	}
}
