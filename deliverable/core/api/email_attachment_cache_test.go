package api

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"most/core/sources/gmail"
	"most/core/sources/gmail/gmailtest"
	"most/core/store"
)

const syntheticAttachmentContent = "fixture-bytes"

var syntheticAttachment = "From: alice@example.com\r\nTo: bob@example.com\r\nMIME-Version: 1.0\r\n" +
	"Content-Type: application/octet-stream\r\nContent-Disposition: attachment; filename=fixture.bin\r\n" +
	"Content-Transfer-Encoding: base64\r\n\r\n" + base64.StdEncoding.EncodeToString([]byte(syntheticAttachmentContent)) + "\r\n"

func insertAttachmentFixture(t *testing.T, c *Core, network string, payload gmail.Payload, raw string) *store.Item {
	t.Helper()
	account := network + ":fixture"
	if err := c.Store.UpsertAccount(c.ctx, &store.Account{ID: account, Network: network, Kind: "email"}); err != nil {
		t.Fatal(err)
	}
	conversation, _, err := c.Store.EnsureConversation(c.ctx, "mailbox:"+account, account, "email_thread")
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(&payload)
	if err != nil {
		t.Fatal(err)
	}
	item := &store.Item{AccountID: account, ConversationID: conversation, Kind: "email",
		NativeID: "email:" + account, Payload: encoded}
	if raw != "" {
		item.BlobRef, err = c.blobs.Put([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
	}
	if inserted, err := c.Store.InsertItem(c.ctx, item, false); err != nil || !inserted {
		t.Fatalf("insert attachment fixture: %v", err)
	}
	return item
}

func TestEmailAttachmentCacheReconstructsVerifiedLocalPart(t *testing.T) {
	c, _ := newBareCore(t)
	item := insertAttachmentFixture(t, c, gmail.POP3Network, gmail.Payload{}, syntheticAttachment)
	list, err := c.emailAttachments(item.ID)
	if err != nil || len(list) != 1 || !list[0].Cached || len(list[0].CacheKey) != 64 {
		t.Fatalf("verified source missing: %v", err)
	}
	req := emailAttachmentRequest{ItemID: item.ID, Part: "1", Preview: true, StageCache: true}
	for i := 0; i < 2; i++ {
		part, err := c.emailAttachment(req)
		if err != nil || !part.Staged || part.CacheKey != list[0].CacheKey {
			t.Fatalf("expected a recoverable extraction: %v", err)
		}
		if filepath.Dir(part.Path) != filepath.Join(c.cfg.DataDir, "email-attachment-stage") ||
			!strings.HasPrefix(filepath.Base(part.Path), "part-"+part.CacheKey+"-") {
			t.Fatal("handoff outside its private staging path")
		}
		bytes, err := os.ReadFile(part.Path)
		if err != nil || string(bytes) != syntheticAttachmentContent {
			t.Fatalf("attachment bytes mismatch: %v", err)
		}
		if err := os.Remove(part.Path); err != nil {
			t.Fatal(err)
		}
	}
	req.CacheHitKey = list[0].CacheKey
	hit, err := c.emailAttachment(req)
	if err != nil || hit.Staged || hit.Path != "" || hit.CacheKey != list[0].CacheKey {
		t.Fatalf("validated cache hit should skip extraction: %v", err)
	}
	if _, err := os.Stat(c.attachmentPath(item.ID, list[0].AttachmentPart)); !os.IsNotExist(err) {
		t.Fatalf("cache extraction made a duplicate retained file: %v", err)
	}
}

func TestEmailAttachmentCacheCompactUsesOnlyCurrentOriginalDescriptor(t *testing.T) {
	c, _ := newBareCore(t)
	payload := gmail.Payload{
		CompactMIME:      true,
		AttachmentSource: &gmail.AttachmentSource{Mailbox: "Sent", UID: 8, UIDValidity: 2},
		Attachments:      []gmail.Attachment{{Part: "2.3", Name: "deferred.pdf", Type: "application/pdf", WireSize: 19, Deferred: true}},
	}
	item := insertAttachmentFixture(t, c, gmail.IMAPNetwork, payload, syntheticAttachment)
	list, err := c.emailAttachments(item.ID)
	if err != nil || len(list) != 1 || list[0].Part != "2.3" || list[0].Cached || !list[0].Deferred ||
		list[0].WireSize != 19 || len(list[0].CacheKey) != 64 {
		t.Fatalf("compact MIME leaked its synthetic part: %v", err)
	}
	req := emailAttachmentRequest{ItemID: item.ID, Part: "2.3", Preview: true, StageCache: true, CacheHitKey: list[0].CacheKey}
	hit, err := c.emailAttachment(req)
	if err != nil || hit.Staged || hit.Path != "" || hit.CacheKey != req.CacheHitKey {
		t.Fatalf("valid deferred cache hit should work offline: %v", err)
	}
	payload.AttachmentSource.UIDValidity++
	encoded, err := json.Marshal(&payload)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Store.DB.ExecContext(c.ctx, "UPDATE most_item SET payload = ? WHERE id = ?", string(encoded), item.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.emailAttachment(req); err == nil || !strings.Contains(err.Error(), "preview never downloads") {
		t.Fatalf("old cache identity was reused or preview used the network: %v", err)
	}
	req.Preview = false
	if _, err := c.emailAttachment(req); err == nil || !strings.Contains(err.Error(), "isn’t connected") {
		t.Fatalf("missing cached part should require its original account: %v", err)
	}
	if files, err := os.ReadDir(filepath.Join(c.cfg.DataDir, "email-attachment-stage")); err != nil || len(files) != 0 {
		t.Fatalf("failed deferred fetch left a handoff file: %v", err)
	}

	accountChanged := *item
	accountChanged.AccountID = "imap:other"
	if deferredAttachmentCacheKey(item, payload.AttachmentSource, "2.3") == deferredAttachmentCacheKey(&accountChanged, payload.AttachmentSource, "2.3") {
		t.Fatal("deferred cache identity did not bind the account")
	}
	if deferredAttachmentCacheKey(item, &gmail.AttachmentSource{Mailbox: "Sent", UID: 8}, "2.3") != "" {
		t.Fatal("unverified deferred source got a key")
	}
}

func TestEmailAttachmentCacheStagesOnlyAfterExplicitDeferredFetch(t *testing.T) {
	c, _ := newBareCore(t)
	const login, password = "reader@example.com", "fixture-password"
	fake := gmailtest.New(t, login, password)
	uid := fake.Add(&gmailtest.Msg{Raw: []byte(syntheticAttachment), Labels: []string{`\Inbox`}})
	payload := gmail.Payload{
		CompactMIME:      true,
		AttachmentSource: &gmail.AttachmentSource{Mailbox: "INBOX", UID: uid, UIDValidity: 7},
		Attachments: []gmail.Attachment{
			{Part: "1", Name: "fixture.bin", Type: "application/octet-stream", Deferred: true},
		},
	}
	item := insertAttachmentFixture(t, c, gmail.Network, payload, "")
	options := c.gmailOptions(item.AccountID, login, gmail.AppPassword{Username: login, Password: password})
	options.IMAPAddr, options.Plain = fake.Addr(), true
	c.mu.Lock()
	c.gmail[item.AccountID] = &gmailHandle{acc: gmail.New(options)}
	c.mu.Unlock()
	disconnect := func() {
		c.mu.Lock()
		delete(c.gmail, item.AccountID)
		c.mu.Unlock()
	}
	t.Cleanup(disconnect)
	req := emailAttachmentRequest{ItemID: item.ID, Part: "1", Preview: true, StageCache: true}
	if _, err := c.emailAttachment(req); err == nil || fake.PartFetches() != 0 {
		t.Fatalf("preview attempted to fetch the deferred part: %v", err)
	}
	req.Preview = false
	part, err := c.emailAttachment(req)
	if err != nil || !part.Staged || part.Cached || fake.PartFetches() == 0 {
		t.Fatalf("explicit exact fetch did not stage a recoverable part: %v", err)
	}
	bytes, err := os.ReadFile(part.Path)
	if err != nil || string(bytes) != syntheticAttachmentContent {
		t.Fatalf("exact attachment bytes missing: %v", err)
	}
	fetches := fake.PartFetches()
	disconnect()
	req.CacheHitKey = part.CacheKey
	hit, err := c.emailAttachment(req)
	if err != nil || hit.Path != "" || hit.CacheKey != part.CacheKey || fake.PartFetches() != fetches {
		t.Fatalf("cached part made another provider request or needed a connection: %v", err)
	}
}

func TestEmailAttachmentCacheRetainsOlderDecodedCopies(t *testing.T) {
	c, _ := newBareCore(t)
	item := insertAttachmentFixture(t, c, gmail.POP3Network,
		gmail.Payload{Attachments: []gmail.Attachment{{Part: "1", Name: "old.bin", Type: "application/octet-stream"}}}, "")
	path := c.attachmentPath(item.ID, gmail.AttachmentPart{Part: "1", Name: "old.bin", Type: "application/octet-stream"})
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("retained fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	part, err := c.emailAttachment(emailAttachmentRequest{ItemID: item.ID, Part: "1", StageCache: true})
	if err != nil || part.Staged || part.CacheKey != "" || part.Path != path {
		t.Fatalf("older attachment should stay retained: %v", err)
	}
}
