package store

import (
	"context"
	"database/sql"
	"encoding/base64"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUpgradePreservesOnlyExactWhatsAppStatusFeed(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "most.db")+"?_foreign_keys=on")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`CREATE TABLE most_version (version INTEGER NOT NULL); INSERT INTO most_version VALUES (34)`); err != nil {
		t.Fatal(err)
	}
	fill := strings.NewReplacer("{{FTS}}", ftsFour, "{{IDFTS}}", idFTSFour)
	for i, q := range upgrades[:34] {
		if _, err = db.Exec(fill.Replace(q)); err != nil {
			t.Fatalf("seed v%d: %v", i+1, err)
		}
	}
	s := New(db)
	encode := base64.RawURLEncoding.EncodeToString
	canonical := "!whatsapp." + encode([]byte("status@broadcast")) + "." + encode([]byte("alice")) + ":most.local"
	similar := "!whatsapp." + encode([]byte("former-status@broadcast")) + "." + encode([]byte("alice")) + ":most.local"
	const account = "whatsapp:alice"
	if err = s.UpsertAccount(ctx, &Account{ID: account, Network: "whatsapp", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	for _, room := range []string{canonical, similar} {
		convID, _, err := s.EnsureConversation(ctx, room, account, "group")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = s.InsertItem(ctx, &Item{AccountID: account, ConversationID: convID, Kind: "message",
			NativeID: "$" + room, Summary: "Fictional sunset", TS: 300}, true); err != nil {
			t.Fatal(err)
		}
	}
	if err = s.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	status, err := s.ItemByNativeID(ctx, "$"+canonical)
	ordinary, normalErr := s.ItemByNativeID(ctx, "$"+similar)
	if err != nil || normalErr != nil || status.Kind != KindStory || ordinary.Kind != "message" {
		t.Fatalf("wrong item reclassification: %v %v", err, normalErr)
	}
	if conv, err := s.GetConversation(ctx, status.ConversationID); err != nil || conv.Kind != KindStoryFeed ||
		conv.ThreadKind != KindStoryFeed || conv.UnreadCount != 0 || conv.LastActivityTS != 0 {
		t.Fatalf("wrong status conversation state: %v", err)
	}
	hits, err := s.SearchItems(ctx, ItemSearch{Query: "sunset", Best: 10, Newest: 10})
	if err != nil || len(hits) != 1 || hits[0].ItemID != ordinary.ID {
		t.Fatalf("a chat was hidden or the status was still searchable: %v", err)
	}
}

func TestProfileAboutMatchesKnownIdentityAndReceivingAccount(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "most.db")+"?_foreign_keys=on")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := New(db)
	if err = s.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	for _, account := range []string{"whatsapp:alice", "whatsapp:bob"} {
		if err = s.UpsertAccount(ctx, &Account{ID: account, Network: "whatsapp", Kind: "chat"}); err != nil {
			t.Fatal(err)
		}
	}
	identity, _, err := s.EnsureIdentity(ctx, "whatsapp", "carol", "")
	if err != nil {
		t.Fatal(err)
	}
	person, err := s.DB.ExecContext(ctx, `INSERT INTO most_person (display_name, tier) VALUES ('Carol', 'engaged')`)
	if err != nil {
		t.Fatal(err)
	}
	personID, err := person.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.DB.ExecContext(ctx, `INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto')`, personID, identity); err != nil {
		t.Fatal(err)
	}
	conv, _, err := s.EnsureConversation(ctx, "dm-fixture", "whatsapp:alice", "dm")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.AddConversationIdentity(ctx, conv, identity); err != nil {
		t.Fatal(err)
	}
	record := func(account, remote, body string, ts int64, want bool) {
		t.Helper()
		if changed, err := s.RecordProfileAbout(ctx, account, "whatsapp", []string{remote}, body, ts, 0); err != nil || changed != want {
			t.Fatalf("profile update changed=%v, error=%v", changed, err)
		}
	}
	read := func(at int64, want string, remaining int64) {
		t.Helper()
		if actual, err := s.ProfileAbout(ctx, 0, conv, at); err != nil || actual.Text != want || actual.RemainingMS != remaining {
			t.Fatalf("profile status did not match its receiving account: %v", err)
		}
	}
	record("whatsapp:alice", "not-known", "Unverified", 200, false)
	record("whatsapp:bob", "carol", "Shared with the other account", 300, true)
	read(331, "", 0)
	record("whatsapp:alice", "carol", "Out riding", 310, true)
	read(311, "Out riding", whatsappAboutFreshness.Milliseconds()-1)
	if about, err := s.ProfileAboutInAccounts(ctx, 0, conv, 311, map[string]bool{"whatsapp:bob": true}); err != nil || about.Text != "" {
		t.Fatalf("profile outside the direct channel got About: %v", err)
	}
	if about, err := s.ProfileAboutInAccounts(ctx, 0, conv, 311, map[string]bool{"whatsapp:alice": true}); err != nil || about.Text != "Out riding" {
		t.Fatalf("active receiving account lost About: %v", err)
	}
	expiry := int64(310) + whatsappAboutFreshness.Milliseconds()
	read(expiry-1, "Out riding", 1)
	read(expiry, "", 0)
	record("whatsapp:alice", "carol", "", 330, true)
	record("whatsapp:alice", "carol", "Old", 320, false)
	read(331, "", 0)
	if about, err := s.ProfileAbout(ctx, personID, 0, 331); err != nil || about.Text != "" {
		t.Fatalf("canonical person recovered older About after a clear: %v", err)
	}
	if about, err := s.ProfileAboutInAccounts(ctx, personID, 0, 331, map[string]bool{"whatsapp:bob": true}); err != nil || about.Text != "Shared with the other account" {
		t.Fatalf("canonical profile did not use its exact receiving account: %v", err)
	}
}

