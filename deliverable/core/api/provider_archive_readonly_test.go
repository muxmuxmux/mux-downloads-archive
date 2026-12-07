package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	_ "github.com/mattn/go-sqlite3"
	"most/core/store"
)

func TestArchiveCollectionReadOnlyAPICreatesNoStateOrEvents(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "most.db")+"?_foreign_keys=on")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	st := store.New(db)
	if err = st.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	owner := "instagram:api-preview-fixture"
	if err = st.UpsertAccount(ctx, &store.Account{ID: owner, Network: "instagram", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	before, err := st.ConnectFileExport(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	// A bare Core exercises only the route and Store: no Core startup or connectors.
	c := &Core{Store: st, ctx: ctx}
	events := 0
	c.SetEventHandler(func([]byte) { events++ })
	raw, err := json.Marshal(map[string]any{"account_id": owner, "archive_key": strings.Repeat("a", 64), "manifest_digest": strings.Repeat("b", 64), "part_count": 1, "read_only": true})
	if err != nil {
		t.Fatal(err)
	}
	result, handled, err := c.handleDirectory("directory.archive_collection", raw)
	if err != nil || !handled {
		t.Fatalf("readonly API: %v %v", handled, err)
	}
	row := result.(store.FileArchiveHistory)
	if row.State != "ready" || row.PartCount != 1 || row.CompletedParts != 0 || row.ImportedAt != 0 {
		t.Fatalf("descriptor: %+v", row)
	}
	after, err := st.FileImportStatus(ctx, store.FileImportAccountID(owner))
	if err != nil || after != before {
		t.Fatalf("route changed status: %+v %+v %v", before, after, err)
	}
	rows, err := st.FileArchiveHistory(ctx, owner)
	if err != nil || len(rows) != 0 {
		t.Fatalf("route created history: %+v %v", rows, err)
	}
	var stored int
	if err = db.QueryRowContext(ctx, "SELECT COUNT(*) FROM most_source_state WHERE account_id=? AND key GLOB 'file_import/provider_archive/*'", store.FileImportAccountID(owner)).Scan(&stored); err != nil || stored != 0 {
		t.Fatalf("route persisted placeholder: %d %v", stored, err)
	}
	if events != 0 {
		t.Fatalf("readonly lookup published %d events", events)
	}
}
