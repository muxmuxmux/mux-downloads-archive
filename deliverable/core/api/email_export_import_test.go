package api

import (
	"encoding/json"
	"reflect"
	"testing"

	"most/core/sources/gmail"
	"most/core/store"
)

func TestEmailDisplayScopesProviderExportShortcut(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	const mailbox = "alice@example.com"
	mailID := gmail.AccountID(mailbox)
	for _, account := range []store.Account{
		{ID: mailID, Kind: "email", Network: "gmail", LoginID: mailbox},
		{ID: "messenger:alice", Kind: "chat", Network: "messenger", LoginID: "alice"},
		{ID: "messenger:bob", Kind: "chat", Network: "messenger", LoginID: "bob"},
		{ID: "instagram:alice", Kind: "chat", Network: "instagram", LoginID: "alice"},
		{ID: "messenger:unconfigured", Network: "messenger", LoginID: "unconfigured", State: "UNCONFIGURED"},
		{ID: "fbexport:earlier", Network: "fbexport"},
	} {
		if err := c.Store.UpsertAccount(ctx, &account); err != nil {
			t.Fatal(err)
		}
	}
	profile, err := c.Store.CreateProfile(ctx, "Fixture", "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{mailID, "messenger:alice", "instagram:alice", "messenger:unconfigured"} {
		if err := c.Store.SetAccountMember(ctx, profile.ID, id, true); err != nil {
			t.Fatal(err)
		}
	}
	conv, _, err := c.Store.EnsureConversation(ctx, "export-fixture", mailID, "email_thread")
	if err != nil {
		t.Fatal(err)
	}
	insert := func(id, subject, html string, fromMe bool) int64 {
		t.Helper()
		from, domain := "notice@facebookmail.com", "facebookmail.com"
		if html != "" {
			from, domain = "export-notice@account.meta.com", "meta.com"
		}
		text, quoted := gmail.Strip("", html)
		payload, err := json.Marshal(gmail.Payload{
			Subject: subject, From: gmail.Address{Addr: from}, To: []gmail.Address{{Addr: mailbox}},
			Auth: &gmail.AuthResult{DMARC: "pass", Domain: domain, Server: "mx.google.com"},
			Text: text, Quoted: quoted, HasHTML: html != "",
		})
		if err != nil {
			t.Fatal(err)
		}
		item := &store.Item{AccountID: mailID, ConversationID: conv, NativeID: id, Kind: "email", TS: 10,
			FromMe: fromMe, Payload: payload}
		if _, err := c.Store.InsertItem(ctx, item, false); err != nil {
			t.Fatal(err)
		}
		return item.ID
	}
	assert := func(itemID int64, scope string, want *emailExportImport) {
		t.Helper()
		got, err := c.emailDisplayFor(itemID, scope)
		if err != nil || !reflect.DeepEqual(got.ExportImport, want) {
			t.Fatalf("export shortcut = %+v, want %+v, err %v", got.ExportImport, want, err)
		}
	}
	facebook := insert("facebook-ready", "Your Facebook download is ready", "", false)
	assert(facebook, profile.ID, &emailExportImport{"messenger", []string{"messenger:alice"}})
	assert(facebook, store.EverythingProfile, &emailExportImport{"messenger", []string{"messenger:alice", "messenger:bob"}})
	assert(facebook, store.GlobalProfile, nil)
	instagram := insert("instagram-ready", "Your Instagram information is ready to download", "", false)
	assert(instagram, profile.ID, &emailExportImport{"instagram", []string{"instagram:alice"}})
	for _, fixture := range []struct {
		provider, network string
	}{
		{"Facebook", "messenger"},
		{"Instagram", "instagram"},
	} {
		html := `<p>Hello,</p><p>The information you requested for <strong>` + fixture.provider + `</strong> is now available to download. Keep a copy for your records.</p><p><a href="https://example.com/ready?opaque=fixture">Review export</a></p>`
		metaReady := insert("meta-"+fixture.network, "Your information is ready to download", html, false)
		assert(metaReady, profile.ID, &emailExportImport{fixture.network, []string{fixture.network + ":alice"}})
		assert(metaReady, store.GlobalProfile, nil)
	}
	assert(insert("sent", "Your Facebook download is ready", "", true), profile.ID, nil)
	assert(insert("generic", "Your Meta information is ready", "", false), profile.ID, nil)
	if err := c.Store.SetAccountMember(ctx, profile.ID, "messenger:alice", false); err != nil {
		t.Fatal(err)
	}
	assert(facebook, profile.ID, nil)
	if err := c.Store.DeleteItemForMe(ctx, "facebook-ready"); err != nil {
		t.Fatal(err)
	}
	if got, err := c.emailDisplayFor(facebook, store.EverythingProfile); err == nil || got.ExportImport != nil {
		t.Fatalf("deleted email got a shortcut: %+v, %v", got.ExportImport, err)
	}
}
