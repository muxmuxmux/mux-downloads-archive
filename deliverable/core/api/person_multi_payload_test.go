package api

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"most/core/store"
)

func TestPersonMultiAttachmentChecksEveryRouteAndCopiesBytes(t *testing.T) {
	file := filepath.Join(t.TempDir(), "fixture.pdf")
	data := []byte("%PDF-1.7\nfixture")
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	attachment, frozen, err := personMultiReadAttachment(&mediaParams{
		Path: file, Kind: "file", Mime: "application/pdf", Name: "fixture.pdf",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if string(frozen) != string(data) || attachment.Size != int64(len(data)) {
		t.Fatal("attachment was not captured independently of the draft path")
	}
	if err := personMultiCheckAttachment(personMultiEmailMedia(), attachment, "Shared body"); err != nil {
		t.Fatal(err)
	}
	chat := &MediaFeatures{Kinds: map[string]*MediaKind{"file": {MimeTypes: map[string]int{"application/pdf": 2}, MaxSize: 8, Caption: true}}}
	if err := personMultiCheckAttachment(chat, attachment, "Shared body"); err == nil {
		t.Fatal("accepted beyond a route's size limit")
	}
	chat.Kinds["file"].MaxSize = 999
	chat.Kinds["file"].Caption = false
	if err := personMultiCheckAttachment(chat, attachment, "Shared body"); err == nil {
		t.Fatal("accepted shared text through a route without captions")
	}
	if err := personMultiCheckAttachment(chat, attachment, ""); err != nil {
		t.Fatal(err)
	}
	if err := personMultiCheckAttachment(chat, &store.PersonMultiSendAttachment{
		Kind: "file", Mime: "application/zip", Size: 5,
	}, ""); err == nil {
		t.Fatal("accepted an unadvertised MIME type")
	}
}

func TestPersonMultiGoogleChatWaitsForExactLocalOwner(t *testing.T) {
	c, _ := newBareCore(t)
	ctx, cancel := context.WithTimeout(c.ctx, 2*time.Second)
	defer cancel()
	person := broadcastPerson(t, c, "Alice Fixture", "fixture-target", true)
	other := broadcastPerson(t, c, "Bob Fixture", "fixture-other", true)
	const account = "googlechat:fixture"
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: account, Network: "googlechat", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	id, _, err := c.Store.EnsureConversation(ctx, "!exact-google-chat:most.local", account, "dm")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Store.SetConversationThreadPerson(ctx, id, other); err != nil {
		t.Fatal(err)
	}
	opened, err := c.Store.GetConversation(ctx, id)
	if err != nil || opened == nil {
		t.Fatalf("open fixture: %+v, %v", opened, err)
	}
	route := DirectAddressRoute{Network: "googlechat", AccountID: account, Kind: directEmail, Address: "alice@example.com"}
	lane := &store.BroadcastRecipient{PersonID: &person}
	type result struct {
		conv *store.Conversation
		err  error
	}
	resolved := make(chan result, 1)
	go func() {
		conv, err := c.verifiedPersonMultiAddressRoom(ctx, opened, route, lane)
		resolved <- result{conv, err}
	}()
	select {
	case got := <-resolved:
		t.Fatalf("conflicting ownership returned before verification: %+v", got)
	case <-time.After(160 * time.Millisecond):
	}
	if err := c.Store.SetConversationThreadPerson(ctx, id, person); err != nil {
		t.Fatal(err)
	}
	got := <-resolved
	if got.err != nil || got.conv == nil || got.conv.ID != id || got.conv.ThreadPersonID == nil || *got.conv.ThreadPersonID != person {
		t.Fatalf("verified room did not settle: %+v", got)
	}
	if err := c.Store.SetConversationThreadPerson(ctx, id, other); err != nil {
		t.Fatal(err)
	}
	unresolved, deadline := context.WithTimeout(ctx, 200*time.Millisecond)
	defer deadline()
	if conv, err := c.verifiedPersonMultiAddressRoom(unresolved, opened, route, lane); conv != nil || !errors.Is(err, errPersonMultiChatOwnerConflict) {
		t.Fatalf("persistent conflict was accepted or lost its reason: %+v, %v", conv, err)
	}
	if conv, err := c.verifiedPersonMultiAddressRoom(ctx, opened, route, &store.BroadcastRecipient{
		PersonID: &person, ConversationID: id + 1,
	}); conv != nil || !errors.Is(err, errPersonMultiChatChanged) {
		t.Fatalf("frozen chat was substituted: %+v, %v", conv, err)
	}
}

func TestPersonMultiSubmitClearsOnlyTheSubmittedDraft(t *testing.T) {
	c, _ := newBareCore(t)
	person := broadcastPerson(t, c, "Alice Fixture", "fixture-target", true)
	thread := store.PersonThreadID(person)
	draft := func() string {
		key, err := c.draftKey(draftParams{ThreadID: thread})
		if err != nil {
			t.Fatal(err)
		}
		text, err := c.getDraft(key)
		if err != nil {
			t.Fatal(err)
		}
		return text
	}
	for _, tc := range []struct {
		name, stored, text, subject, want string
	}{
		{"plain text", "Hello there ", "Hello there", "", ""},
		{"with email subject", personDraftSubjectMark + "Plans\nHello there", "Hello there", "Plans", ""},
		{"typed after submitting", "Hello there, and more", "Hello there", "", "Hello there, and more"},
		{"subject changed", personDraftSubjectMark + "Other\nHello there", "Hello there", "Plans", personDraftSubjectMark + "Other\nHello there"},
	} {
		call(t, c, "draft.set", map[string]any{"thread_id": thread, "text": tc.stored})
		c.clearSubmittedPersonDraft(person, tc.text, tc.subject)
		if got := draft(); got != tc.want {
			t.Fatalf("%s: draft %q, want %q", tc.name, got, tc.want)
		}
	}
}
