package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"iter"
	"strings"
	"testing"
	"time"

	"most/core/store"
)

func TestCurrentArchiveGraphCanReadWithoutASignedInNetwork(t *testing.T) {
	c, _ := newBareCore(t)
	c.cfg.MacHost = true
	archive := store.CurrentArchiveImport{
		ID: strings.Repeat("b", 64),
		Graph: archiveRows(
			store.CurrentArchiveGraphRecord{Table: "graph_entities", Key: "[1]", Data: `{"id":1,"kind":"identity","label":"Off-platform Alice"}`},
			store.CurrentArchiveGraphRecord{Table: "graph_entities", Key: "[2]", Data: `{"id":2,"kind":"identity","label":"Off-platform Bob"}`},
			store.CurrentArchiveGraphRecord{Table: "graph_claims", Key: "[1]", Data: `{"id":1,"subject":1,"object":2,"predicate":"friend","status":"active"}`},
		),
	}
	if _, err := c.ApplyCurrentArchive(c.ctx, store.GlobalProfile, archive); err != nil {
		t.Fatal(err)
	}
	page := archivePage[store.CurrentArchiveGraphEntity](t, c, "archive.current.graph", map[string]any{"query": "Alice"})
	if len(page.Rows) != 1 || page.Rows[0].Name != "Off-platform Alice" {
		t.Fatalf("offline Graph query = %+v", page)
	}
	facts := archivePage[store.CurrentArchiveGraphFact](t, c, "archive.current.graph.facts", map[string]any{"graph_entity_id": page.Rows[0].ID})
	if len(facts.Rows) != 1 || facts.Rows[0].Related != "Off-platform Bob" {
		t.Fatalf("offline relationship = %+v", facts)
	}
	if _, err := c.handle("archive.current.graph", json.RawMessage(`{"profile_id":"another-profile"}`)); !errors.Is(err, store.ErrCurrentArchiveProfile) {
		t.Fatalf("profile-mismatched Graph query returned %v", err)
	}
}

func archiveRows[T any](rows ...T) iter.Seq2[T, error] {
	return func(yield func(T, error) bool) {
		for _, row := range rows {
			if !yield(row, nil) {
				return
			}
		}
	}
}

