package people

import (
	"encoding/json"
	"slices"
	"testing"

	"most/core/store"
)

// people.md "Marking yourself": a marked address joins the self, its email counts as sent by the
// user, it is never suggested, and removing the mark restores all of it.
func TestMarkSelf(t *testing.T) {
	f := newFixture(t)
	ctx := f.ctx
	acct := "gmail:alice@example.com"
	if err := f.s.UpsertAccount(ctx, &store.Account{ID: acct, Kind: "email", Network: "gmail", LoginID: "alice@example.com"}); err != nil {
		t.Fatal(err)
	}
	mail := func(addr, name string) int64 {
		id := f.ident("gmail", addr, name, "email:"+addr)
		if err := f.s.AddIdentitySource(ctx, id, acct, "email", "", 0); err != nil {
			t.Fatal(err)
		}
		return id
	}
	me := mail("alice@example.com", "Alice")
	alias := mail("alice.alias@example.com", "Alice Smith")
	bob := mail("bob@example.com", "Bob")
	// A Telegram "Alice Smith" the user chats with: a name suggestion with the alias.
	tg := f.ident("telegram", "555", "Alice Smith")
	dm, _, err := f.s.EnsureConversation(ctx, "!tg", "telegram:1", "dm")
	if err != nil {
		t.Fatal(err)
	}
	if err = f.s.AddConversationIdentity(ctx, dm, tg); err != nil {
		t.Fatal(err)
	}

	// Email from the alias to Bob, not in the sent folder; and a sent message whose Reply-To is
	// another of the user's addresses.
	thread, _, err := f.s.EnsureConversation(ctx, "gmail:t1", acct, "email_thread")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []int64{alias, bob} {
		if err = f.s.AddConversationIdentity(ctx, thread, m); err != nil {
			t.Fatal(err)
		}
	}
	fromAlias := &store.Item{AccountID: acct, ConversationID: thread, Kind: "email", NativeID: "m1", TS: 1, Payload: json.RawMessage(`{}`), SenderIdentityID: &alias}
	if _, err = f.s.InsertItem(ctx, fromAlias, false); err != nil {
		t.Fatal(err)
	}
	sent := &store.Item{AccountID: acct, ConversationID: thread, Kind: "email", NativeID: "m2", TS: 2, FromMe: true, SenderIdentityID: &me,
		Payload: json.RawMessage(`{"reply_to":[{"addr":"Alice.Forward@example.com"}]}`)}
	if _, err = f.s.InsertItem(ctx, sent, false); err != nil {
		t.Fatal(err)
	}
	f.recompute()

	fromMe := func() bool {
		t.Helper()
		var v bool
		if err := f.s.DB.QueryRow(`SELECT from_me FROM most_item WHERE native_id = 'm1'`).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	suggested := func() bool {
		for _, s := range f.e.Suggestions() {
			for _, p := range s.PersonIDs {
				if p == f.personOf(alias) {
					return true
				}
			}
		}
		return false
	}
	if f.person(f.personOf(alias)).IsSelf || fromMe() || !suggested() {
		t.Fatalf("before marking: self %v, from me %v, suggested %v", f.person(f.personOf(alias)).IsSelf, fromMe(), suggested())
	}
	cands, err := f.e.SelfCandidates(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 1 || cands[0].NativeID != "alice.forward@example.com" || cands[0].Messages != 1 {
		t.Fatalf("candidates %+v", cands)
	}

	if _, err = f.e.MarkSelf(ctx, []int64{f.personOf(alias)}, nil); err != nil {
		t.Fatal(err)
	}
	if !f.person(f.personOf(alias)).IsSelf || !fromMe() || suggested() {
		t.Fatalf("after marking: self %v, from me %v, suggested %v", f.person(f.personOf(alias)).IsSelf, fromMe(), suggested())
	}
	if f.person(f.personOf(bob)).IsSelf {
		t.Fatal("bob became self")
	}
	addrs, err := f.e.SelfAddresses(ctx)
	if err != nil {
		t.Fatal(err)
	}
	marked := map[string]bool{}
	for _, a := range addrs {
		marked[a.NativeID] = a.Marked
	}
	if len(addrs) != 2 || marked["alice@example.com"] || !marked["alice.alias@example.com"] {
		t.Fatalf("my addresses %+v", addrs)
	}

	if _, err = f.e.UnmarkSelf(ctx, []int64{alias}); err != nil {
		t.Fatal(err)
	}
	if f.person(f.personOf(alias)).IsSelf || fromMe() || !suggested() {
		t.Fatalf("after unmarking: self %v, from me %v, suggested %v", f.person(f.personOf(alias)).IsSelf, fromMe(), suggested())
	}

	// Not me hides a candidate; This is me on a candidate with no identity yet is kept for later.
	if _, err = f.e.MarkSelfRef(ctx, Ref{"gmail", "alice.forward@example.com"}, SelfNotMine); err != nil {
		t.Fatal(err)
	}
	if cands, _ = f.e.SelfCandidates(ctx); len(cands) != 0 {
		t.Fatalf("dismissed candidate still offered: %+v", cands)
	}

	// This address is mine on one identity of someone else's person splits it off first.
	old := mail("alice.old@example.com", "")
	f.ident("androidcontacts", "acct/bob", "Bob", "email:bob@example.com", "email:alice.old@example.com")
	f.recompute()
	if f.personOf(old) != f.personOf(bob) {
		t.Fatal("the card should group the old address with Bob")
	}
	if _, err = f.e.MarkSelf(ctx, nil, []int64{old}); err != nil {
		t.Fatal(err)
	}
	if f.personOf(old) == f.personOf(bob) || !f.person(f.personOf(old)).IsSelf || f.person(f.personOf(bob)).IsSelf {
		t.Fatalf("split on marking: old %d bob %d", f.personOf(old), f.personOf(bob))
	}
}

// A handle stored with capitals is marked under its lowercased key and still matches; the self
// profile lists its marks, and This isn't me removes them (people.md "Marking yourself").
func TestMarkSelfMixedCaseAndThisIsntMe(t *testing.T) {
	f := newFixture(t)
	ctx := f.ctx
	if err := f.s.UpsertAccount(ctx, &store.Account{ID: "whatsapp:16135550100", Kind: "chat", Network: "whatsapp", LoginID: "16135550100"}); err != nil {
		t.Fatal(err)
	}
	f.ident("whatsapp", "16135550100", "Alice", "phone:+16135550100")
	handle := f.ident("imessage", "Alice.Alias@Example.com", "Alice A", "email:alice.alias@example.com")
	f.recompute()
	if f.person(f.personOf(handle)).IsSelf {
		t.Fatal("self before marking")
	}
	if _, err := f.e.MarkSelf(ctx, []int64{f.personOf(handle)}, nil); err != nil {
		t.Fatal(err)
	}
	d := f.person(f.personOf(handle))
	if !d.IsSelf || len(d.SelfMarked) != 1 || d.SelfMarked[0] != handle {
		t.Fatalf("after marking: self %v, marked %v", d.IsSelf, d.SelfMarked)
	}
	if _, err := f.e.UnmarkSelf(ctx, d.SelfMarked); err != nil {
		t.Fatal(err)
	}
	if d = f.person(f.personOf(handle)); d.IsSelf || len(d.SelfMarked) != 0 {
		t.Fatalf("after This isn't me: self %v, marked %v", d.IsSelf, d.SelfMarked)
	}
}

func TestVerifiedSelfChatsShareThePrimaryMeThread(t *testing.T) {
	f := newFixture(t)
	ctx := f.ctx
	for _, schema := range []string{
		`CREATE TABLE portal (bridge_id TEXT, id TEXT, receiver TEXT, mxid TEXT, parent_id TEXT, metadata TEXT,
			other_user_id TEXT, room_type TEXT, relay_login_id TEXT)`,
		`CREATE TABLE whatsmeow_device (jid TEXT, lid TEXT)`,
		`INSERT INTO whatsmeow_device VALUES ('16135550100:1@s.whatsapp.net', '905550100:1@lid')`,
	} {
		if _, err := f.s.DB.ExecContext(ctx, schema); err != nil {
			t.Fatal(err)
		}
	}
	const waLogin = "16135550100"
	const tgLogin = "1001"
	const signalLogin = "06341175-b1f4-4da3-b4a4-c234bdebc001"
	wa := f.ident("whatsapp", waLogin, "Alice", "phone:+16135550100")
	tg := f.ident("telegram", tgLogin, "Alice")
	f.ident("signal", signalLogin, "Alice")
	lid := f.ident("whatsapp", "lid-905550100", "Alice", "phone:+16135550100")
	bob := f.ident("whatsapp", "16135550101", "Alice", "phone:+16135550101")
	// An address marked "this is me" is preserved as its own identity, but its username alone
	// cannot establish the exact authenticated recipient of an unrelated provider portal.
	alias := f.ident("whatsapp", "lid-999999999", "Alice")
	dm := func(network, login, route, mxid, kind, receiver string, members ...int64) int64 {
		t.Helper()
		account := network + ":" + login
		if err := f.s.UpsertAccount(ctx, &store.Account{ID: account, Network: network, BridgeID: network, LoginID: login, Kind: "chat"}); err != nil {
			t.Fatal(err)
		}
		id, _, err := f.s.EnsureConversation(ctx, mxid, account, kind)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.s.DB.ExecContext(ctx, `INSERT INTO portal (bridge_id,id,receiver,mxid,other_user_id,room_type) VALUES (?,?,?,?,?,?)`,
			network, route, receiver, mxid, route, kind); err != nil {
			t.Fatal(err)
		}
		for _, member := range members {
			if err = f.s.AddConversationIdentity(ctx, id, member); err != nil {
				t.Fatal(err)
			}
		}
		if _, err = f.s.InsertItem(ctx, &store.Item{AccountID: account, ConversationID: id, NativeID: "$" + mxid, Kind: "message", FromMe: true, TS: id, Summary: "Note"}, false); err != nil {
			t.Fatal(err)
		}
		return id
	}
	whatsapp := dm("whatsapp", waLogin, "905550100@lid", "!whatsapp-self", "dm", waLogin, lid)
	telegram := dm("telegram", tgLogin, "user:"+tgLogin, "!telegram-self", "dm", tgLogin)
	signal := dm("signal", signalLogin, signalLogin, "!signal-self", "dm", signalLogin)
	other := dm("whatsapp", waLogin, "16135550101@s.whatsapp.net", "!other", "dm", waLogin, bob)
	group := dm("telegram", tgLogin, "chat:812", "!group", "group", tgLogin, tg, bob)
	unknown := dm("telegram", tgLogin, "user:999", "!unknown", "dm", tgLogin)
	wrongReceiver := dm("telegram", tgLogin, "user:"+tgLogin, "!wrong-account", "dm", "2002")
	unverifiedAlias := dm("whatsapp", waLogin, "999999999@lid", "!unverified-alias", "dm", waLogin, alias)
	f.recompute()
	if _, err := f.e.MarkSelf(ctx, nil, []int64{alias}); err != nil {
		t.Fatal(err)
	}
	selfIDs, err := f.s.SelfPersonIDs(ctx)
	if err != nil || len(selfIDs) != 1 {
		t.Fatalf("expected one canonical self person: %v %v", selfIDs, err)
	}
	primary := selfIDs[0]
	if f.personOf(wa) != primary || f.personOf(tg) != primary || f.personOf(alias) != primary {
		t.Fatal("login and marked identity groups did not join the canonical self")
	}
	hub, err := f.s.ListThreads(ctx, store.HubFilter{})
	if err != nil {
		t.Fatal(err)
	}
	var me *store.Thread
	for _, thread := range hub {
		if thread.Title == "Me" {
			if me != nil {
				t.Fatal("more than one Me row")
			}
			me = thread
		}
	}
	if me == nil || me.PersonID == nil || *me.PersonID != primary || len(me.ConversationIDs) != 3 {
		t.Fatalf("unexpected Me thread: %+v", me)
	}
	channels := f.person(primary).Channels
	if len(channels) != 3 {
		t.Fatalf("Me has %d known channels", len(channels))
	}
	routes := map[int64]string{whatsapp: "whatsapp:" + waLogin, telegram: "telegram:" + tgLogin, signal: "signal:" + signalLogin}
	for _, channel := range channels {
		if routes[channel.ID] != channel.AccountID {
			t.Fatalf("channel escaped its original account: %+v", channel)
		}
	}
	for id, expected := range map[int64]string{other: ThreadPerson, group: ThreadGroup, unknown: ThreadStandalone,
		wrongReceiver: ThreadStandalone, unverifiedAlias: ThreadStandalone} {
		conv, err := f.s.GetConversation(ctx, id)
		if err != nil || conv == nil || conv.ThreadKind != expected || (conv.ThreadPersonID != nil && *conv.ThreadPersonID == primary) {
			t.Fatalf("unverified or other people's room joined Me: %+v, %v", conv, err)
		}
	}
	timeline, err := f.s.PersonTimeline(ctx, primary, store.TimelineQuery{Networks: []string{"telegram"}})
	if err != nil || len(timeline) != 1 || timeline[0].Item.ConversationID != telegram {
		t.Fatalf("filtered Me history: %+v, %v", timeline, err)
	}
}

func TestCanonicalSelfUpgradeConsolidatesLegacyNearbyMarks(t *testing.T) {
	f := newFixture(t)
	login := f.ident("telegram", "1001", "Alice Example")
	if _, err := Resolve(f.ctx, f.s, login); err != nil {
		t.Fatal(err)
	}
	localSend := f.ident("localsend", "example-fingerprint", "Example Work Desktop Device")
	kde := f.ident("kdeconnect", "example-device", "Example laptop")
	f.recompute()
	canonical, oldLocalSend, oldKDE := f.personOf(login), f.personOf(localSend), f.personOf(kde)
	if err := f.s.UpsertAccount(f.ctx, &store.Account{ID: "telegram:1001", Network: "telegram", LoginID: "1001", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.DB.ExecContext(f.ctx, "UPDATE most_person SET is_self = 1 WHERE id IN (?, ?, ?)", canonical, oldLocalSend, oldKDE); err != nil {
		t.Fatal(err)
	}
	if err := f.e.setSelfState(f.ctx, []Ref{{Network: "localsend", NativeID: "example-fingerprint"},
		{Network: "kdeconnect", NativeID: "example-device"}}, SelfMine); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		f.recompute()
		ids, err := f.s.SelfPersonIDs(f.ctx)
		if err != nil || len(ids) != 1 || ids[0] != canonical ||
			f.personOf(localSend) != canonical || f.personOf(kde) != canonical || f.person(canonical).DisplayName != "Alice Example" {
			t.Fatalf("canonical self %d, got %v (%v)", canonical, ids, err)
		}
	}
	if _, err := f.e.UnmarkSelf(f.ctx, []int64{localSend}); err != nil {
		t.Fatal(err)
	}
	if f.personOf(localSend) == canonical || f.personOf(kde) != canonical || f.personOf(login) != canonical {
		t.Fatal("unmark should remove only the selected device from the canonical self")
	}
}

func TestMarkedNearbyDevicesJoinAndLeaveTheMeThread(t *testing.T) {
	f := newFixture(t)
	type deviceChat struct {
		identity, conversation int64
		account, native        string
	}
	add := func(network, login, identity, target string) deviceChat {
		t.Helper()
		account := network + ":" + login
		if err := f.s.UpsertAccount(f.ctx, &store.Account{ID: account, Network: network, LoginID: login, Kind: "chat"}); err != nil {
			t.Fatal(err)
		}
		id := f.ident(network, identity, "Example "+network)
		native := account + "/dev/" + target
		conversation, _, err := f.s.EnsureConversation(f.ctx, native, account, "dm")
		if err != nil {
			t.Fatal(err)
		}
		if err := f.s.AddConversationIdentity(f.ctx, conversation, id); err != nil {
			t.Fatal(err)
		}
		if _, err := f.s.InsertItem(f.ctx, &store.Item{
			AccountID: account, ConversationID: conversation, NativeID: native + "/item", Kind: "message",
			TS: conversation, Summary: "A sample item",
		}, false); err != nil {
			t.Fatal(err)
		}
		return deviceChat{id, conversation, account, native}
	}
	kde := add("kdeconnect", "phone", "example-laptop/fingerprint", "example-laptop")
	localSend := add("localsend", "phone", "EXAMPLE-DESKTOP", "EXAMPLE-DESKTOP")
	wrong := add("localsend", "phone", "EXAMPLE-OTHER", "WRONG-PEER")
	f.recompute()

	check := func(selfID int64, devices ...deviceChat) {
		t.Helper()
		hub, err := f.s.ListThreads(f.ctx, store.HubFilter{})
		if err != nil {
			t.Fatal(err)
		}
		var me *store.Thread
		for _, row := range hub {
			if row.Title == "Me" {
				if me != nil {
					t.Fatal("more than one Me row")
				}
				me = row
			}
		}
		if len(devices) == 0 {
			if me != nil {
				t.Fatalf("unexpected Me row: %+v", me)
			}
			return
		}
		if me == nil || me.PersonID == nil || *me.PersonID != selfID || len(me.ConversationIDs) != len(devices) {
			t.Fatalf("incorrect Me row: %+v", me)
		}
		channels, _, err := f.s.PersonConversations(f.ctx, selfID)
		if err != nil || len(channels) != len(devices) {
			t.Fatalf("incorrect send channels: %+v, %v", channels, err)
		}
		timeline, err := f.s.PersonTimeline(f.ctx, selfID, store.TimelineQuery{})
		if err != nil || len(timeline) != len(devices) {
			t.Fatalf("incorrect Me timeline: %+v, %v", timeline, err)
		}
		for _, device := range devices {
			if !slices.Contains(me.ConversationIDs, device.conversation) ||
				!slices.ContainsFunc(channels, func(c *store.Conversation) bool {
					return c.ID == device.conversation && c.AccountID == device.account && c.NativeID == device.native
				}) || !slices.ContainsFunc(timeline, func(entry *store.TimelineEntry) bool {
				return entry.Item != nil && entry.Item.ConversationID == device.conversation && entry.Item.AccountID == device.account
			}) {
				t.Fatalf("Me lost a device's original conversation, route, or history: %+v", device)
			}
		}
	}
	check(0)
	if _, err := f.e.MarkSelf(f.ctx, nil, []int64{kde.identity, localSend.identity, wrong.identity}); err != nil {
		t.Fatal(err)
	}
	selfID := f.personOf(kde.identity)
	check(selfID, kde, localSend)
	if _, err := f.e.UnmarkSelf(f.ctx, []int64{kde.identity}); err != nil {
		t.Fatal(err)
	}
	check(selfID, localSend)
	restored, err := f.s.GetConversation(f.ctx, kde.conversation)
	if err != nil || restored == nil || restored.ThreadPersonID == nil ||
		*restored.ThreadPersonID != f.personOf(kde.identity) || *restored.ThreadPersonID == selfID {
		t.Fatalf("unmarked device did not return to its own thread: %+v, %v", restored, err)
	}
	if _, err := f.e.UnmarkSelf(f.ctx, []int64{localSend.identity}); err != nil {
		t.Fatal(err)
	}
	check(0)
}
