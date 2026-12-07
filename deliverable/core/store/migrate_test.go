package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

// TestUpgradeFromV1 builds a database with the v1 schema that phones in use already have (with
// people, keys, a pinned chat and items), then upgrades it in place.
func TestUpgradeFromV1(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "most.db")+"?_foreign_keys=on&_txlock=immediate&_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	v1 := strings.Replace(upgrades[0], "{{FTS}}", ftsFour, 1)
	for _, q := range []string{
		`CREATE TABLE most_version (version INTEGER NOT NULL)`,
		`INSERT INTO most_version (version) VALUES (1)`,
		v1,
		`INSERT INTO most_account (id, kind, network, bridge_id, login_id, created_ts, updated_ts) VALUES ('whatsapp:1613', 'chat', 'whatsapp', 'whatsapp', '1613', 1, 1)`,
		`INSERT INTO most_identity (id, network, native_id, display_name) VALUES (1, 'whatsapp', '16135550123', 'Nadja')`,
		`INSERT INTO most_identity_key (identity_id, type, value) VALUES (1, 'phone', '+16135550123')`,
		`INSERT INTO most_person (id, display_name) VALUES (7, 'Nadja')`,
		`INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (7, 1, 'auto')`,
		`INSERT INTO most_conversation (id, account_id, native_id, kind, last_activity_ts, pinned, thread_kind, thread_person_id) VALUES (3, 'whatsapp:1613', '!dm', 'dm', 100, 1, 'person', 7)`,
		`INSERT INTO most_conversation_identity (conversation_id, identity_id) VALUES (3, 1)`,
		`INSERT INTO most_item (id, account_id, conversation_id, kind, native_id, ts, summary) VALUES (1, 'whatsapp:1613', 3, 'message', '$1', 100, 'hello')`,
	} {
		if _, err = db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	s := New(db)
	if err = s.Upgrade(ctx); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	var v int
	if err = db.QueryRow(`SELECT version FROM most_version`).Scan(&v); err != nil || v != schemaVersion {
		t.Fatalf("version %d, %v", v, err)
	}
	var self, include int
	if err = db.QueryRow(`SELECT is_self, include_groups FROM most_person WHERE id = 7`).Scan(&self, &include); err != nil || self != 0 || include != 1 {
		t.Fatalf("person columns: %d %d %v", self, include, err)
	}
	// Existing data is intact and the new tables work.
	conv, err := s.GetConversation(ctx, 3)
	if err != nil || conv == nil || conv.Preview != "hello" || !conv.Pinned {
		t.Fatalf("conversation: %+v %v", conv, err)
	}
	seeded, err := s.SeedPinsFromNetworks(ctx)
	if err != nil || !seeded {
		t.Fatalf("seed pins: %v %v", seeded, err)
	}
	pins, err := s.PinnedThreads(ctx)
	if err != nil || len(pins) != 1 {
		t.Fatalf("pins: %v %v", pins, err)
	}
	if _, ok := pins[PersonThreadID(7)]; !ok {
		t.Fatalf("the network-pinned DM should pin its person thread: %v", pins)
	}
	if again, _ := s.SeedPinsFromNetworks(ctx); again {
		t.Error("pins are seeded only once")
	}
	threads, err := s.ListThreads(ctx, HubFilter{})
	if err != nil || len(threads) != 1 || !threads[0].Pinned || threads[0].Title != "Nadja" {
		t.Fatalf("threads: %+v %v", threads, err)
	}
	if hits, err := s.Search(ctx, "hello", 5); err != nil || len(hits) != 1 {
		t.Fatalf("search after upgrade: %v %v", hits, err)
	}
	// v9: the chat participant is known from its account's chat, and the identity index has it.
	srcs, err := s.IdentitySources(ctx, []int64{1})
	if err != nil || len(srcs[1]) != 1 || srcs[1][0].Origin != OriginChat || srcs[1][0].AccountID != "whatsapp:1613" {
		t.Fatalf("backfilled provenance: %+v %v", srcs[1], err)
	}
	if ids, err := s.SearchIdentityIDs(ctx, "nad", 5); err != nil || len(ids) != 1 || ids[0] != 1 {
		t.Fatalf("identity index after upgrade: %v %v", ids, err)
	}
	if err = s.Upgrade(ctx); err != nil {
		t.Fatalf("second upgrade: %v", err)
	}
}

func TestUpgradeFromV39PreservesCalendarNoticeOwnership(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "most.db")+"?_foreign_keys=on")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE most_version (version INTEGER NOT NULL); INSERT INTO most_version VALUES (39)`); err != nil {
		t.Fatal(err)
	}
	fill := strings.NewReplacer("{{FTS}}", ftsFour, "{{IDFTS}}", idFTSFour)
	for i, migration := range upgrades[:39] {
		if _, err := db.Exec(fill.Replace(migration)); err != nil {
			t.Fatalf("fixture upgrade v%d: %v", i+1, err)
		}
	}
	s := New(db)
	proof := CalendarNotice{EventKey: "fixture", ProfileID: EverythingProfile, Proof: "{}", RecordedTS: 42}
	if err := s.RecordCalendarNoticeSave(ctx, proof); err != nil {
		t.Fatal(err)
	}
	if err := s.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := s.CalendarNoticeByKey(ctx, proof.EventKey); err != nil || got == nil || *got != proof {
		t.Fatalf("v40 changed v39 proof: %+v, %v", got, err)
	}
	if _, err := s.PersonMultiSendByID(ctx, 1); err != nil {
		t.Fatalf("v40 did not create multi-send ownership: %v", err)
	}
}
