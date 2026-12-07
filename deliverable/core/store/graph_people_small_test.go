package store

import (
	"context"
	"fmt"
	"testing"
)

// Members seen only in a group of more than 50 are strangers to the Graph and the Map; members of
// a 1:1 or a small group are known (people.md "Tiers and directory identities").
func TestGraphKnownPeopleSkipsBigGroupStrangers(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	if err := s.UpsertAccount(ctx, &Account{ID: "whatsapp:1", Kind: "chat", Network: "whatsapp"}); err != nil {
		t.Fatal(err)
	}
	person := func(native string) (int64, int64) {
		t.Helper()
		id, _, err := s.EnsureIdentity(ctx, "whatsapp", native, "")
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
		return id, pid
	}
	friend, friendP := person("4219050001")
	dm, _, _ := s.EnsureConversation(ctx, "!dm", "whatsapp:1", "dm")
	if err := s.AddConversationIdentity(ctx, dm, friend); err != nil {
		t.Fatal(err)
	}
	family, _, _ := s.EnsureConversation(ctx, "!family", "whatsapp:1", "group")
	cousin, cousinP := person("4219050002")
	_ = s.AddConversationIdentity(ctx, family, cousin)
	_ = s.AddConversationIdentity(ctx, family, friend)
	big, _, _ := s.EnsureConversation(ctx, "!big", "whatsapp:1", "group")
	var strangers []int64
	for i := 0; i < 60; i++ {
		id, pid := person(fmt.Sprintf("42190510%02d", i))
		strangers = append(strangers, pid)
		if err := s.AddConversationIdentity(ctx, big, id); err != nil {
			t.Fatal(err)
		}
	}
	_ = s.AddConversationIdentity(ctx, big, friend)
	known, err := s.GraphKnownPeople(ctx, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if !known[friendP] || !known[cousinP] {
		t.Fatalf("small-group people missing: %v", known)
	}
	for _, p := range strangers {
		if known[p] {
			t.Fatalf("big-group stranger %d is known", p)
		}
	}
}
