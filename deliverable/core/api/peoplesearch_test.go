package api

import (
	"context"
	"encoding/json"
	"testing"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/directory"
	"most/core/store"
)

// TestSearchQueryLocalSections: hub search returns Chats, People (with people known only from a
// directory, and how they are known) and Messages, without asking any network.
func TestSearchQueryLocalSections(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := context.Background()
	broadcastPerson(t, c, "Nadja Bell", "nadja", true)
	if id, _ := c.Store.IdentityByMXID(ctx, "@whatsapp_nadja:most.local"); id != nil {
		_ = c.Store.SetIdentityName(ctx, id.ID, "Nadja Bell")
	}
	if _, err := c.Store.ImportIdentities(ctx, "linkedin:me", store.OriginDirectory, 1, []store.DirectoryEntry{
		{Network: "linkedin", NativeID: "ACoAA1", Name: "Nadja Ford", Relation: "connection"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.people.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	var res SearchResponse
	if err := json.Unmarshal(call(t, c, "search.query", map[string]any{"query": "nadja", "scope": "hub", "live": true}), &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Chats) != 1 || len(res.People) != 2 {
		t.Fatalf("chats %d people %d", len(res.Chats), len(res.People))
	}
	if res.People[0].DisplayName != "Nadja Bell" || res.People[1].DisplayName != "Nadja Ford" {
		t.Errorf("order: %s, %s", res.People[0].DisplayName, res.People[1].DisplayName)
	}
	if res.People[1].Known != "In your linkedin connections" && res.People[1].Known != "In your LinkedIn connections" {
		t.Errorf("known: %q", res.People[1].Known)
	}
	if len(res.Live) != 0 {
		t.Errorf("live search without logins: %+v", res.Live)
	}
	// Merge scope: people only.
	_ = json.Unmarshal(call(t, c, "search.query", map[string]any{"query": "nadja", "scope": "merge"}), &res)
	if len(res.Chats) != 0 || len(res.Messages) != 0 || len(res.People) != 2 {
		t.Errorf("merge scope: %d %d %d", len(res.Chats), len(res.Messages), len(res.People))
	}
	// The live-search switch.
	call(t, c, "directory.set_live", map[string]any{"on": false})
	var live struct{ On bool }
	_ = json.Unmarshal(call(t, c, "directory.live", nil), &live)
	if live.On {
		t.Error("live search still on")
	}
	var statuses []DirectoryStatus
	_ = json.Unmarshal(call(t, c, "directory.status", nil), &statuses)
	if len(statuses) != 0 {
		t.Errorf("statuses without logins: %+v", statuses)
	}
}

// TestCorrespondents: addresses the user emailed become email provenance with a count.
func TestCorrespondents(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := context.Background()
	st := c.Store
	if err := st.UpsertAccount(ctx, &store.Account{ID: "gmail:me@example.com", Kind: "email", Network: "gmail"}); err != nil {
		t.Fatal(err)
	}
	conv, _, _ := st.EnsureConversation(ctx, "thread1", "gmail:me@example.com", "email_thread")
	eve, _, _ := st.EnsureIdentity(ctx, "gmail", "eve@example.com", "")
	for i := 0; i < 2; i++ {
		it := &store.Item{AccountID: "gmail:me@example.com", ConversationID: conv, Kind: "email", NativeID: "m" + string(rune('a'+i)), TS: int64(100 + i), FromMe: true}
		if _, err := st.InsertItem(ctx, it, false); err != nil {
			t.Fatal(err)
		}
		if err := st.AddItemIdentity(ctx, it.ID, eve, "to"); err != nil {
			t.Fatal(err)
		}
	}
	c.collectCorrespondents()
	srcs, _ := st.IdentitySources(ctx, []int64{eve})
	var email *store.IdentitySource
	for _, s := range srcs[eve] {
		if s.Origin == store.OriginEmail {
			email = s
		}
	}
	if email == nil || email.Uses != 2 || email.Relation != "correspondent" {
		t.Fatalf("sources: %+v", srcs[eve])
	}
	if got := SourceText(email, "gmail"); got != "You emailed them 2 times" {
		t.Errorf("text: %q", got)
	}
}

// fakeClient is a connector login that lists contacts and searches without a network.
type fakeClient struct {
	bridgev2.NetworkAPI
	contacts []*bridgev2.ResolveIdentifierResponse
}

func (f *fakeClient) IsThisUser(_ context.Context, id networkid.UserID) bool { return id == "me" }
func (f *fakeClient) GetContactList(context.Context) ([]*bridgev2.ResolveIdentifierResponse, error) {
	return f.contacts, nil
}
func (f *fakeClient) SearchUsers(_ context.Context, q string) ([]*bridgev2.ResolveIdentifierResponse, error) {
	return f.contacts[:1], nil
}
func (f *fakeClient) ResolveIdentifier(context.Context, string, bool) (*bridgev2.ResolveIdentifierResponse, error) {
	return f.contacts[0], nil
}

func name(s string) *string { return &s }

// TestBridgeTargetEntries: connector results become directory entries with names, phone keys,
// Telegram handles and the network's relation; the user's own account is left out.
func TestBridgeTargetEntries(t *testing.T) {
	fc := &fakeClient{contacts: []*bridgev2.ResolveIdentifierResponse{
		{UserID: "11", UserInfo: &bridgev2.UserInfo{Name: name("Eve Ford"), Identifiers: []string{"tel:+16135550001", "telegram:elif"}}},
		{UserID: "me", UserInfo: &bridgev2.UserInfo{Name: name("Me")}},
	}}
	login := &bridgev2.UserLogin{UserLogin: &database.UserLogin{ID: "1"}, Client: fc}
	tg := &bridgeTarget{network: "telegram", accountID: "telegram:1", bridgeID: "telegram", login: login}
	if !tg.CanList() || !tg.CanSearch() || !tg.CanResolve("@elif_") || tg.CanResolve("eve@example.com") {
		t.Fatal("capabilities")
	}
	page, err := tg.ListPage(context.Background(), "", 0)
	if err != nil || page.Completion != directory.PageComplete || len(page.Entries) != 1 {
		t.Fatalf("list: %+v %v", page, err)
	}
	e := page.Entries[0]
	if e.Name != "Eve Ford" || e.Relation != "contact" || e.Extra["handle"] != "elif" || len(e.Keys) != 1 || e.Keys[0][1] != "+16135550001" {
		t.Errorf("entry: %+v", e)
	}
	if e.MXID == "" || e.NativeID != "11" {
		t.Errorf("ids: %+v", e)
	}
	for _, network := range []string{"discord", "line", "xmpp", "signal", "bonjour", "gmessages"} {
		target := &bridgeTarget{network: network, login: login}
		page, err := target.ListPage(context.Background(), "", 0)
		if err != nil || page.Completion != directory.PagePartial || len(page.Entries) != 1 {
			t.Fatalf("%s must keep observations without finalizing the roster: %+v %v", network, page, err)
		}
	}
	found, _ := tg.Search(context.Background(), "eve")
	if len(found) != 1 || found[0].Relation != "" {
		t.Errorf("search: %+v", found)
	}
}

// fakeSignal resolves phone numbers only, as Signal's contact discovery does: a registered number
// answers its account, any other none.
type fakeSignal struct {
	bridgev2.NetworkAPI
	registered map[string]networkid.UserID
	asked      []string
}

func (f *fakeSignal) IsThisUser(context.Context, networkid.UserID) bool { return false }
func (f *fakeSignal) ResolveIdentifier(_ context.Context, number string, _ bool) (*bridgev2.ResolveIdentifierResponse, error) {
	f.asked = append(f.asked, number)
	if id, ok := f.registered[number]; ok {
		return &bridgev2.ResolveIdentifierResponse{UserID: id, UserInfo: &bridgev2.UserInfo{Name: name("Alice")}}, nil
	}
	return nil, nil
}

// TestSignalPhoneLookup: a Signal account resolves only complete phone numbers, one lookup each,
// and has no directory or search (directory.md "Signal contact discovery").
func TestSignalPhoneLookup(t *testing.T) {
	fs := &fakeSignal{registered: map[string]networkid.UserID{"+16135550101": "aci-alice"}}
	login := &bridgev2.UserLogin{UserLogin: &database.UserLogin{ID: "1"}, Client: fs}
	sg := &bridgeTarget{network: "signal", accountID: "signal:1", bridgeID: "signal", login: login}
	if sg.CanList() || sg.CanSearch() {
		t.Error("Signal has no directory and no search")
	}
	if !sg.CanResolve("+1 613 555 0101") || sg.CanResolve("@alice") || sg.CanResolve("alice@example.com") {
		t.Error("Signal resolves phone numbers only")
	}
	e, err := sg.Resolve(context.Background(), "+1 613 555 0101")
	if err != nil || e == nil || e.NativeID != "aci-alice" {
		t.Fatalf("registered number: %+v %v", e, err)
	}
	if e, err = sg.Resolve(context.Background(), "+1 613 555 0199"); err != nil || e != nil {
		t.Errorf("a number not on Signal: %+v %v", e, err)
	}
	if len(fs.asked) != 2 || fs.asked[0] != "+16135550101" {
		t.Errorf("one lookup per number, in E.164: %v", fs.asked)
	}
	if p := directory.PolicyOf("signal"); p.LookupDay == 0 || p.LookupGap == 0 || p.DirectoryDay != 0 || p.SearchDay != 0 {
		t.Errorf("Signal lookups must be metered and nothing else allowed: %+v", p)
	}
}

// TestPeopleDirectory: the People directory lists people the user talks to, everyone on request,
// and filters by how people are known.
func TestPeopleDirectory(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := context.Background()
	broadcastPerson(t, c, "Eve Roe", "eve", false)
	if id, _ := c.Store.IdentityByMXID(ctx, "@whatsapp_eve:most.local"); id != nil {
		_ = c.Store.SetIdentityName(ctx, id.ID, "Eve Roe")
	}
	_, _ = c.Store.ImportIdentities(ctx, "linkedin:me", store.OriginDirectory, 1, []store.DirectoryEntry{
		{Network: "linkedin", NativeID: "ACoAA1", Name: "Nadja Ford", Relation: "connection"},
		{Network: "linkedin", NativeID: "ACoAA2", Name: "Dirk Bell", Relation: "connection"},
	})
	if _, err := c.people.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	list := func(params map[string]any) []DirectoryRow {
		var rows []DirectoryRow
		if err := json.Unmarshal(call(t, c, "people.directory", params), &rows); err != nil {
			t.Fatal(err)
		}
		return rows
	}
	if rows := list(map[string]any{}); len(rows) != 1 || rows[0].DisplayName != "Eve Roe" {
		t.Errorf("default: %+v", rows)
	}
	if rows := list(map[string]any{"everyone": true}); len(rows) != 3 || rows[0].DisplayName != "Eve Roe" {
		t.Errorf("everyone: %d", len(rows))
	}
	if rows := list(map[string]any{"everyone": true, "origins": []string{"connections"}}); len(rows) != 2 {
		t.Errorf("connections: %d", len(rows))
	}
	if rows := list(map[string]any{"everyone": true, "networks": []string{"linkedin"}, "query": "nadja"}); len(rows) != 1 || rows[0].DisplayName != "Nadja Ford" {
		t.Errorf("query: %+v", rows)
	}
	if rows := list(map[string]any{"everyone": true, "limit": 1, "offset": 1}); len(rows) != 1 {
		t.Errorf("paging: %d", len(rows))
	}
}

// TestAccountContactsSyncIsDirectoryMode: a chat account's contacts-sync setting on its settings
// page is its directory mode (login-and-health.md "Contacts sync").
func TestAccountContactsSyncIsDirectoryMode(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := context.Background()
	_ = c.Store.UpsertAccount(ctx, &store.Account{ID: "telegram:1", Kind: "chat", Network: "telegram"})
	var views []AccountView
	_ = json.Unmarshal(call(t, c, "accounts.list", nil), &views)
	views = withoutTracking(views)
	if len(views) != 1 || views[0].Prefs.ContactsSync != "weekly" {
		t.Fatalf("default: %+v", views)
	}
	call(t, c, "account.set_prefs", map[string]any{"account_id": "telegram:1", "contacts_sync": "off"})
	st, err := directory.LoadState(ctx, c.Store, "telegram:1", "telegram")
	if err != nil || st.Mode != "off" {
		t.Fatalf("directory mode: %+v %v", st, err)
	}
}