func TestMatrixStatusStaysInExactDirectAccountAndFollowsWhatsAppAbout(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "most.db")+"?_foreign_keys=on")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := New(db)
	if err = s.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	const first, second, wa, line = "matrix:fixture-a", "matrix:fixture-b", "whatsapp:fixture-a", "line:fixture-a"
	for _, account := range []Account{{ID: first, Network: "matrix", Kind: "chat"}, {ID: second, Network: "matrix", Kind: "chat"}, {ID: wa, Network: "whatsapp", Kind: "chat"}, {ID: line, Network: "line", Kind: "chat"}} {
		if err := s.UpsertAccount(ctx, &account); err != nil {
			t.Fatal(err)
		}
	}
	const peer = "@carol:example.test"
	matrixIdentity, _, err := s.EnsureIdentity(ctx, "matrix", peer, "")
	if err != nil {
		t.Fatal(err)
	}
	waIdentity, _, err := s.EnsureIdentity(ctx, "whatsapp", "fixture-carol", "")
	if err != nil {
		t.Fatal(err)
	}
	person, err := s.DB.ExecContext(ctx, `INSERT INTO most_person (display_name, tier) VALUES ('Carol', 'engaged')`)
	if err != nil {
		t.Fatal(err)
	}
	personID, err := person.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	lineIdentity, _, err := s.EnsureIdentity(ctx, "line", "u-fixture-carol", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, identity := range []int64{matrixIdentity, waIdentity, lineIdentity} {
		if _, err := s.DB.ExecContext(ctx, `INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto')`, personID, identity); err != nil {
			t.Fatal(err)
		}
	}
	room := func(native, account, kind string) int64 {
		t.Helper()
		conv, _, err := s.EnsureConversation(ctx, native, account, kind)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.AddConversationIdentity(ctx, conv, matrixIdentity); err != nil {
			t.Fatal(err)
		}
		return conv
	}
	direct := room("dm-one", first, "dm")
	room("group-two", second, "group")
	record := func(account, body string, ts int64, want bool) {
		t.Helper()
		changed, err := s.RecordProfileAbout(ctx, account, "matrix", []string{peer}, body, ts, 0)
		if err != nil || changed != want {
			t.Fatalf("incorrect Matrix status change %v, %v", changed, err)
		}
	}
	read := func(person, chat int64, accounts map[string]bool, want string) {
		t.Helper()
		value, err := s.ProfileAboutInAccounts(ctx, person, chat, 1_000, accounts)
		if err != nil || value.Text != want {
			t.Fatalf("read got %q, %v, want %q", value.Text, err, want)
		}
	}
	record(second, "Group-only status", 100, false)
	record(first, "", 101, false)
	record(first, "On the train", 102, true)
	record(first, "On the train", 103, false)
	read(0, direct, map[string]bool{second: true}, "")
	read(0, direct, map[string]bool{first: true}, "On the train")
	read(personID, 0, map[string]bool{second: true}, "")
	read(personID, 0, map[string]bool{first: true}, "On the train")
	if ok, err := s.RecordProfileAbout(ctx, wa, "whatsapp", []string{"fixture-carol"}, "Out with friends", 99, 0); err != nil || !ok {
		t.Fatal("failed to seed WhatsApp About", err)
	}
	read(personID, 0, nil, "Out with friends")
	read(personID, 0, map[string]bool{first: true}, "On the train")
	if ok, err := s.RecordProfileAbout(ctx, wa, "whatsapp", []string{"fixture-carol"}, "", 104, 0); err != nil || !ok {
		t.Fatal("failed to clear WhatsApp About", err)
	}
	read(personID, 0, nil, "On the train")
	record(first, "", 105, true)
	record(first, "Old update", 104, false)
	if ok, err := s.RecordProfileAbout(ctx, line, "line", []string{"u-fixture-carol"}, "At the library", 106, 0); err != nil || !ok {
		t.Fatal("failed to save LINE status", err)
	}
	read(personID, 0, nil, "At the library")
	read(personID, 0, map[string]bool{first: true}, "")
	if ok, err := s.RecordProfileAbout(ctx, line, "line", []string{"u-fixture-carol"}, "", 107, 0); err != nil || !ok {
		t.Fatal("failed to clear LINE status", err)
	}
	read(personID, 0, nil, "")
	record(first, "Cycling", 106, true)
	if err := s.RemoveConversationIdentity(ctx, direct, matrixIdentity); err != nil {
		t.Fatal(err)
	}
	read(personID, 0, nil, "")
}

