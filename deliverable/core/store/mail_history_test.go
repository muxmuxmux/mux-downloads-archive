package store

import (
	"context"
	"testing"
)

// v59 adds the email history tables to a v58 store with its data, and repeating its body changes
// nothing.
func TestMailHistoryUpgradeFromV58(t *testing.T) {
	ctx := context.Background()
	db := openMigrationDB(t)
	s := New(db)
	if err := s.upgradeTo(ctx, 58); err != nil {
		t.Fatal(err)
	}
	id, _, err := s.EnsureIdentity(ctx, "gmail", "alice@example.com", "")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = s.Upgrade(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err = db.ExecContext(ctx, mailHistorySchema); err != nil {
			t.Fatalf("repeat v59 body: %v", err)
		}
	}
	for _, table := range []string{"most_mail_correspondent", "most_mail_pair", "most_mail_seen"} {
		var n int
		if err = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table).Scan(&n); err != nil || n != 0 {
			t.Fatalf("%s after upgrade: %d rows, %v", table, n, err)
		}
	}
	var integrity string
	if err = db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("integrity check = %q, %v", integrity, err)
	}
	var v int
	if err = db.QueryRowContext(ctx, `SELECT version FROM most_version`).Scan(&v); err != nil || v != CurrentSchemaVersion() {
		t.Fatalf("version %d, %v", v, err)
	}
	var native, network string
	if err = db.QueryRowContext(ctx, `SELECT native_id, network FROM most_identity WHERE id = ?`, id).Scan(&native, &network); err != nil ||
		native != "alice@example.com" || network != "gmail" {
		t.Fatalf("prior identity %q %q, %v", native, network, err)
	}
}

func mailIdentity(t *testing.T, s *Store, addr string) int64 {
	t.Helper()
	id, _, err := s.EnsureIdentity(context.Background(), "gmail", addr, "")
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// Each message counts once by its Message-ID; received and sent mail count for the correspondent,
// co-recipients become pairs, and bulk mail counts for no one.
func TestRecordMailHistory(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	alice, bob, carol := mailIdentity(t, s, "alice@example.com"), mailIdentity(t, s, "bob@example.com"), mailIdentity(t, s, "carol@example.com")
	news := mailIdentity(t, s, "news@example.com")
	const acct = "gmail:me@example.com"
	page := []MailHeader{
		{Key: "<m1@example.com>", TS: 1000, Sender: alice, Others: []int64{alice, bob}},
		{Key: "<m2@example.com>", TS: 2000, FromMe: true, Recipients: []int64{alice, bob}, Others: []int64{bob, alice}},
		{Key: "<m3@example.com>", TS: 3000, Sender: news, Others: []int64{news, carol}, Skip: true},
	}
	n, err := s.RecordMailHistory(ctx, acct, page)
	if err != nil || n != 3 {
		t.Fatalf("first page counted %d, %v", n, err)
	}
	// The same messages again, from another folder or after normal sync, count for nothing.
	if n, err = s.RecordMailHistory(ctx, acct, append(page[:1:1], MailHeader{Key: "M2@example.com", TS: 2000, FromMe: true, Recipients: []int64{alice}})); err != nil || n != 0 {
		t.Fatalf("repeat counted %d, %v", n, err)
	}
	cs, err := s.MailCorrespondents(ctx, acct)
	if err != nil {
		t.Fatal(err)
	}
	got := map[int64]MailCorrespondent{}
	for _, c := range cs {
		got[c.IdentityID] = c
	}
	if len(got) != 2 {
		t.Fatalf("correspondents %+v", cs)
	}
	if a := got[alice]; a.Received != 1 || a.Sent != 1 || a.FirstTS != 1000 || a.LastTS != 2000 {
		t.Fatalf("alice %+v", a)
	}
	if b := got[bob]; b.Received != 0 || b.Sent != 1 {
		t.Fatalf("bob %+v", b)
	}
	if pairs, _ := s.MailPairCount(ctx, acct, bob, alice); pairs != 2 {
		t.Fatalf("alice and bob together %d", pairs)
	}
	if pairs, _ := s.MailPairCount(ctx, acct, news, carol); pairs != 0 {
		t.Fatalf("bulk pair counted %d", pairs)
	}
	var origin, relation string
	if err = s.DB.QueryRowContext(ctx, `SELECT origin, relation FROM most_identity_source WHERE identity_id = ? AND account_id = ?`, bob, acct).
		Scan(&origin, &relation); err != nil || origin != OriginEmail || relation != "correspondent" {
		t.Fatalf("bob provenance %q %q, %v", origin, relation, err)
	}
	var sources int
	_ = s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_identity_source WHERE identity_id IN (?, ?)`, news, carol).Scan(&sources)
	if sources != 0 {
		t.Fatalf("bulk sender or co-recipient got provenance: %d", sources)
	}
	if err = s.DeleteAccountData(ctx, acct); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"most_mail_correspondent", "most_mail_pair", "most_mail_seen"} {
		var rows int
		if err = s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table).Scan(&rows); err != nil || rows != 0 {
			t.Fatalf("%s after removing the account: %d, %v", table, rows, err)
		}
	}
}

// A correspondent the history pass counted is known to the Graph; a co-recipient only is not.
func TestGraphKnownPeopleMailHistory(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	person := func(id int64) int64 {
		t.Helper()
		res, err := s.DB.ExecContext(ctx, `INSERT INTO most_person (display_name, tier) VALUES ('', 'directory')`)
		if err != nil {
			t.Fatal(err)
		}
		pid, _ := res.LastInsertId()
		if _, err = s.DB.ExecContext(ctx, `INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto')`, pid, id); err != nil {
			t.Fatal(err)
		}
		return pid
	}
	alice, bob := mailIdentity(t, s, "alice@example.com"), mailIdentity(t, s, "bob@example.com")
	aliceP, bobP := person(alice), person(bob)
	if _, err := s.RecordMailHistory(ctx, "gmail:me@example.com", []MailHeader{
		{Key: "m1@example.com", TS: 1000, Sender: alice, Others: []int64{alice, bob}},
	}); err != nil {
		t.Fatal(err)
	}
	known, err := s.GraphKnownPeople(ctx, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if !known[aliceP] || known[bobP] {
		t.Fatalf("known %v (alice %d, bob %d)", known, aliceP, bobP)
	}
}
