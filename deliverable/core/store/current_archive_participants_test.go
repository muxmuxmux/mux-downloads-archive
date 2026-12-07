package store

import "testing"

func TestCurrentArchiveParticipantsUpgradeFromV51(t *testing.T) {
	ctx := t.Context()
	db, err := SchemaTemplate(ctx, 51)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	const archive = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	_, err = db.ExecContext(ctx, `
		INSERT INTO most_current_archive(id,profile_id,imported_ts) VALUES (?,?,1);
		INSERT INTO most_current_archive_conversation(archive_id,source_id,network,account_id,provider_id,native_id,kind,title)
			VALUES (?,1,'fixture','fixture','fixture','thread','group','Reading Club');
		INSERT INTO most_current_archive_item(archive_id,source_id,conversation_id,native_id,kind,sender_name,timestamp,summary,outgoing,retained,relation_type,relates_to,attachment,attachment_unavailable)
			VALUES (?,2,1,'item','email','',1,'Fixture message',0,0,'','','',0);
	`, archive, GlobalProfile, archive, archive)
	if err != nil {
		t.Fatal(err)
	}
	library := New(db)
	for range 2 {
		if err = library.Upgrade(ctx); err != nil {
			t.Fatal(err)
		}
	}
	// Exercise the SQL body again even when Upgrade has no pending migrations.
	if _, err = db.ExecContext(ctx, currentArchiveParticipantsSchema); err != nil {
		t.Fatalf("repeat migration SQL: %v", err)
	}
	var version int
	var integrity string
	if err = db.QueryRowContext(ctx, "SELECT version FROM most_version").Scan(&version); err != nil || version != CurrentSchemaVersion() {
		t.Fatalf("version = %d, %v", version, err)
	}
	if err = db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("integrity = %q, %v", integrity, err)
	}
	items, err := library.CurrentArchiveItems(ctx, GlobalProfile, 1, 0, 0, 10)
	if err != nil || len(items.Rows) != 1 || items.Rows[0].Summary != "Fixture message" || len(items.Rows[0].Participants) != 0 {
		t.Fatalf("existing archive history = %+v, %v", items, err)
	}
}
