package store

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"testing"
	"time"
)

// people.md "Hiding, blocking and forgetting".

func personThreadKey(id int64) string { return "p:" + strconv.FormatInt(id, 10) }

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func TestHidePersonLeavesHubUntilNewMessage(t *testing.T) {
	ctx := context.Background()
	f := newCuratedFixture(t)
	tid := personThreadKey(f.person)
	if f.thread(t, HubFilter{}, tid) == nil {
		t.Fatal("person thread missing before hide")
	}
	if err := f.s.MarkPerson(ctx, f.person, MarkHidden); err != nil {
		t.Fatal(err)
	}
	if f.thread(t, HubFilter{}, tid) != nil {
		t.Fatal("hidden person's thread still in the hub")
	}
	if f.thread(t, HubFilter{ArchivedOnly: true}, tid) != nil {
		t.Fatal("hidden person's thread listed under Archived")
	}
	// Group threads are never hidden.
	if f.thread(t, HubFilter{}, "c:"+itoa(f.group)) == nil {
		t.Fatal("group thread hidden")
	}
	marks, err := f.s.PersonMarks(ctx)
	if err != nil || !marks[f.person].Hidden || marks[f.person].Blocked {
		t.Fatalf("marks = %+v, %v", marks, err)
	}
	// A new message brings the thread back; the person stays hidden elsewhere.
	f.message(t, f.dm, "in-dm-2", time.Now().Add(time.Second).UnixMilli())
	if f.thread(t, HubFilter{}, tid) == nil {
		t.Fatal("new message did not bring the hidden person's thread back")
	}
	if c, _ := f.s.ConcealedPersonIDs(ctx); !c[f.person] {
		t.Fatal("person no longer concealed after a message")
	}
	if err = f.s.UnmarkPerson(ctx, f.person, MarkHidden); err != nil {
		t.Fatal(err)
	}
	if c, _ := f.s.ConcealedPersonIDs(ctx); c[f.person] {
		t.Fatal("Unhide left the person concealed")
	}
}

func TestBlockPersonKeepsThreadArchivedAndSilent(t *testing.T) {
	ctx := context.Background()
	f := newCuratedFixture(t)
	tid := personThreadKey(f.person)
	if err := f.s.MarkPerson(ctx, f.person, MarkBlocked); err != nil {
		t.Fatal(err)
	}
	f.message(t, f.dm, "in-dm-2", time.Now().Add(time.Second).UnixMilli())
	if f.thread(t, HubFilter{}, tid) != nil {
		t.Fatal("blocked person's thread in the inbox")
	}
	th := f.thread(t, HubFilter{ArchivedOnly: true}, tid)
	if th == nil || !th.Blocked || !th.Archived || th.UnreadCount != 0 {
		t.Fatalf("blocked thread = %+v", th)
	}
	var nadja int64
	_ = f.s.DB.QueryRow(`SELECT identity_id FROM most_person_identity WHERE person_id = ?`, f.person).Scan(&nadja)
	if b, err := f.s.IdentityBlocked(ctx, nadja); err != nil || !b {
		t.Fatalf("IdentityBlocked = %v, %v", b, err)
	}
	if b, err := f.s.ConversationBlocked(ctx, f.dm); err != nil || !b {
		t.Fatalf("ConversationBlocked = %v, %v", b, err)
	}
	if err := f.s.UnmarkPerson(ctx, f.person, MarkBlocked); err != nil {
		t.Fatal(err)
	}
	var unread int
	_ = f.s.DB.QueryRow(`SELECT unread_count FROM most_conversation WHERE id = ?`, f.dm).Scan(&unread)
	if unread != 0 {
		t.Fatalf("messages that arrived while blocked are unread: %d", unread)
	}
	if b, _ := f.s.IdentityBlocked(ctx, nadja); b {
		t.Fatal("Unblock left the identity blocked")
	}
}

