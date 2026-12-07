package store

import (
	"context"
	"testing"
)

func rosterStore(t *testing.T) (*Store, context.Context) {
	t.Helper()
	return openTest(t), context.Background()
}

// A roster read records groups, names and members; a later complete read marks who left, a full
// read marks groups the account left, and the history keeps every name.
func TestApplyRosterHistory(t *testing.T) {
	st, ctx := rosterStore(t)
	ids := map[string]int64{}
	for _, n := range []string{"421905000101", "421905000102", "421905000103"} {
		id, _, err := st.EnsureIdentity(ctx, "whatsapp", n, "")
		if err != nil {
			t.Fatal(err)
		}
		ids[n] = id
	}
	a, b, c := ids["421905000101"], ids["421905000102"], ids["421905000103"]
	read := func(now int64, full bool, groups ...RosterGroup) {
		t.Helper()
		if err := st.ApplyRoster(ctx, RosterRead{AccountID: "whatsapp:1", Groups: groups, Full: full, Now: now}); err != nil {
			t.Fatal(err)
		}
	}
	read(1000, true, RosterGroup{NativeID: "g1@g.us", Title: "Climbing", Size: 3, Complete: true, Members: []int64{a, b, c}},
		RosterGroup{NativeID: "g2@g.us", Title: "Choir", Size: 2, Complete: true, Members: []int64{a, b}})
	read(2000, true, RosterGroup{NativeID: "g1@g.us", Title: "Climbing club", Size: 2, Complete: true, Members: []int64{a, b}})
	ms, err := st.RosterMemberships(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 1 || ms[0].Left != 2000 || ms[0].FirstSeen != 1000 {
		t.Fatalf("left member %+v", ms)
	}
	ms, _ = st.RosterMemberships(ctx, a)
	if len(ms) != 2 {
		t.Fatalf("memberships %+v", ms)
	}
	for _, m := range ms {
		switch m.NativeID {
		case "g1@g.us":
			if m.Left != 0 || m.Title != "Climbing club" || m.LastSeen != 2000 {
				t.Fatalf("current group %+v", m)
			}
		case "g2@g.us":
			if m.Left != 2000 {
				t.Fatalf("left group %+v", m)
			}
		}
	}
	var titles int
	if err = st.DB.QueryRow(`SELECT COUNT(*) FROM most_roster_title`).Scan(&titles); err != nil || titles != 3 {
		t.Fatalf("titles %d %v", titles, err)
	}
	// Seen again: back in the group.
	read(3000, false, RosterGroup{NativeID: "g2@g.us", Title: "Choir", Size: 2, Complete: true, Members: []int64{a, b}})
	ms, _ = st.RosterMemberships(ctx, b)
	for _, m := range ms {
		if m.Left != 0 {
			t.Fatalf("rejoined group still left %+v", m)
		}
	}
}

// v58 adds the roster tables to a v57 store with its data, and repeating its body changes nothing.
func TestRosterUpgradeFromV57(t *testing.T) {
	ctx := context.Background()
	db := openMigrationDB(t)
	s := New(db)
	if err := s.upgradeTo(ctx, 57); err != nil {
		t.Fatal(err)
	}
	id, _, err := s.EnsureIdentity(ctx, "whatsapp", "421905000101", "")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = s.upgradeTo(ctx, 58); err != nil {
			t.Fatal(err)
		}
		if _, err = db.ExecContext(ctx, rosterSchema); err != nil {
			t.Fatalf("repeat v58 body: %v", err)
		}
	}
	for _, table := range []string{"most_roster_group", "most_roster_member", "most_roster_title"} {
		var n int
		if err = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table).Scan(&n); err != nil || n != 0 {
			t.Fatalf("%s after upgrade: %d rows, %v", table, n, err)
		}
	}
	var integrity string
	if err = db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("integrity check = %q, %v", integrity, err)
	}
	if err = s.ApplyRoster(ctx, RosterRead{AccountID: "whatsapp:1", Now: 1, Groups: []RosterGroup{{NativeID: "g@g.us", Members: []int64{id}}}}); err != nil {
		t.Fatal(err)
	}
	var v, identities int
	if err = db.QueryRowContext(ctx, `SELECT version FROM most_version`).Scan(&v); err != nil || v != 58 {
		t.Fatalf("version %d, %v", v, err)
	}
	if err = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_identity`).Scan(&identities); err != nil || identities != 1 {
		t.Fatalf("identities %d, %v", identities, err)
	}
}

// Members of a roster group of at most 50 people are known to the Graph through their roster source;
// members of a bigger roster group are not.
func TestGraphKnownPeopleRosterGroups(t *testing.T) {
	s, ctx := rosterStore(t)
	member := func(native string) (int64, int64) {
		t.Helper()
		id, _, err := s.EnsureIdentity(ctx, "whatsapp", native, "")
		if err != nil {
			t.Fatal(err)
		}
		if err = s.AddIdentitySource(ctx, id, "whatsapp:1", OriginRoster, "member", 0); err != nil {
			t.Fatal(err)
		}
		res, err := s.DB.ExecContext(ctx, `INSERT INTO most_person (display_name, tier) VALUES ('', 'directory')`)
		if err != nil {
			t.Fatal(err)
		}
		pid, _ := res.LastInsertId()
		if _, err = s.DB.ExecContext(ctx, `INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto')`, pid, id); err != nil {
			t.Fatal(err)
		}
		return id, pid
	}
	cousin, cousinP := member("4219050002")
	stranger, strangerP := member("4219050003")
	err := s.ApplyRoster(ctx, RosterRead{AccountID: "whatsapp:1", Now: 1, Groups: []RosterGroup{
		{NativeID: "family", Size: 8, Members: []int64{cousin}},
		{NativeID: "town", Size: 400, Members: []int64{stranger}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	known, err := s.GraphKnownPeople(ctx, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if !known[cousinP] || known[strangerP] {
		t.Fatalf("known %v (cousin %d, stranger %d)", known, cousinP, strangerP)
	}
}

// Card numbers that no WhatsApp identity carries are the ones to ask about.
func TestCardPhonesNotOn(t *testing.T) {
	s, ctx := rosterStore(t)
	card, _, _ := s.EnsureIdentity(ctx, "androidcontacts", "device/1", "")
	_ = s.AddIdentityKey(ctx, card, "phone", "+16135550101")
	_ = s.AddIdentityKey(ctx, card, "phone", "+16135550102")
	wa, _, _ := s.EnsureIdentity(ctx, "whatsapp", "16135550101", "")
	_ = s.AddIdentityKey(ctx, wa, "phone", "+16135550101")
	got, err := s.CardPhonesNotOn(ctx, "whatsapp")
	if err != nil || len(got) != 1 || got[0] != "+16135550102" {
		t.Fatalf("%v %v", got, err)
	}
}

// A run spread over many steps touches the groups it will read later, and at its end marks only
// the groups it did not see as left.
func TestRosterRunTouchAndLeave(t *testing.T) {
	st, ctx := rosterStore(t)
	a, _, err := st.EnsureIdentity(ctx, "slack", "T1-U1", "")
	if err != nil {
		t.Fatal(err)
	}
	read := RosterRead{AccountID: "slack:1", Now: 1000, Groups: []RosterGroup{
		{NativeID: "C1", Size: 2, Complete: true, Members: []int64{a}},
		{NativeID: "C2", Size: 2, Complete: true, Members: []int64{a}},
		{NativeID: "C3", Size: 2, Complete: true, Members: []int64{a}},
	}}
	if err = st.ApplyRoster(ctx, read); err != nil {
		t.Fatal(err)
	}
	// A new run starts at 2000: C1 is read again, C2 is listed for a later read, C3 is gone.
	if err = st.ApplyRoster(ctx, RosterRead{AccountID: "slack:1", Now: 2000, Groups: read.Groups[:1]}); err != nil {
		t.Fatal(err)
	}
	if err = st.TouchRosterGroups(ctx, "slack:1", []string{"C2", "C9"}, 2000); err != nil {
		t.Fatal(err)
	}
	if err = st.LeaveRosterGroupsBefore(ctx, "slack:1", 2000, 2500); err != nil {
		t.Fatal(err)
	}
	ms, err := st.RosterMemberships(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	left := map[string]int64{}
	for _, m := range ms {
		left[m.NativeID] = m.Left
	}
	if left["C1"] != 0 || left["C2"] != 0 || left["C3"] != 2500 || len(ms) != 3 {
		t.Fatalf("left %v", left)
	}
}

// History adds who wrote in a group and when, for a group no roster read listed too, and a later
// roster read keeps the counts.
func TestApplyRosterActivity(t *testing.T) {
	s, ctx := rosterStore(t)
	a, _, _ := s.EnsureIdentity(ctx, "whatsapp", "421905000101", "")
	b, _, _ := s.EnsureIdentity(ctx, "whatsapp", "421905000102", "")
	err := s.ApplyRosterActivity(ctx, "whatsapp:1", []RosterActivity{{NativeID: "old@g.us", Members: []RosterMemberActivity{
		{IdentityID: a, Messages: 12, FirstTS: 1000, LastTS: 5000},
		{IdentityID: b, Messages: 3, FirstTS: 2000, LastTS: 3000},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	ms, _ := s.RosterMemberships(ctx, b)
	if len(ms) != 1 || ms[0].FirstSeen != 2000 || ms[0].LastSeen != 3000 || ms[0].Left != 5000 {
		t.Fatalf("history member, in a group not known to be current %+v", ms)
	}
	// Again with the same history: totals, not sums.
	_ = s.ApplyRosterActivity(ctx, "whatsapp:1", []RosterActivity{{NativeID: "old@g.us", Members: []RosterMemberActivity{{IdentityID: a, Messages: 12, FirstTS: 1000, LastTS: 5000}}}})
	var n int
	if err = s.DB.QueryRow(`SELECT messages FROM most_roster_member WHERE identity_id = ?`, a).Scan(&n); err != nil || n != 12 {
		t.Fatalf("messages %d %v", n, err)
	}
	if err = s.ApplyRoster(ctx, RosterRead{AccountID: "whatsapp:1", Now: 9000, Groups: []RosterGroup{{NativeID: "old@g.us", Title: "Old", Complete: true, Members: []int64{a}}}}); err != nil {
		t.Fatal(err)
	}
	ms, _ = s.RosterMemberships(ctx, b)
	if len(ms) != 1 || ms[0].Left != 9000 {
		t.Fatalf("member gone from a complete read %+v", ms)
	}
	if err = s.DB.QueryRow(`SELECT messages FROM most_roster_member WHERE identity_id = ?`, a).Scan(&n); err != nil || n != 12 {
		t.Fatalf("messages after roster read %d %v", n, err)
	}
}
