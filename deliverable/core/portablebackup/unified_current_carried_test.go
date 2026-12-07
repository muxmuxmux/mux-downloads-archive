package portablebackup

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"most/core/store"
)

func TestArchiveTransferFromV4CarriedNamespace(t *testing.T) {
	ctx := t.Context()
	original := strings.Repeat("a", 64)
	source := t.TempDir()
	db, err := openUnified(filepath.Join(source, unifiedDB), false)
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range unifiedSchemaTables(4) {
		if _, err = db.Exec(table.ddl()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = db.Exec(carriedIdentityRefsDDL); err != nil {
		t.Fatal(err)
	}
	fixtures := []string{
		`INSERT INTO identities VALUES('email',1,'different@example.com','Different','',NULL)`,
		`INSERT INTO carried_identities VALUES('email',?,1,'alice@example.com','Alice','',NULL)`,
		`INSERT INTO carried_identity_keys VALUES('email',?,1,'email','alice@example.com')`,
		`INSERT INTO carried_accounts VALUES('telegram',?,'telegram:fixture','chat','fixture')`,
		`INSERT INTO carried_conversations VALUES('telegram',?,1,'telegram:fixture','fixture','fixture-chat','group','Prior history','group',NULL)`,
		`INSERT INTO carried_messages VALUES('telegram',?,1,1,'fixture-message','message',1,0,1000,'Preserved history',0,'','','',0)`,
		`INSERT INTO carried_messages VALUES('telegram',?,2,9,'orphan-message','message',1,0,2000,'Orphan history',0,'','','',0)`,
		`INSERT INTO carried_conversation_members VALUES('telegram',?,1,1)`,
		`INSERT INTO carried_message_participants VALUES('telegram',?,1,1,'from')`,
	}
	for i, query := range fixtures {
		var args []any
		if i > 0 {
			args = append(args, original)
		}
		if _, err = db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	m, err := assembleUnified(ctx, source, nil, UnifiedManifest{Version: 4, CreatedAt: "2026-11-01T00:00:00Z"})
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(source)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	var encoded bytes.Buffer
	if err := writeArchive(ctx, &encoded, root, m, ""); err != nil {
		t.Fatal(err)
	}

	parent := t.TempDir()
	review, err := StageUnified(ctx, &encoded, parent, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	expected := UnifiedInputReceipt{Digest: review.Digest, Bytes: review.Bytes}
	target, err := store.SchemaTemplate(ctx, store.CurrentSchemaVersion())
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	library := store.New(target)
	selection := UnifiedSelection{Categories: []string{"contacts", "history"}}

	// A retained source with a different existing owner must roll back the
	// containing archive's independent rows as well.
	other, err := library.CreateProfile(ctx, "Work", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := library.ApplyCurrentArchive(ctx, other.ID, store.CurrentArchiveImport{ID: original}); err != nil {
		t.Fatal(err)
	}
	err = WithTransferArchive(ctx, parent, review.StageToken, expected, selection,
		func(_ CurrentArchivePreview, archive store.CurrentArchiveImport) error {
			_, err := library.ApplyCurrentArchive(ctx, store.GlobalProfile, archive)
			return err
		})
	if !errors.Is(err, store.ErrCurrentArchiveProfile) {
		t.Fatalf("cross-profile carried source: %v", err)
	}
	var projected int
	if err := target.QueryRow(`SELECT count(*) FROM most_archive_person`).Scan(&projected); err != nil || projected != 0 {
		t.Fatalf("partial commit: %d %v", projected, err)
	}
	if _, err := target.Exec(`DELETE FROM most_current_archive WHERE id=?`, original); err != nil {
		t.Fatal(err)
	}

	for attempt := range 2 {
		err := WithTransferArchive(ctx, parent, review.StageToken, expected, selection,
			func(preview CurrentArchivePreview, archive store.CurrentArchiveImport) error {
				if preview.Contacts != 2 || preview.Items != 1 || preview.Accounts != 1 || preview.Unsupported["carried_history"] != 1 ||
					len(archive.Carried) != 1 || archive.Carried[0].ID != original {
					t.Fatalf("preview did not separate source namespaces and orphan: %+v", preview)
				}
				result, err := library.ApplyCurrentArchive(ctx, store.GlobalProfile, archive)
				if err != nil {
					return err
				}
				want := int64(1 - attempt)
				if result.ContactsAdded != 2*want || result.ItemsAdded != want || result.AccountsAdded != want {
					t.Fatalf("attempt %d: %+v", attempt, result)
				}
				return nil
			})
		if err != nil {
			t.Fatal(err)
		}
	}
	threads, err := library.ListThreads(ctx, store.HubFilter{ProfileID: store.GlobalProfile})
	if err != nil || len(threads) != 1 || threads[0].Title != "Prior history" {
		t.Fatalf("ordinary inbox: %+v, %v", threads, err)
	}
	items, err := library.ChannelTimeline(ctx, threads[0].ConversationID, store.TimelineQuery{ArchiveProfile: store.GlobalProfile})
	if err != nil || len(items) != 1 || items[0].SenderName != "Alice" || items[0].Summary != "Preserved history" {
		t.Fatalf("ordinary timeline: %+v, %v", items, err)
	}
}
