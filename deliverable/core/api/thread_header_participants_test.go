package api

import (
	"encoding/json"
	"testing"

	"most/core/sources/gmail"
	"most/core/store"
)

// TestThreadAvatarFallsBackToHeaderAddresses (views.md "Hub rows"): a thread without participant
// identities builds its faces from the stored headers, without the user's own address; GitHub's
// addresses become the GitHub mark, and only a thread with no other address keeps the mail glyph.
func TestThreadAvatarFallsBackToHeaderAddresses(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	const account = "gmail:header-faces"
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: account, Kind: "email", Network: gmail.Network,
		LoginID: "me@example.net", RemoteName: "me@example.net"}); err != nil {
		t.Fatal(err)
	}
	if err := c.Store.RecordSenderAuth(ctx, "noreply@shop.example", "shop.example", "shop.example", "pass", 1); err != nil {
		t.Fatal(err)
	}
	blob, err := c.blobs.Put([]byte("shop-icon"))
	if err != nil {
		t.Fatal(err)
	}
	icon := string(c.blobs.URI(blob))
	if err = c.Store.SetSenderLogo(ctx, &store.SenderLogo{OrgDomain: "shop.example", Kind: store.LogoFavicon,
		Status: store.LogoOK, Blob: icon, CheckedTS: c.now().UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	thread := func(native string, p gmail.Payload) int64 {
		t.Helper()
		conv, _, err := c.Store.EnsureConversation(ctx, native, account, "email_thread")
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(p)
		// No sender identity and no participant rows, as on the threads that showed the envelope.
		if _, err = c.Store.InsertItem(ctx, &store.Item{AccountID: account, ConversationID: conv, NativeID: native + "-1",
			Kind: "email", TS: 10, Payload: raw}, false); err != nil {
			t.Fatal(err)
		}
		return conv
	}
	me := gmail.Address{Name: "Me", Addr: "ME@example.net"}
	shop := thread("header-shop", gmail.Payload{From: gmail.Address{Name: "Shop Orders", Addr: "orders@shop.example"},
		To: []gmail.Address{me}, Cc: []gmail.Address{{Addr: "bob@other.example"}}})
	github := thread("header-github", gmail.Payload{From: gmail.Address{Name: "Alice", Addr: "notifications@github.com"},
		To: []gmail.Address{{Addr: "repo@noreply.github.com"}}, Cc: []gmail.Address{me, {Addr: "mention@noreply.github.com"}}})
	alone := thread("header-alone", gmail.Payload{From: me, To: []gmail.Address{me}})

	got, err := c.reads.ThreadAvatarMembers(ctx, []int64{shop, github, alone}, "")
	if err != nil {
		t.Fatal(err)
	}
	if m := got[shop]; len(m) != 2 || m[0].Name != "Shop Orders" || m[0].Avatar != icon || m[1].Name != "bob@other.example" || m[1].Avatar != "" {
		t.Fatalf("shop faces = %+v", m)
	}
	if m := got[shop]; m[0].PersonID == m[1].PersonID || m[0].PersonID >= 0 {
		t.Fatalf("header faces need distinct synthetic keys: %+v", m)
	}
	if m := got[github]; len(m) != 1 || m[0].Avatar != GitHubMarkAvatar {
		t.Fatalf("github faces = %+v", m)
	}
	if m := got[alone]; len(m) != 0 {
		t.Fatalf("the user's own thread has no faces: %+v", m)
	}
	// The full roster for the thread profile uses the same fallback.
	if all, err := c.reads.ThreadParticipants(ctx, shop, ""); err != nil || len(all) != 2 {
		t.Fatalf("roster = %+v, %v", all, err)
	}
}
