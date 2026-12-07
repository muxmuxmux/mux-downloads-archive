package api

import (
	"encoding/json"
	"strings"
	"testing"

	"most/core/sources/gmail"
	"most/core/store"
)

// TestThreadAvatarUsesAuthenticatedParticipantIcons (sender-logos.md "Website icons", views.md
// "Hub rows"): a thread face without a picture shows its domain's website icon only when the
// domain is authenticated and is no lookalike of a domain the user knows.
func TestThreadAvatarUsesAuthenticatedParticipantIcons(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	const account = "gmail:collage-fixture"
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: account, Kind: "email", Network: gmail.Network,
		LoginID: "me@example.net", RemoteName: "me@example.net"}); err != nil {
		t.Fatal(err)
	}
	conv, _, err := c.Store.EnsureConversation(ctx, "collage-thread", account, "email_thread")
	if err != nil {
		t.Fatal(err)
	}
	identity := func(network, native, email string) int64 {
		t.Helper()
		id, _, err := c.Store.EnsureIdentity(ctx, network, native, "")
		if err != nil {
			t.Fatal(err)
		}
		if err = c.Store.AddIdentityKey(ctx, id, "email", email); err != nil {
			t.Fatal(err)
		}
		return id
	}
	sender := identity(gmail.Network, "news@shop.example", "news@shop.example")
	carol := identity(gmail.Network, "carol@shop.example", "carol@shop.example")
	dan := identity(gmail.Network, "dan@quiet.example", "dan@quiet.example")
	fake := identity(gmail.Network, "billing@exarnple.com", "billing@exarnple.com")
	// Bob is a contact at example.com, so example.com is a domain the user knows.
	identity("androidcontacts", "acct/bob", "bob@example.com")
	for addr, result := range map[string]string{
		"news@shop.example": "pass", "noreply@quiet.example": "none", "billing@exarnple.com": "pass",
	} {
		domain := addr[strings.IndexByte(addr, '@')+1:]
		if err := c.Store.RecordSenderAuth(ctx, addr, domain, domain, result, 1); err != nil {
			t.Fatal(err)
		}
	}
	icon := map[string]string{}
	for _, domain := range []string{"shop.example", "quiet.example", "exarnple.com"} {
		blob, err := c.blobs.Put([]byte("icon-" + domain))
		if err != nil {
			t.Fatal(err)
		}
		icon[domain] = string(c.blobs.URI(blob))
		if err = c.Store.SetSenderLogo(ctx, &store.SenderLogo{OrgDomain: domain, Kind: store.LogoFavicon, Status: store.LogoOK,
			Blob: icon[domain], CheckedTS: c.now().UnixMilli()}); err != nil {
			t.Fatal(err)
		}
	}
	insert := func(native string, from int64, fromAddr string, to []int64, toAddrs ...string) {
		t.Helper()
		var addrs []gmail.Address
		for _, a := range toAddrs {
			addrs = append(addrs, gmail.Address{Addr: a})
		}
		p, _ := json.Marshal(gmail.Payload{From: gmail.Address{Addr: fromAddr}, To: addrs})
		it := &store.Item{AccountID: account, ConversationID: conv, NativeID: native, Kind: "email", TS: 10,
			SenderIdentityID: &from, Payload: p}
		if _, err := c.Store.InsertItem(ctx, it, false); err != nil {
			t.Fatal(err)
		}
		for _, id := range to {
			if err := c.Store.AddItemIdentity(ctx, it.ID, id, "to"); err != nil {
				t.Fatal(err)
			}
		}
	}
	insert("collage-1", sender, "news@shop.example", []int64{carol, dan}, "carol@shop.example", "dan@quiet.example")
	insert("collage-2", fake, "billing@exarnple.com", []int64{carol}, "carol@shop.example")
	if _, err := c.people.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	members, err := c.reads.ThreadParticipants(ctx, conv, "")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, m := range members {
		got[m.Name] = m.Avatar
	}
	want := map[string]string{
		"news@shop.example":    icon["shop.example"], // authenticated sender
		"carol@shop.example":   icon["shop.example"], // recipient on an authenticated domain
		"dan@quiet.example":    "",                   // the domain's mail is not authenticated
		"billing@exarnple.com": "",                   // lookalike of example.com
	}
	for name, avatar := range want {
		if got[name] != avatar {
			t.Errorf("%s: avatar = %q, want %q (all %v)", name, got[name], avatar, got)
		}
	}
	call(t, c, "logos.set_settings", map[string]any{"favicon": false, "bimi": true})
	if _, err := c.people.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	members, err = c.reads.ThreadParticipants(ctx, conv, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range members {
		if m.Avatar != "" {
			t.Errorf("website icons off: %s = %q", m.Name, m.Avatar)
		}
	}
}