func TestMarksRefuseSelfAndFollowIdentities(t *testing.T) {
	ctx := context.Background()
	f := newCuratedFixture(t)
	if _, err := f.s.DB.Exec(`INSERT INTO most_person (display_name, is_self) VALUES ('Me', 1)`); err != nil {
		t.Fatal(err)
	}
	var self int64
	_ = f.s.DB.QueryRow(`SELECT id FROM most_person WHERE is_self = 1`).Scan(&self)
	if err := f.s.MarkPerson(ctx, self, MarkHidden); !errors.Is(err, ErrSelfPerson) {
		t.Fatalf("hiding self = %v", err)
	}
	if _, err := f.s.PlanForget(ctx, self); !errors.Is(err, ErrSelfPerson) {
		t.Fatalf("forgetting self = %v", err)
	}
	if err := f.s.MarkPerson(ctx, f.person, MarkBlocked); err != nil {
		t.Fatal(err)
	}
	// A regrouping that gives the identity a new person ID keeps the mark.
	res, _ := f.s.DB.Exec(`INSERT INTO most_person (display_name) VALUES ('Nadja')`)
	moved, _ := res.LastInsertId()
	if _, err := f.s.DB.Exec(`UPDATE most_person_identity SET person_id = ? WHERE person_id = ?`, moved, f.person); err != nil {
		t.Fatal(err)
	}
	marks, _ := f.s.PersonMarks(ctx)
	if !marks[moved].Blocked || marks[f.person].Blocked {
		t.Fatalf("marks after regrouping = %+v", marks)
	}
	list, err := f.s.MarkedPeople(ctx)
	if err != nil || len(list) != 1 || list[0].PersonID != moved || !list[0].Blocked || !slices.Equal(list[0].Networks, []string{"whatsapp"}) {
		t.Fatalf("MarkedPeople = %+v, %v", list, err)
	}
	actions, err := f.s.PersonActions(ctx, moved)
	if err != nil || len(actions) != 1 || actions[0].Kind != ActionBlock {
		t.Fatalf("actions = %+v, %v", actions, err)
	}
}

// forgetFixture is a stranger found by search and started a chat with, wrongly linked to identities
// from the address book, a LinkedIn connection and a LinkedIn import.
type forgetFixture struct {
	s                                   *Store
	person                              int64
	searched, card, directory, imported int64
	dm                                  int64
}

func newForgetFixture(t *testing.T) *forgetFixture {
	t.Helper()
	ctx := context.Background()
	s := openTest(t)
	_ = s.UpsertAccount(ctx, &Account{ID: "whatsapp:1", Kind: "chat", Network: "whatsapp"})
	_ = s.UpsertAccount(ctx, &Account{ID: "linkedin:1", Kind: "chat", Network: "linkedin"})
	f := &forgetFixture{s: s}
	mk := func(network, native string) int64 {
		id, _, err := s.EnsureIdentity(ctx, network, native, "")
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	f.searched = mk("whatsapp", "16135550101")
	f.card = mk("androidcontacts", "device/42")
	f.directory = mk("linkedin", "urn-alice")
	f.imported = mk("linkedin", "urn-alice-import")
	for _, src := range []struct {
		id              int64
		account, origin string
	}{
		{f.searched, "whatsapp:1", OriginSearch},
		{f.searched, "whatsapp:1", OriginLookup},
		{f.card, "androidcontacts:device", OriginCard},
		{f.directory, "linkedin:1", OriginDirectory},
		{f.directory, "linkedin:1", OriginSearch},
		{f.imported, FileImportAccountID("linkedin:1"), OriginDirectory},
	} {
		if err := s.AddIdentitySource(ctx, src.id, src.account, src.origin, "", 0); err != nil {
			t.Fatal(err)
		}
	}
	res, _ := s.DB.Exec(`INSERT INTO most_person (display_name) VALUES ('Alice')`)
	f.person, _ = res.LastInsertId()
	for _, id := range []int64{f.searched, f.card, f.directory, f.imported} {
		if _, err := s.DB.Exec(`INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto')`, f.person, id); err != nil {
			t.Fatal(err)
		}
	}
	f.dm, _, _ = s.EnsureConversation(ctx, "!alice:most.local", "whatsapp:1", "dm")
	_ = s.AddConversationIdentity(ctx, f.dm, f.searched)
	_, _ = s.DB.Exec(`UPDATE most_conversation SET thread_kind = 'person', thread_person_id = ? WHERE id = ?`, f.person, f.dm)
	if _, err := s.InsertItem(ctx, &Item{AccountID: "whatsapp:1", ConversationID: f.dm, Kind: "message", NativeID: "hi",
		TS: time.Now().UnixMilli(), Summary: "Hi", SenderIdentityID: &f.searched}, true); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *forgetFixture) exists(id int64) bool {
	var n int
	_ = f.s.DB.QueryRow(`SELECT COUNT(*) FROM most_identity WHERE id = ?`, id).Scan(&n)
	return n == 1
}

func (f *forgetFixture) sources(id int64) []string {
	rows, _ := f.s.DB.Query(`SELECT account_id || ':' || origin FROM most_identity_source WHERE identity_id = ? ORDER BY 1`, id)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		_ = rows.Scan(&s)
		out = append(out, s)
	}
	return out
}

