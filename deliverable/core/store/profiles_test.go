package store

import (
	"context"
	"testing"
	"time"
)

// profileFixture is the curated fixture plus Nadja's work email on a second account.
type profileFixture struct {
	*curatedFixture
	mail int64
}

func newProfileFixture(t *testing.T) *profileFixture {
	t.Helper()
	ctx := context.Background()
	f := newCuratedFixture(t)
	s := f.s
	_ = s.UpsertAccount(ctx, &Account{ID: "gmail:work@example.com", Kind: "email", Network: "gmail"})
	mail, _, err := s.EnsureConversation(ctx, "gmail:work/thr1", "gmail:work@example.com", "email_thread")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.DB.Exec(`UPDATE most_conversation SET thread_kind = 'person', thread_person_id = ? WHERE id = ?`, f.person, mail); err != nil {
		t.Fatal(err)
	}
	if _, err = s.InsertItem(ctx, &Item{AccountID: "gmail:work@example.com", ConversationID: mail, Kind: "email",
		NativeID: "mail-1", TS: time.Now().Add(-30 * time.Minute).UnixMilli(), Summary: "report"}, true); err != nil {
		t.Fatal(err)
	}
	return &profileFixture{curatedFixture: f, mail: mail}
}

func convIDs(th *Thread) []int64 {
	if th == nil {
		return nil
	}
	return th.ConversationIDs
}

func sameIDs(got []int64, want ...int64) bool {
	if len(got) != len(want) {
		return false
	}
	seen := map[int64]bool{}
	for _, g := range got {
		seen[g] = true
	}
	for _, w := range want {
		if !seen[w] {
			return false
		}
	}
	return true
}