func TestEmailOutOfOfficeLeadsPersonAboutUntilExpiry(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "most.db")+"?_foreign_keys=on")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := New(db)
	if err = s.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	const gmail, outlook, wa = "gmail:me@example.com", "outlook:me@example.org", "whatsapp:fixture"
	for _, account := range []Account{{ID: gmail, Network: "gmail", Kind: "email"}, {ID: outlook, Network: "outlook", Kind: "email"}, {ID: wa, Network: "whatsapp", Kind: "chat"}} {
		if err := s.UpsertAccount(ctx, &account); err != nil {
			t.Fatal(err)
		}
	}
	person, err := s.DB.ExecContext(ctx, `INSERT INTO most_person (display_name, tier) VALUES ('Alice', 'engaged')`)
	if err != nil {
		t.Fatal(err)
	}
	personID, _ := person.LastInsertId()
	for _, identity := range []struct{ network, native string }{{"gmail", "alice@example.com"}, {"outlook", "alice@example.net"}, {"whatsapp", "fixture-alice"}} {
		id, _, err := s.EnsureIdentity(ctx, identity.network, identity.native, "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = s.DB.ExecContext(ctx, `INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto')`, personID, id); err != nil {
			t.Fatal(err)
		}
	}
	record := func(account, network, native, body string, ts, expires int64) {
		t.Helper()
		if changed, err := s.RecordProfileAbout(ctx, account, network, []string{native}, body, ts, expires); err != nil || !changed {
			t.Fatalf("status not recorded: %v %v", changed, err)
		}
	}
	read := func(at int64, want string, remaining int64) {
		t.Helper()
		if about, err := s.ProfileAbout(ctx, personID, 0, at); err != nil || about.Text != want || about.RemainingMS != remaining {
			t.Fatalf("about at %d = %+v, want %q remaining %d: %v", at, about, want, remaining, err)
		}
	}
	record(wa, "whatsapp", "fixture-alice", "Climbing", 1000, 0)
	record(outlook, "outlook", "alice@example.net", "Out of office until Dec 12", 900, 5000)
	read(1001, "Out of office until Dec 12 · Climbing", 3999)
	// A newer status on the other address that has already lapsed does not hide the current one.
	record(gmail, "gmail", "alice@example.com", "Out of office", 950, 1001)
	read(1001, "Out of office until Dec 12 · Climbing", 3999)
	read(5000, "Climbing", 1000+whatsappAboutFreshness.Milliseconds()-5000)
	fields, err := s.ContactProviderFields(ctx, personID, nil, true, time.UnixMilli(1001))
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, f := range fields {
		kinds = append(kinds, f.Network+"="+f.Kind+":"+f.Value)
	}
	if strings.Join(kinds, "|") != "outlook=profile.status:Out of office until Dec 12|whatsapp=profile.bio:Climbing" {
		t.Fatalf("contact details labelled the out-of-office status wrongly: %v", kinds)
	}
	if about, err := s.ProfileAboutInAccounts(ctx, personID, 0, 1001, map[string]bool{gmail: true}); err != nil || about.Text != "" {
		t.Fatalf("an out-of-office status leaked outside its profile's accounts: %+v %v", about, err)
	}
}