func TestForgetPlanNamesWhatStays(t *testing.T) {
	f := newForgetFixture(t)
	plan, err := f.s.PlanForget(context.Background(), f.person)
	if err != nil {
		t.Fatal(err)
	}
	kept := map[int64]string{}
	for _, id := range plan.Identities {
		kept[id.IdentityID] = id.Kept
	}
	want := map[int64]string{f.searched: "history", f.card: "card", f.directory: "directory", f.imported: "import"}
	for id, w := range want {
		if kept[id] != w {
			t.Errorf("identity %d kept = %q, want %q", id, kept[id], w)
		}
	}
	if len(plan.Chats) != 1 || plan.Chats[0].ConversationID != f.dm || plan.Chats[0].Messages != 1 {
		t.Fatalf("chats = %+v", plan.Chats)
	}
}

func TestForgetKeepsHistoryByDefault(t *testing.T) {
	ctx := context.Background()
	f := newForgetFixture(t)
	res, err := f.s.ForgetPerson(ctx, f.person, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Removed != 0 || res.Kept != 4 || len(res.DeletedChats) != 0 || !res.KeptHidden {
		t.Fatalf("result = %+v", res)
	}
	if !f.exists(f.searched) {
		t.Fatal("identity with chat history deleted without the history choice")
	}
	var items int
	_ = f.s.DB.QueryRow(`SELECT COUNT(*) FROM most_item WHERE conversation_id = ?`, f.dm).Scan(&items)
	if items != 1 {
		t.Fatalf("history items = %d", items)
	}
	if c, _ := f.s.ConcealedPersonIDs(ctx); !c[f.person] {
		t.Fatal("what Forget kept is not hidden")
	}
}

func TestForgetNeverTouchesCardsDirectoryOrImports(t *testing.T) {
	ctx := context.Background()
	f := newForgetFixture(t)
	before := map[int64][]string{}
	for _, id := range []int64{f.card, f.directory, f.imported} {
		before[id] = f.sources(id)
	}
	res, err := f.s.ForgetPerson(ctx, f.person, true)
	if err != nil {
		t.Fatal(err)
	}
	if res.Removed != 1 || res.Kept != 3 || !slices.Equal(res.DeletedChats, []int64{f.dm}) {
		t.Fatalf("result = %+v", res)
	}
	if f.exists(f.searched) {
		t.Fatal("searched identity survived Forget with history deleted")
	}
	var convs int
	_ = f.s.DB.QueryRow(`SELECT COUNT(*) FROM most_conversation WHERE id = ?`, f.dm).Scan(&convs)
	if convs != 0 {
		t.Fatal("1:1 conversation not deleted")
	}
	for id, src := range before {
		if !f.exists(id) {
			t.Fatalf("Forget deleted kept identity %d", id)
		}
		if got := f.sources(id); !slices.Equal(got, src) {
			t.Fatalf("identity %d sources = %v, want %v", id, got, src)
		}
	}
	// What stays is hidden; the forgotten identity is remembered and left out of live search.
	if c, _ := f.s.ConcealedPersonIDs(ctx); !c[f.person] {
		t.Fatal("kept identities not hidden")
	}
	key := "whatsapp/16135550101"
	got, err := f.s.ForgottenKeys(ctx, []string{key, "whatsapp/16135550102"})
	if err != nil || !got[key] || len(got) != 1 {
		t.Fatalf("ForgottenKeys = %v, %v", got, err)
	}
	if err = f.s.ClearForgotten(ctx, []string{key}); err != nil {
		t.Fatal(err)
	}
	if got, _ = f.s.ForgottenKeys(ctx, []string{key}); got[key] {
		t.Fatal("explicit lookup did not clear the forgotten entry")
	}
	var forget int
	_ = f.s.DB.QueryRow(`SELECT COUNT(*) FROM most_person_action WHERE kind = 'forget'`).Scan(&forget)
	if forget != 1 {
		t.Fatalf("forget log rows = %d", forget)
	}
}

func TestForgottenIdentityStoredAgainIsNotFiltered(t *testing.T) {
	ctx := context.Background()
	f := newForgetFixture(t)
	if _, err := f.s.ForgetPerson(ctx, f.person, true); err != nil {
		t.Fatal(err)
	}
	// A new message from them stores the identity again: search no longer leaves it out.
	if _, _, err := f.s.EnsureIdentity(ctx, "whatsapp", "16135550101", ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.s.ForgottenKeys(ctx, []string{"whatsapp/16135550101"}); len(got) != 0 {
		t.Fatalf("stored identity still filtered: %v", got)
	}
}