func TestProfileMembershipAndScopedRows(t *testing.T) {
	ctx := context.Background()
	f := newProfileFixture(t)
	s := f.s
	pid, gid := PersonThreadID(f.person), ConversationThreadID(f.group)

	// Without custom profiles Global holds everything.
	if th := f.thread(t, HubFilter{ProfileID: GlobalProfile}, pid); !sameIDs(convIDs(th), f.dm, f.mail) {
		t.Fatalf("global person row = %v", convIDs(th))
	}

	// The work Gmail claims only Nadja's work email; her WhatsApp stays in Global.
	work, err := s.CreateProfile(ctx, "Work", "briefcase", "blue")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SetAccountMember(ctx, work.ID, "gmail:work@example.com", true); err != nil {
		t.Fatal(err)
	}
	if th := f.thread(t, HubFilter{ProfileID: work.ID}, pid); !sameIDs(convIDs(th), f.mail) {
		t.Fatalf("work person row = %v", convIDs(th))
	}
	if th := f.thread(t, HubFilter{ProfileID: GlobalProfile}, pid); !sameIDs(convIDs(th), f.dm) {
		t.Fatalf("global person row = %v", convIDs(th))
	}
	if th := f.thread(t, HubFilter{ProfileID: work.ID}, gid); th != nil {
		t.Fatal("WhatsApp group in Work")
	}
	if th := f.thread(t, HubFilter{ProfileID: EverythingProfile}, pid); !sameIDs(convIDs(th), f.dm, f.mail) {
		t.Fatalf("everything person row = %v", convIDs(th))
	}

	// A person member claims the person's own thread, never their groups.
	personal, _ := s.CreateProfile(ctx, "Personal", "house", "green")
	if err = s.SetPersonMember(ctx, personal.ID, f.person, true); err != nil {
		t.Fatal(err)
	}
	_ = s.AddConversationIdentity(ctx, f.group, f.nadjaIdentity(t))
	if th := f.thread(t, HubFilter{ProfileID: personal.ID}, pid); !sameIDs(convIDs(th), f.dm, f.mail) {
		t.Fatalf("personal person row = %v", convIDs(th))
	}
	if th := f.thread(t, HubFilter{ProfileID: personal.ID}, gid); th != nil {
		t.Fatal("group followed its member into Personal")
	}
	if th := f.thread(t, HubFilter{ProfileID: GlobalProfile}, gid); th == nil {
		t.Fatal("group left Global")
	}
	if th := f.thread(t, HubFilter{ProfileID: GlobalProfile}, pid); th != nil {
		t.Fatal("claimed person still in Global")
	}

	// The work email is claimed by Work (account) and Personal (person): ambiguous in both.
	ms, err := s.ProfileMatches(ctx, work.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 1 || ms[0].ThreadID != pid || !ms[0].Ambiguous || ms[0].Reason != "account" ||
		len(ms[0].Others) != 1 || ms[0].Others[0].ProfileID != personal.ID || !ms[0].Others[0].ByPerson {
		t.Fatalf("work matches = %+v", ms)
	}
	if ms[0].Title != "Nadja" {
		t.Fatalf("match title = %q", ms[0].Title)
	}
	ms, _ = s.ProfileMatches(ctx, personal.ID)
	if len(ms) != 1 || !ms[0].Ambiguous || ms[0].Reason != "person" || !ms[0].Others[0].ByAccount ||
		len(ms[0].Others[0].AccountIDs) != 1 {
		t.Fatalf("personal matches = %+v", ms)
	}

	// Assigning to Global pins the whole thread there and settles the ambiguity.
	if err = s.AssignThread(ctx, pid, GlobalProfile); err != nil {
		t.Fatal(err)
	}
	if th := f.thread(t, HubFilter{ProfileID: GlobalProfile}, pid); !sameIDs(convIDs(th), f.dm, f.mail) {
		t.Fatalf("assigned global row = %v", convIDs(th))
	}
	if th := f.thread(t, HubFilter{ProfileID: work.ID}, pid); th != nil {
		t.Fatal("assigned thread still in Work")
	}
	if ms, _ = s.ProfileMatches(ctx, work.ID); len(ms) != 0 {
		t.Fatalf("work matches after assign = %+v", ms)
	}
	if ms, _ = s.ProfileMatches(ctx, GlobalProfile); len(ms) != 1 || ms[0].Reason != "assigned" {
		t.Fatalf("global matches = %+v", ms)
	}
	tp, _ := s.ProfilesOfThread(ctx, pid)
	if tp.Assigned != GlobalProfile || len(tp.Profiles) != 1 || len(tp.Claims) != 2 {
		t.Fatalf("of thread = %+v", tp)
	}

	// Back to automatic, then exclude from Personal: WhatsApp falls back to Global, mail to Work.
	_ = s.AssignThread(ctx, pid, "")
	if err = s.ExcludeThread(ctx, pid, personal.ID, true); err != nil {
		t.Fatal(err)
	}
	if th := f.thread(t, HubFilter{ProfileID: GlobalProfile}, pid); !sameIDs(convIDs(th), f.dm) {
		t.Fatalf("global after exclude = %v", convIDs(th))
	}
	if th := f.thread(t, HubFilter{ProfileID: work.ID}, pid); !sameIDs(convIDs(th), f.mail) {
		t.Fatalf("work after exclude = %v", convIDs(th))
	}
	if ms, _ = s.ProfileMatches(ctx, personal.ID); len(ms) != 1 || !ms[0].Excluded || ms[0].Ambiguous {
		t.Fatalf("personal matches after exclude = %+v", ms)
	}
	// Assigning removes exclusions; excluding from the assigned profile removes the assignment.
	_ = s.AssignThread(ctx, pid, personal.ID)
	if tp, _ = s.ProfilesOfThread(ctx, pid); tp.Assigned != personal.ID || len(tp.Excluded) != 0 {
		t.Fatalf("of thread after assign = %+v", tp)
	}
	_ = s.ExcludeThread(ctx, pid, personal.ID, true)
	if tp, _ = s.ProfilesOfThread(ctx, pid); tp.Assigned != "" || len(tp.Excluded) != 1 {
		t.Fatalf("of thread after exclude = %+v", tp)
	}

	// Unread badges: the WhatsApp DM and group are unread in Global, the email in Work.
	unread, err := s.ProfileUnread(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if unread[GlobalProfile] != 2 || unread[work.ID] != 1 || unread[personal.ID] != 0 || unread[EverythingProfile] != 2 {
		t.Fatalf("unread = %v", unread)
	}

	// Deleting Work returns its conversations to the other profiles or Global.
	if err = s.DeleteProfile(ctx, work.ID); err != nil {
		t.Fatal(err)
	}
	if th := f.thread(t, HubFilter{ProfileID: GlobalProfile}, pid); !sameIDs(convIDs(th), f.dm, f.mail) {
		t.Fatalf("global after delete = %v", convIDs(th))
	}
	if err = s.DeleteProfile(ctx, GlobalProfile); err == nil {
		t.Fatal("Global deleted")
	}
	ps, _ := s.ListProfiles(ctx)
	if len(ps) != 2 || ps[0].ID != GlobalProfile || ps[1].ID != personal.ID {
		t.Fatalf("profiles = %+v", ps)
	}
}

func (f *curatedFixture) nadjaIdentity(t *testing.T) int64 {
	t.Helper()
	var id int64
	if err := f.s.DB.QueryRow(`SELECT id FROM most_identity WHERE native_id = '4917'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestProfileSettingsAndOrder(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	a, _ := s.CreateProfile(ctx, "A", "", "")
	b, _ := s.CreateProfile(ctx, "B", "", "")
	if _, err := s.CreateProfile(ctx, " ", "", ""); err == nil {
		t.Fatal("empty name accepted")
	}
	if err := s.ReorderProfiles(ctx, []string{b.ID, a.ID}); err != nil {
		t.Fatal(err)
	}
	ps, _ := s.ListProfiles(ctx)
	if ps[0].ID != GlobalProfile || ps[1].ID != b.ID || ps[2].ID != a.ID {
		t.Fatalf("order = %s %s %s", ps[0].ID, ps[1].ID, ps[2].ID)
	}
	notify, outside := "silent", "summary"
	sched := []Window{{Days: []int{1, 2, 3, 4, 5}, Start: "09:00", End: "17:00"}}
	p, err := s.UpdateProfile(ctx, a.ID, ProfileSettings{Notify: &notify, Outside: &outside, Schedule: &sched})
	if err != nil {
		t.Fatal(err)
	}
	if p.Notify != "silent" || p.Outside != "summary" || len(p.Schedule) != 1 || p.Schedule[0].End != "17:00" {
		t.Fatalf("updated = %+v", p)
	}
	bad := []Window{{Days: []int{8}, Start: "09:00", End: "17:00"}}
	if _, err = s.UpdateProfile(ctx, a.ID, ProfileSettings{Schedule: &bad}); err == nil {
		t.Fatal("day 8 accepted")
	}
	// Global is renamed and recoloured like any profile, but never deleted.
	name, icon, color := "Personal", "home", "green"
	if g, _ := s.UpdateProfile(ctx, GlobalProfile, ProfileSettings{Name: &name, Icon: &icon, Color: &color}); g.Name != "Personal" || g.Icon != "home" || g.Color != "green" {
		t.Fatalf("Global after edit = %+v", g)
	}
	if err = s.DeleteProfile(ctx, GlobalProfile); err == nil {
		t.Fatal("Global deleted")
	}
	if err = s.SetAccountMember(ctx, GlobalProfile, "x", true); err == nil {
		t.Fatal("Global got a member")
	}
}

func TestScheduleLevelsAndDecision(t *testing.T) {
	loc := time.UTC
	// Monday 2026-11-23.
	at := func(day, h, m int) time.Time { return time.Date(2026, 11, 23+day, h, m, 0, 0, loc) }
	work := &Profile{ID: "w", Notify: "on", Outside: "summary",
		Schedule: []Window{{Days: []int{1, 2, 3, 4, 5}, Start: "09:00", End: "17:00"}}}
	for _, c := range []struct {
		t    time.Time
		call bool
		want Level
	}{
		{at(0, 10, 0), false, LevelLoud},
		{at(0, 17, 0), false, LevelSummary},
		{at(0, 8, 59), false, LevelSummary},
		{at(5, 12, 0), false, LevelSummary}, // Saturday
		{at(0, 20, 0), true, LevelSilent},   // a call outside hours is silent
		{at(0, 10, 0), true, LevelLoud},
	} {
		if got := work.LevelAt(c.t, loc, c.call); got != c.want {
			t.Fatalf("level at %v (call %v) = %v, want %v", c.t, c.call, got, c.want)
		}
	}
	night := &Profile{ID: "n", Notify: "on", Outside: "mute", Schedule: []Window{{Days: []int{1}, Start: "22:00", End: "07:00"}}}
	if night.LevelAt(at(1, 3, 0), loc, false) != LevelLoud || night.LevelAt(at(1, 8, 0), loc, false) != LevelOff {
		t.Fatal("a window crossing midnight")
	}
	muted := &Profile{ID: "m", Notify: "on", MutedUntil: at(0, 12, 0).UnixMilli()}
	if muted.LevelAt(at(0, 11, 0), loc, true) != LevelOff || muted.LevelAt(at(0, 13, 0), loc, false) != LevelLoud {
		t.Fatal("timed mute")
	}

	ivs := Intervals(work.Schedule, at(0, 20, 0), loc)
	if next, ok := NextStart(ivs, at(0, 20, 0)); !ok || !next.Equal(at(1, 9, 0)) {
		t.Fatalf("next start = %v", next)
	}
	if next, ok := NextStart(ivs, at(4, 18, 0)); !ok || !next.Equal(at(7, 9, 0)) {
		t.Fatalf("next start after Friday = %v", next)
	}
	if last, ok := LastEnded(ivs, at(1, 9, 0)); !ok || !last.End.Equal(at(0, 17, 0)) {
		t.Fatalf("last ended = %v", last)
	}

	// Most permissive wins; quiet hours cap it; calls ignore quiet hours.
	personal := &Profile{ID: "p", Notify: "silent"}
	m := &Membership{Order: []string{GlobalProfile, "w", "p"}, rank: map[string]int{GlobalProfile: 0, "w": 1, "p": 2},
		accounts: map[string][]string{"gmail:w": {"w"}}, persons: map[int64][]string{7: {"p"}},
		assigned: map[string]string{}, excluded: map[string]map[string]bool{},
		byID: map[string]*Profile{GlobalProfile: {ID: GlobalProfile, Notify: "on"}, "w": work, "p": personal}}
	pid := int64(7)
	conv := &Conversation{ID: 1, AccountID: "gmail:w", ThreadKind: "person", ThreadPersonID: &pid}
	if d := m.Decide(conv, at(0, 20, 0), loc, nil, false); d.Level != LevelSilent || d.ProfileID != "p" || len(d.Profiles) != 2 {
		t.Fatalf("evening = %+v", d)
	}
	if d := m.Decide(conv, at(0, 10, 0), loc, nil, false); d.Level != LevelLoud || d.ProfileID != "w" {
		t.Fatalf("office = %+v", d)
	}
	quiet := &Quiet{Windows: []Window{{Days: []int{1, 2, 3, 4, 5, 6, 7}, Start: "09:30", End: "10:30"}}, Mode: "summary"}
	if d := m.Decide(conv, at(0, 10, 0), loc, quiet, false); d.Level != LevelSummary || !d.Quiet {
		t.Fatalf("quiet = %+v", d)
	}
	if d := m.Decide(conv, at(0, 10, 0), loc, quiet, true); d.Level != LevelLoud {
		t.Fatalf("quiet call = %+v", d)
	}
	group := &Conversation{ID: 2, AccountID: "whatsapp:1", ThreadKind: "group"}
	if d := m.Decide(group, at(0, 10, 0), loc, nil, false); d.ProfileID != GlobalProfile || d.Level != LevelLoud {
		t.Fatalf("global group = %+v", d)
	}
	if ParseQuiet("").Mode != "silent" || len(ParseQuiet(quiet.Encode()).Windows) != 1 {
		t.Fatal("quiet round trip")
	}
}