func archivePage[T any](t *testing.T, c *Core, method string, params map[string]any) store.CurrentArchivePage[T] {
	t.Helper()
	var out store.CurrentArchivePage[T]
	if err := json.Unmarshal(call(t, c, method, params), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestCurrentArchivePreservesLiveRoutesAndImportsHistory(t *testing.T) {
	c, events := newBareCore(t)
	c.cfg.MacHost = true
	ctx := c.ctx
	profile, err := c.Store.CreateProfile(ctx, "Work", "", "")
	if err != nil {
		t.Fatal(err)
	}
	const account = "whatsapp:fixture"
	if err = c.Store.UpsertAccount(ctx, &store.Account{ID: account, Network: "whatsapp", Kind: "chat",
		LoginID: "fixture-login", RemoteName: "Current account"}); err != nil {
		t.Fatal(err)
	}
	if err = c.Store.SetAccountMember(ctx, profile.ID, account, true); err != nil {
		t.Fatal(err)
	}
	const native = "!route:example.com"
	liveID, _, err := c.Store.EnsureConversation(ctx, native, account, "group")
	if err != nil {
		t.Fatal(err)
	}
	current := &store.Item{AccountID: account, ConversationID: liveID, Kind: "message", NativeID: "$live", Summary: "Live text", TS: 500}
	if _, err = c.Store.InsertItem(ctx, current, true); err != nil {
		t.Fatal(err)
	}
	if err = c.Store.SetPref(ctx, "", "fixture.setting", "keep"); err != nil {
		t.Fatal(err)
	}
	if err = c.Store.SetSourceState(ctx, account, "fixture.cursor", "current"); err != nil {
		t.Fatal(err)
	}
	queue, err := c.Store.AddScheduled(ctx, liveID, "A draft to be sent", "", "", time.Now().Add(24*time.Hour).UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	liveCounts := func() (items, accounts int) {
		t.Helper()
		if err := c.Store.DB.QueryRow(`SELECT (SELECT COUNT(*) FROM most_item),(SELECT COUNT(*) FROM most_account)`).Scan(&items, &accounts); err != nil {
			t.Fatal(err)
		}
		return items, accounts
	}
	itemsBefore, accountsBefore := liveCounts()
	bytesFixture := []byte("fixture attachment")
	digest := sha256.Sum256(bytesFixture)
	hash := hex.EncodeToString(digest[:])
	archive := store.CurrentArchiveImport{
		ID: strings.Repeat("a", 64),
		Contacts: archiveRows(store.CurrentArchiveContact{SourceID: 1, Name: "Alice Example", Identities: []store.CurrentArchiveIdentity{
			{SourceID: 1, Network: "email", NativeID: "alice@example.com", Name: "Alice", Fields: []store.CurrentArchiveField{{Kind: "email", Value: "alice@example.com"}}},
		}}),
		Conversations: archiveRows(
			store.CurrentArchiveConversation{SourceID: 1, Network: "whatsapp", AccountID: account,
				ProviderID: "fixture-login", NativeID: native, Kind: "group", Title: "Exact archive"},
			store.CurrentArchiveConversation{SourceID: 2, Network: "whatsapp", AccountID: account,
				ProviderID: "other-login", NativeID: native, Kind: "group", Title: "Different login"}),
		Items: archiveRows(
			store.CurrentArchiveItem{SourceID: 1, ConversationSourceID: 1, NativeID: "$live", Kind: "message", Summary: "Duplicate text", Timestamp: 500},
			store.CurrentArchiveItem{SourceID: 2, ConversationSourceID: 1, NativeID: "$archive", Kind: "message", Summary: "Older history",
				Timestamp: 100, SenderName: "Alice", Attachment: hash},
			store.CurrentArchiveItem{SourceID: 3, ConversationSourceID: 2, NativeID: "$other", Kind: "message", Timestamp: 400}),
		OpenBlob: func(string) (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(bytesFixture)), nil
		},
	}
	receipt, err := c.ApplyCurrentArchive(ctx, profile.ID, archive)
	if err != nil || receipt.ContactsAdded != 1 || receipt.IdentitiesAdded != 1 || receipt.ConversationsAdded != 2 || receipt.ItemsAdded != 3 {
		t.Fatalf("archive receipt = %+v, %v", receipt, err)
	}
	if again, err := c.ApplyCurrentArchive(ctx, profile.ID, archive); err != nil || again.ItemsAdded != 0 || again.ContactsAdded != 0 {
		t.Fatalf("repeated import added rows: %+v, %v", again, err)
	}
	if _, err := c.ApplyCurrentArchive(ctx, store.GlobalProfile, archive); err == nil {
		t.Fatal("another profile could claim an imported archive")
	}
	all := archivePage[store.CurrentArchiveConversationView](t, c, "archive.current.conversations", map[string]any{"profile_id": profile.ID, "limit": 1})
	if len(all.Rows) != 1 || all.Next != all.Rows[0].ID {
		t.Fatalf("first page: %+v", all)
	}
	next := archivePage[store.CurrentArchiveConversationView](t, c, "archive.current.conversations", map[string]any{"profile_id": profile.ID, "after": all.Next})
	if len(next.Rows) != 1 || next.Rows[0].Title != "Different login" {
		t.Fatalf("next page: %+v", next)
	}
	match := archivePage[store.CurrentArchiveConversationView](t, c, "archive.current.conversations",
		map[string]any{"profile_id": profile.ID, "conversation_id": liveID})
	if len(match.Rows) != 1 || match.Rows[0].Title != "Exact archive" {
		t.Fatalf("exact-account directory matches: %+v", match)
	}
	archiveConversation := match.Rows[0].ID
	params := map[string]any{"profile_id": profile.ID, "conversation_id": liveID, "archive_conversation_id": archiveConversation}
	items := archivePage[store.CurrentArchiveItemView](t, c, "archive.current.items", params)
	if len(items.Rows) != 1 || items.Rows[0].Summary != "Older history" || items.Rows[0].Attachment != string(c.blobs.URI(hash)) {
		t.Fatalf("archive overlay: %+v", items)
	}
	delete(params, "conversation_id")
	if all := archivePage[store.CurrentArchiveItemView](t, c, "archive.current.items", params); len(all.Rows) != 2 || all.Rows[0].Summary != "Older history" {
		t.Fatalf("archive keeps both original messages in time order: %+v", all)
	}
	delete(params, "profile_id")
	if outside := archivePage[store.CurrentArchiveItemView](t, c, "archive.current.items", params); len(outside.Rows) != 0 {
		t.Fatal("archive content escaped its import profile")
	}
	contacts := archivePage[store.CurrentArchiveContactView](t, c, "archive.current.contacts", map[string]any{"profile_id": profile.ID, "query": "alice"})
	if len(contacts.Rows) != 1 || contacts.Rows[0].Name != "Alice Example" || len(contacts.Rows[0].Identities) != 1 {
		t.Fatalf("archive contacts: %+v", contacts)
	}
	if items, accounts := liveCounts(); items != itemsBefore || accounts != accountsBefore {
		t.Fatalf("archive changed live item or account counts: %d/%d", items, accounts)
	}
	if conv, err := c.Store.GetConversation(ctx, liveID); err != nil || conv.UnreadCount != 1 || conv.Preview != current.Summary {
		t.Fatalf("live view was changed: %+v, %v", conv, err)
	}
	if prefs, err := c.Store.Prefs(ctx, ""); err != nil || prefs["fixture.setting"] != "keep" {
		t.Fatalf("preferences changed: %v, %v", prefs, err)
	}
	if cursor, err := c.Store.SourceState(ctx, account, "fixture.cursor"); err != nil || cursor != "current" {
		t.Fatalf("source cursor changed: %q, %v", cursor, err)
	}
	if saved, err := c.Store.GetScheduled(ctx, queue.ID); err != nil || saved == nil ||
		saved.Status != queue.Status || saved.DueTS != queue.DueTS || saved.Text != queue.Text {
		t.Fatalf("outbound queue changed: %+v, %v", saved, err)
	}
	var changed int
	for _, event := range events() {
		if event["type"] == "item.added" {
			t.Fatal("history import emitted a live message event")
		}
		if event["type"] == "archive.current.changed" {
			changed++
		}
	}
	if changed != 1 {
		t.Fatalf("archive events = %d, want one", changed)
	}

	invalid := archive
	invalid.ID = strings.Repeat("b", 64)
	invalid.Items = archiveRows(store.CurrentArchiveItem{SourceID: 4, ConversationSourceID: 99, NativeID: "$bad", Kind: "email"})
	if _, err := c.ApplyCurrentArchive(ctx, profile.ID, invalid); err == nil {
		t.Fatal("archive with a missing conversation succeeded")
	}
	var receipts int
	if err := c.Store.DB.QueryRow(`SELECT COUNT(*) FROM most_current_archive`).Scan(&receipts); err != nil || receipts != 1 {
		t.Fatalf("failed archive partially committed: %d %v", receipts, err)
	}
}

func TestCurrentArchiveRosterAndEmailRecipients(t *testing.T) {
	c, _ := newBareCore(t)
	c.cfg.MacHost = true
	profile, err := c.Store.CreateProfile(c.ctx, "Archive fixture", "", "")
	if err != nil {
		t.Fatal(err)
	}
	archive := store.CurrentArchiveImport{
		ID:            strings.Repeat("b", 64),
		Conversations: archiveRows(store.CurrentArchiveConversation{SourceID: 1, NativeID: "fixture-thread", Kind: "group"}),
		Items: archiveRows(
			store.CurrentArchiveItem{SourceID: 2, ConversationSourceID: 1, NativeID: "received", Kind: "email", Timestamp: 1},
			store.CurrentArchiveItem{SourceID: 3, ConversationSourceID: 1, NativeID: "sent", Kind: "email", Outgoing: true, Timestamp: 2}),
	}
	apply := func(data store.CurrentArchiveImport) store.CurrentArchiveReceipt {
		t.Helper()
		receipt, err := c.ApplyCurrentArchive(c.ctx, profile.ID, data)
		if err != nil {
			t.Fatal(err)
		}
		return receipt
	}
	apply(archive)
	params := map[string]any{"profile_id": profile.ID}
	threads := archivePage[store.CurrentArchiveConversationView](t, c, "archive.current.conversations", params)
	if len(threads.Rows) != 1 {
		t.Fatalf("threads = %+v", threads)
	}
	params["archive_conversation_id"] = threads.Rows[0].ID
	members := func() []store.CurrentArchiveParticipantView {
		t.Helper()
		return archivePage[store.CurrentArchiveParticipantView](t, c, "archive.current.members", params).Rows
	}
	if rows := members(); len(rows) != 0 {
		t.Fatalf("archive without memberships = %+v", rows)
	}

	archive.Members = archiveRows(
		store.CurrentArchiveParticipant{ParentSourceID: 1, IdentitySourceID: 7},
		store.CurrentArchiveParticipant{ParentSourceID: 1, IdentitySourceID: 9})
	archive.Participants = archiveRows(
		store.CurrentArchiveParticipant{ParentSourceID: 2, IdentitySourceID: 7, Role: "from"},
		store.CurrentArchiveParticipant{ParentSourceID: 2, IdentitySourceID: 9, Role: "to"},
		store.CurrentArchiveParticipant{ParentSourceID: 2, IdentitySourceID: 7, Role: "cc"},
		store.CurrentArchiveParticipant{ParentSourceID: 2, IdentitySourceID: 9, Role: "bcc"},
		store.CurrentArchiveParticipant{ParentSourceID: 3, IdentitySourceID: 9, Role: "bcc"})
	if receipt := apply(archive); receipt.ItemsAdded != 0 || receipt.MembersAdded != 2 || receipt.ParticipantsAdded != 5 {
		t.Fatalf("history backfill = %+v", receipt)
	}
	if receipt := apply(archive); receipt.MembersAdded != 0 || receipt.ParticipantsAdded != 0 {
		t.Fatalf("repeated backfill = %+v", receipt)
	}
	if rows := members(); len(rows) != 2 || rows[0].ContactID != 0 || rows[0].Name != "" {
		t.Fatalf("history without contacts = %+v", rows)
	}

	apply(store.CurrentArchiveImport{ID: archive.ID,
		Contacts: archiveRows(store.CurrentArchiveContact{SourceID: 5, Name: "Alice Example", Identities: []store.CurrentArchiveIdentity{
			{SourceID: 7, Network: "email", NativeID: "alice@example.com", Name: "Alice"},
		}})})
	roster := members()
	if len(roster) != 2 || roster[0].Name != "Alice" || roster[0].ContactID == 0 || roster[1].ContactID != 0 {
		t.Fatalf("roster after contacts import = %+v", roster)
	}
	contacts := archivePage[store.CurrentArchiveContactView](t, c, "archive.current.contacts",
		map[string]any{"profile_id": profile.ID, "archive_contact_id": roster[0].ContactID})
	if len(contacts.Rows) != 1 || contacts.Rows[0].Name != "Alice Example" {
		t.Fatalf("linked archived contact = %+v", contacts)
	}
	rows := archivePage[store.CurrentArchiveItemView](t, c, "archive.current.items", params).Rows
	if len(rows) != 2 {
		t.Fatalf("email rows = %+v", rows)
	}
	incoming, sent := rows[0].Participants, rows[1].Participants
	if len(incoming) != 3 || incoming[0].Role != "cc" || incoming[0].ContactID != roster[0].ContactID ||
		incoming[1].Role != "from" || incoming[2].Role != "to" || incoming[2].ContactID != 0 ||
		len(sent) != 1 || sent[0].Role != "bcc" {
		t.Fatalf("recipient visibility = %+v / %+v", incoming, sent)
	}
	params["profile_id"] = store.GlobalProfile
	if rows := members(); len(rows) != 0 {
		t.Fatalf("roster escaped profile = %+v", rows)
	}
}
