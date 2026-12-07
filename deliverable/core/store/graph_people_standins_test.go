package store

import (
	"context"
	"testing"
)

// The call log's "Private number" and SMS sender IDs are threads, not people: never on the Graph
// or the Map.
func TestGraphKnownPeopleSkipsStandIns(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	person := func(network, account, native string) int64 {
		t.Helper()
		if err := s.UpsertAccount(ctx, &Account{ID: account, Kind: "chat", Network: network}); err != nil {
			t.Fatal(err)
		}
		id, _, err := s.EnsureIdentity(ctx, network, native, "")
		if err != nil {
			t.Fatal(err)
		}
		res, err := s.DB.ExecContext(ctx, `INSERT INTO most_person (display_name) VALUES ('')`)
		if err != nil {
			t.Fatal(err)
		}
		pid, _ := res.LastInsertId()
		if _, err = s.DB.ExecContext(ctx, `INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto')`, pid, id); err != nil {
			t.Fatal(err)
		}
		conv, _, err := s.EnsureConversation(ctx, "!"+network+native, account, "dm")
		if err != nil {
			t.Fatal(err)
		}
		if err = s.AddConversationIdentity(ctx, conv, id); err != nil {
			t.Fatal(err)
		}
		return pid
	}
	private := person("androidcalllog", "androidcalllog:device", "private")
	bank := person("androidsms", "androidsms:device", "sender:MYBANK")
	caller := person("androidcalllog", "androidcalllog:device", "+16135550199")
	known, err := s.GraphKnownPeople(ctx, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if known[private] || known[bank] || !known[caller] {
		t.Fatalf("known %v (private %d, sender %d, caller %d)", known, private, bank, caller)
	}
}
