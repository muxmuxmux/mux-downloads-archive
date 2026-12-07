package api

import (
	"archive/zip"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/localmx"
	"most/core/store"
)

func TestLinkedInArchiveUsesExactConversationEvidence(t *testing.T) {
	t.Setenv("HOME", os.Getenv("HOME"))
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	c, err := New(Config{DataDir: t.TempDir(), LogLevel: "warn", Networks: []string{"whatsapp"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Shutdown)
	const owner = "linkedin:ACoAAexample-owner"
	a := &store.Account{ID: owner, Network: "linkedin", LoginID: "ACoAAexample-owner", Kind: "chat"}
	if err = c.Store.UpsertAccount(c.ctx, a); err != nil {
		t.Fatal(err)
	}
	peer, _, err := c.Store.EnsureIdentity(c.ctx, "linkedin", "ACoAAexample-peer", "")
	if err != nil {
		t.Fatal(err)
	}
	unrelated, _, err := c.Store.EnsureIdentity(c.ctx, "linkedin", "ACoAAunrelated-peer", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{peer, unrelated} {
		if err := c.Store.SetIdentityName(c.ctx, id, "Alice Example"); err != nil {
			t.Fatal(err)
		}
	}
	room := localmx.RoomIDFor("linkedin", networkid.PortalKey{
		ID:       "urn:li:msg_conversation:(urn:li:fsd_profile:ACoAAexample-owner,2-YWJjZA==)",
		Receiver: networkid.UserLoginID(a.LoginID),
	})
	conv, _, err := c.Store.EnsureConversation(c.ctx, string(room), owner, "dm")
	if err != nil {
		t.Fatal(err)
	}
	if err = c.Store.AddConversationIdentity(c.ctx, conv, peer); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Store.InsertItem(c.ctx, &store.Item{
		AccountID: owner, ConversationID: conv, NativeID: "$synthetic_linkedin",
		Kind: "message", TS: 1704067200456, SenderIdentityID: &peer,
	}, false); err != nil {
		t.Fatal(err)
	}

	path := linkedInTestZip(t, map[string]string{
		"Connections.csv": "First Name,Last Name,URL,Connected On\nAlice,Example,https://www.linkedin.com/in/alice-example,01 Jan 2024\n",
		"messages.csv": "CONVERSATION ID,FROM,SENDER PROFILE URL,TO,RECIPIENT PROFILE URLS,DATE,CONTENT,IS MESSAGE DRAFT\n" +
			"2-YWJjZA==,Alice Example,https://ca.linkedin.com/in/Alice-Example/,Bob Example,https://www.linkedin.com/in/bob-example,2024-01-01 00:00:00 UTC,Hi Bob,false\n" +
			"2-YWJjZA==,Alice Example,https://ca.linkedin.com/in/Alice-Example/,Bob Example,https://www.linkedin.com/in/bob-example,2024-01-01 00:00:00 UTC,Draft,true\n",
		"Invitations.csv": "From,To,Sent At,Message,Direction\nAlice Example,Bob Example,\"1/2/24, 4:40 PM\",Hello,INCOMING\n",
	})
	params := map[string]any{"account_id": owner, "path": path}
	status := func(method string, params map[string]any) store.FileImportStatus {
		t.Helper()
		var s store.FileImportStatus
		if err := json.Unmarshal(call(t, c, method, params), &s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	if got := status("directory.import", params); got.People != 1 || got.Messages != 1 || got.Invitations != 1 {
		t.Fatalf("import status = %+v", got)
	}
	if _, err = c.people.Recompute(c.ctx); err != nil {
		t.Fatal(err)
	}
	var identities, linked int
	if err = c.Store.DB.QueryRow(`
		SELECT COUNT(*), COALESCE(SUM(pi.person_id=(SELECT person_id FROM most_person_identity WHERE identity_id=?)),0)
		FROM most_identity i JOIN most_person_identity pi ON pi.identity_id=i.id
		WHERE i.network='linkedin' AND i.native_id LIKE 'owner/%'`, peer).Scan(&identities, &linked); err != nil ||
		identities != 1 || linked != 1 {
		t.Fatalf("archive rows=%d exact linked=%d: %v", identities, linked, err)
	}
	var unrelatedJoined bool
	if err = c.Store.DB.QueryRow(`SELECT EXISTS (
		SELECT 1 FROM most_person_identity x JOIN most_person_identity y ON x.person_id=y.person_id
		WHERE x.identity_id=? AND y.identity_id=?)`, peer, unrelated).Scan(&unrelatedJoined); err != nil || unrelatedJoined {
		t.Fatalf("same-name identity wrongly joined: %v %v", unrelatedJoined, err)
	}

	partial := linkedInTestZip(t, map[string]string{
		"Invitations.csv": "From,To,Sent At,Message,Direction\n",
	})
	if got := status("directory.import", map[string]any{"account_id": owner, "path": partial}); got.People != 1 || got.Messages != 1 || got.Invitations != 0 {
		t.Fatalf("partial archive cleared another section: %+v", got)
	}
	list := func() []store.LinkedInArchiveEntry {
		t.Helper()
		var rows []store.LinkedInArchiveEntry
		if err := json.Unmarshal(call(t, c, "directory.linkedin_archive", map[string]any{"account_id": owner, "kind": "message"}), &rows); err != nil {
			t.Fatal(err)
		}
		return rows
	}
	if rows := list(); len(rows) != 1 || rows[0].Text != "Hi Bob" {
		t.Fatalf("archive message missing: %+v", rows)
	}
	linkedChat, err := c.linkedInChatArchive(c.ctx, conv)
	if err != nil || linkedChat == nil || linkedChat.AccountID != owner ||
		linkedChat.Conversation != "2-YWJjZA==" || linkedChat.Messages != 1 {
		t.Fatalf("live chat history = %+v, %v", linkedChat, err)
	}
	status("directory.remove_import", map[string]any{"account_id": owner})
	if rows := list(); len(rows) != 0 {
		t.Fatalf("forget left archive messages: %v", rows)
	}
	if live, err := c.Store.GetIdentity(c.ctx, peer); err != nil || live == nil {
		t.Fatalf("forget removed a live identity: %v", err)
	}
}

func linkedInTestZip(t *testing.T, files map[string]string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "export.zip")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	w := zip.NewWriter(f)
	for name, body := range files {
		entry, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = entry.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}
