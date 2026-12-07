package api

import (
	"encoding/json"
	"strings"
	"testing"

	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"most/core/localmx"
	"most/core/store"
)

type groupSuggestionFixture struct {
	c       *Core
	profile string
}

func newGroupSuggestionFixture(t *testing.T) groupSuggestionFixture {
	t.Helper()
	c, _ := newBareCore(t)
	if _, err := c.Store.DB.ExecContext(c.ctx, `CREATE TABLE IF NOT EXISTS portal (
		bridge_id TEXT, id TEXT, receiver TEXT, mxid TEXT, parent_id TEXT,
		room_type TEXT, user_blocked BOOL, message_request BOOL, metadata TEXT
	)`); err != nil {
		t.Fatal(err)
	}
	profile, err := c.Store.CreateProfile(c.ctx, "Work", "", "")
	if err != nil {
		t.Fatal(err)
	}
	f := groupSuggestionFixture{c: c, profile: profile.ID}
	f.account(t, "matrix:@owner:example.com", true)
	return f
}

func (f groupSuggestionFixture) account(t *testing.T, account string, scoped bool) {
	t.Helper()
	network, _, _ := strings.Cut(account, ":")
	if err := f.c.Store.UpsertAccount(f.c.ctx, &store.Account{ID: account, Network: network, Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	if scoped {
		if err := f.c.Store.SetAccountMember(f.c.ctx, f.profile, account, true); err != nil {
			t.Fatal(err)
		}
	}
}

func (f groupSuggestionFixture) seat(t *testing.T, network, native string, person int64) (id.UserID, int64) {
	t.Helper()
	mxid := localmx.GhostMXID(network, networkid.UserID(native))
	identity, _, err := f.c.Store.EnsureIdentity(f.c.ctx, network, native, mxid.String())
	if err != nil {
		t.Fatal(err)
	}
	if person == 0 {
		if err = f.c.Store.DB.QueryRowContext(f.c.ctx, `INSERT INTO most_person (display_name, is_self)
			VALUES ('Example member', 0) RETURNING id`).Scan(&person); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = f.c.Store.DB.ExecContext(f.c.ctx, `INSERT INTO most_person_identity (person_id, identity_id, source)
		VALUES (?, ?, 'manual')`, person, identity); err != nil {
		t.Fatal(err)
	}
	return mxid, person
}

func (f groupSuggestionFixture) member(t *testing.T, room string, seat id.UserID, membership event.Membership) {
	t.Helper()
	raw, err := json.Marshal(event.MemberEventContent{Membership: membership})
	if err != nil {
		t.Fatal(err)
	}
	err = f.c.Store.PutState(f.c.ctx, &store.StateEvent{RoomID: room, Type: event.StateMember.Type, StateKey: seat.String(), Content: raw})
	if err != nil {
		t.Fatal(err)
	}
}

func (f groupSuggestionFixture) room(t *testing.T, account, portal, receiver string, owner event.Membership, seats ...id.UserID) (int64, string) {
	t.Helper()
	network, login, _ := strings.Cut(account, ":")
	if network == "matrix" {
		portal, receiver = "!"+portal+":example.com", login
	}
	key := networkid.PortalKey{ID: networkid.PortalID(portal), Receiver: networkid.UserLoginID(receiver)}
	native := localmx.RoomIDFor(network, key).String()
	conv, _, err := f.c.Store.EnsureConversation(f.c.ctx, native, account, "group")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.c.Store.DB.ExecContext(f.c.ctx, `INSERT INTO portal VALUES (?, ?, ?, ?, '', '', false, false, '{"last_sync":1}')`,
		network, portal, receiver, native); err != nil {
		t.Fatal(err)
	}
	if err = f.c.Store.SetConversationTitle(f.c.ctx, conv, "Same label"); err != nil {
		t.Fatal(err)
	}
	if owner != "" {
		f.member(t, native, localmx.OwnerMXID, owner)
	}
	for _, seat := range seats {
		f.member(t, native, seat, event.MembershipJoin)
	}
	if owner == event.MembershipJoin {
		f.proof(t, native, seats...)
	}
	return conv, native
}

func (f groupSuggestionFixture) proof(t *testing.T, room string, seats ...id.UserID) {
	t.Helper()
	network, key, ok := localmx.ParseRoomID(id.RoomID(room))
	if !ok {
		t.Fatal("fixture room ID could not be decoded")
	}
	var peers []string
	for _, seat := range seats {
		native, _ := localmx.ParseGhostMXID(network, seat)
		peers = append(peers, string(native))
	}
	local := &localmx.Connector{Store: f.c.Store}
	if err := local.SetGroupRosterProof(f.c.ctx, network, key, peers); err != nil {
		t.Fatal(err)
	}
}

func (f groupSuggestionFixture) pairs(t *testing.T, profile string) map[[2]int64]*GroupSuggestionView {
	t.Helper()
	var views []*GroupSuggestionView
	if err := json.Unmarshal(call(t, f.c, "groups.suggestions", map[string]string{"profile_id": profile}), &views); err != nil {
		t.Fatal(err)
	}
	result := map[[2]int64]*GroupSuggestionView{}
	for _, view := range views {
		if len(view.Conversations) != 2 {
			t.Fatalf("invalid pair: %+v", view)
		}
		result[[2]int64{view.Conversations[0].ID, view.Conversations[1].ID}] = view
	}
	return result
}

func TestGroupMergeSuggestionsVerifiedScopedSameNetwork(t *testing.T) {
	f := newGroupSuggestionFixture(t)
	f.account(t, "matrix:@other:example.com", false)
	alice, _ := f.seat(t, "matrix", "@alice:example.com", 0)
	bob, bobPerson := f.seat(t, "matrix", "@bob:example.com", 0)
	charlie, _ := f.seat(t, "matrix", "@charlie:example.com", 0)
	otherBob, _ := f.seat(t, "matrix", "@bob-alt:example.com", bobPerson)
	makeRoom := func(key string, owner event.Membership, seats ...id.UserID) (int64, string) {
		t.Helper()
		return f.room(t, "matrix:@owner:example.com", "space:"+key, "", owner, seats...)
	}
	a, _ := makeRoom("fixture-a", event.MembershipJoin, alice, bob)
	b, nativeB := makeRoom("fixture-b", event.MembershipJoin, alice, bob)
	_, _ = makeRoom("fixture-mismatch", event.MembershipJoin, alice, charlie)
	_, _ = makeRoom("fixture-duplicate-seat", event.MembershipJoin, alice, bob, otherBob)
	_, _ = makeRoom("fixture-unknown", event.MembershipJoin, alice, bob, "@anything:most.local")
	_, _ = makeRoom("fixture-partial", "", alice, bob)
	_, noProof := makeRoom("fixture-no-proof", event.MembershipJoin, alice, bob)
	f.proof(t, noProof)
	f.account(t, "googlechat:333", true)
	googleAlice, _ := f.seat(t, "googlechat", "101", 0)
	googleBob, _ := f.seat(t, "googlechat", "102", 0)
	f.room(t, "googlechat:333", "space:fixture-googlechat-one", "", event.MembershipJoin, googleAlice, googleBob)
	f.room(t, "googlechat:333", "space:fixture-googlechat-two", "", event.MembershipJoin, googleAlice, googleBob)
	_, _ = makeRoom("fixture-departed", event.MembershipLeave, alice, bob)
	_, blocked := makeRoom("fixture-blocked", event.MembershipJoin, alice, bob)
	archive, _ := makeRoom("fixture-archived", event.MembershipJoin, alice, bob)
	if _, err := f.c.Store.DB.ExecContext(f.c.ctx, `UPDATE portal SET user_blocked = true WHERE mxid = ?`, blocked); err != nil {
		t.Fatal(err)
	}
	if err := f.c.Store.ArchiveThreadAt(f.c.ctx, store.ConversationThreadID(archive), 1); err != nil {
		t.Fatal(err)
	}
	_, _ = f.room(t, "matrix:@other:example.com", "space:outside", "", event.MembershipJoin, alice, bob)
	pairs := f.pairs(t, f.profile)
	pair := pairs[[2]int64{a, b}]
	if len(pairs) != 1 || pair == nil || !pair.ExactRoster || pair.MemberCount != 2 {
		t.Fatalf("wrong scoped group candidates: %+v", pairs)
	}
	if f.pairs(t, store.EverythingProfile)[[2]int64{a, b}].ID == pair.ID {
		t.Fatal("review ID was reused across profiles")
	}

	f.member(t, nativeB, bob, event.MembershipLeave)
	f.member(t, nativeB, otherBob, event.MembershipJoin)
	if f.pairs(t, f.profile)[[2]int64{a, b}] != nil {
		t.Fatal("changed joined state was accepted with stale provider evidence")
	}
	f.proof(t, nativeB, alice, otherBob)
	newPair := f.pairs(t, f.profile)[[2]int64{a, b}]
	if newPair == nil || newPair.ID == pair.ID {
		t.Fatal("a new provider seat reused the old review")
	}
	if msg := callErr(f.c, "groups.accept", map[string]string{"profile_id": f.profile, "suggestion_id": pair.ID}); !strings.Contains(msg, "review") {
		t.Fatalf("stale review should fail: %q", msg)
	}
	if msg := callErr(f.c, "groups.accept", map[string]string{"profile_id": store.EverythingProfile, "suggestion_id": newPair.ID}); !strings.Contains(msg, "review") {
		t.Fatalf("cross-profile review should fail: %q", msg)
	}
}

func TestGroupMergeSuggestionsKeepsDismissedPairApartAcrossThirdRoom(t *testing.T) {
	f := newGroupSuggestionFixture(t)
	alice, _ := f.seat(t, "matrix", "@alice:example.com", 0)
	bob, _ := f.seat(t, "matrix", "@bob:example.com", 0)
	a, _ := f.room(t, "matrix:@owner:example.com", "space:a", "", event.MembershipJoin, alice, bob)
	b, _ := f.room(t, "matrix:@owner:example.com", "space:b", "", event.MembershipJoin, alice, bob)
	c, _ := f.room(t, "matrix:@owner:example.com", "space:c", "", event.MembershipJoin, alice, bob)
	ab, ac, bc := [2]int64{a, b}, [2]int64{a, c}, [2]int64{b, c}
	pairs := f.pairs(t, f.profile)
	if len(pairs) != 3 {
		t.Fatalf("expected all exact pairs, got %+v", pairs)
	}
	call(t, f.c, "groups.dismiss", map[string]string{"profile_id": f.profile, "suggestion_id": pairs[ab].ID})
	pairs = f.pairs(t, f.profile)
	if len(pairs) != 2 || pairs[ab] != nil || pairs[ac] == nil || pairs[bc] == nil {
		t.Fatalf("wrong pairs after dismissal: %+v", pairs)
	}
	req := groupSuggestionReview{ProfileID: f.profile, ConversationIDs: []int64{a, b, c}, SuggestionIDs: []string{pairs[ac].ID, pairs[bc].ID}}
	if msg := callErr(f.c, "groups.merge_suggestions", req); !strings.Contains(msg, "review") {
		t.Fatalf("exact review used transitive evidence: %q", msg)
	}
	req.ConversationIDs, req.SuggestionIDs, req.DismissIDs = []int64{b, c}, []string{pairs[bc].ID}, []string{pairs[ac].ID}
	var merged struct {
		ConversationID int64 `json:"conversation_id"`
	}
	if err := json.Unmarshal(call(t, f.c, "groups.merge_suggestions", req), &merged); err != nil || merged.ConversationID != b {
		t.Fatalf("valid exact review did not merge: %+v %v", merged, err)
	}
	if pairs = f.pairs(t, f.profile); len(pairs) != 0 {
		t.Fatalf("linked group resurrected a dismissed pair: %+v", pairs)
	}
}

func TestGroupMergeSuggestionRejectsTwoViewsOfTheSameProviderRoom(t *testing.T) {
	f := newGroupSuggestionFixture(t)
	f.account(t, "matrix:@other:example.com", true)
	alice, _ := f.seat(t, "matrix", "@alice:example.com", 0)
	bob, _ := f.seat(t, "matrix", "@bob:example.com", 0)
	f.room(t, "matrix:@owner:example.com", "same-room", "", event.MembershipJoin, alice, bob)
	f.room(t, "matrix:@other:example.com", "same-room", "", event.MembershipJoin, alice, bob)
	if pairs := f.pairs(t, f.profile); len(pairs) != 0 {
		t.Fatalf("the same provider room suggested for linking to itself: %+v", pairs)
	}
}

func TestGroupMergeSuggestionsWhatsAppAliasProof(t *testing.T) {
	f := newGroupSuggestionFixture(t)
	const owner = "16135550100"
	f.account(t, "whatsapp:"+owner, true)
	ctx := f.c.ctx
	for _, stmt := range []string{
		`CREATE TABLE whatsmeow_lid_map (lid TEXT PRIMARY KEY, pn TEXT UNIQUE NOT NULL)`,
		`INSERT INTO whatsmeow_lid_map VALUES ('9001','16135550101')`,
		`CREATE TABLE whatsmeow_device (jid TEXT, lid TEXT)`,
		`INSERT INTO whatsmeow_device VALUES ('16135550100:1@s.whatsapp.net', NULL)`,
	} {
		if _, err := f.c.Store.DB.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	alice, alicePerson := f.seat(t, "whatsapp", "16135550101", 0)
	aliceLID, _ := f.seat(t, "whatsapp", "lid-9001", alicePerson)
	bob, _ := f.seat(t, "whatsapp", "16135550102", 0)
	a, nativeA := f.room(t, "whatsapp:"+owner, "111@g.us", owner, event.MembershipJoin, alice, aliceLID, bob)
	f.proof(t, nativeA, alice, bob)
	b, nativeB := f.room(t, "whatsapp:"+owner, "222@g.us", owner, event.MembershipJoin, aliceLID, bob)
	f.proof(t, nativeB, alice, bob)
	pairs := f.pairs(t, f.profile)
	if pair := pairs[[2]int64{a, b}]; len(pairs) != 1 || pair == nil || !pair.ExactRoster || pair.MemberCount != 2 {
		t.Fatalf("verified alias appeared as another seat: %+v", pairs)
	}
	f.proof(t, nativeB)
	if pairs = f.pairs(t, f.profile); len(pairs) != 0 {
		t.Fatalf("invalidated WhatsApp evidence still suggested: %+v", pairs)
	}
}

func TestGroupMergeSuggestionsPossibleBindsExactReviewedRoomSet(t *testing.T) {
	f := newGroupSuggestionFixture(t)
	f.account(t, "whatsapp:16135550100", true)
	f.account(t, "messenger:99", true)
	f.account(t, "signal:100", true)
	memberIDs := map[string][]int64{}
	for _, network := range []string{"whatsapp", "messenger", "signal"} {
		for _, peer := range []string{"16135550101", "16135550102"} {
			key := localmx.GhostMXID(network, networkid.UserID(peer))
			ident, _, err := f.c.Store.EnsureIdentity(f.c.ctx, network, peer, key.String())
			if err != nil {
				t.Fatal(err)
			}
			memberIDs[network] = append(memberIDs[network], ident)
		}
	}
	makeRoom := func(network, account, native string) int64 {
		t.Helper()
		conversation, _, err := f.c.Store.EnsureConversation(f.c.ctx, native, account, "group")
		if err != nil {
			t.Fatal(err)
		}
		for _, ident := range memberIDs[network] {
			if err := f.c.Store.AddConversationIdentity(f.c.ctx, conversation, ident); err != nil {
				t.Fatal(err)
			}
		}
		return conversation
	}
	a := makeRoom("whatsapp", "whatsapp:16135550100", "!fixture-a:example.com")
	b := makeRoom("messenger", "messenger:99", "!fixture-b:example.com")
	c := makeRoom("signal", "signal:100", "!fixture-c:example.com")
	for i := 0; i < 2; i++ {
		if _, _, err := f.c.people.Merge(f.c.ctx, nil, []int64{memberIDs["whatsapp"][i], memberIDs["messenger"][i], memberIDs["signal"][i]}); err != nil {
			t.Fatal(err)
		}
	}
	pairs := f.pairs(t, f.profile)
	review := pairs[[2]int64{a, b}]
	if review == nil || review.ExactRoster || review.Reason != "Same saved contacts" {
		t.Fatalf("legacy possible pair lost or mistaken for exact: %+v", pairs)
	}
	alice, _ := f.seat(t, "matrix", "@alice:example.com", 0)
	bob, _ := f.seat(t, "matrix", "@bob:example.com", 0)
	x, _ := f.room(t, "matrix:@owner:example.com", "verified-x", "", event.MembershipJoin, alice, bob)
	y, _ := f.room(t, "matrix:@owner:example.com", "verified-y", "", event.MembershipJoin, alice, bob)
	verifiedPair := [2]int64{x, y}

	set := func(includePossible bool) {
		t.Helper()
		want := store.SuggestionSettings{PeopleMode: store.PeopleSuggestionsStandard, IncludePossibleGroups: includePossible}
		var got store.SuggestionSettings
		if err := json.Unmarshal(call(t, f.c, "people.set_suggestion_settings", want), &got); err != nil || got != want {
			t.Fatalf("settings save mismatch: %+v, %v", got, err)
		}
		if err := json.Unmarshal(call(t, f.c, "people.suggestion_settings", nil), &got); err != nil || got != want {
			t.Fatalf("settings read mismatch: %+v, %v", got, err)
		}
	}
	set(false)
	if got := f.pairs(t, f.profile); len(got) != 1 || got[verifiedPair] == nil || !got[verifiedPair].ExactRoster {
		t.Fatalf("Possible toggle removed verified matches or retained a possible one: %+v", got)
	}
	if msg := callErr(f.c, "groups.accept", map[string]string{"profile_id": f.profile, "suggestion_id": review.ID}); !strings.Contains(msg, "review") {
		t.Fatalf("a disabled possible suggestion was accepted: %q", msg)
	}
	set(true)
	if _, err := f.c.Store.DB.ExecContext(f.c.ctx, `DELETE FROM most_conversation_identity
		WHERE conversation_id = ? AND identity_id = ?`, b, memberIDs["messenger"][0]); err != nil {
		t.Fatal(err)
	}
	var refreshed map[string]bool
	if err := json.Unmarshal(call(t, f.c, "people.recalculate_suggestions", map[string]string{"profile_id": f.profile}), &refreshed); err != nil || !refreshed["ok"] {
		t.Fatalf("force recalculate did not complete: %v, %v", refreshed, err)
	}
	if got := f.pairs(t, f.profile); got[[2]int64{a, b}] != nil || got[verifiedPair] == nil {
		t.Fatalf("refresh did not use current saved group membership: %+v", got)
	}
	if err := f.c.Store.AddConversationIdentity(f.c.ctx, b, memberIDs["messenger"][0]); err != nil {
		t.Fatal(err)
	}

	call(t, f.c, "groups.merge", map[string]any{"conversation_ids": []int64{a, c}})
	pairs = f.pairs(t, f.profile)
	afterLink := pairs[[2]int64{a, b}]
	if afterLink == nil || afterLink.ID == review.ID {
		t.Fatalf("same review key silently included another room: %+v", pairs)
	}
	if msg := callErr(f.c, "groups.accept", map[string]string{"profile_id": f.profile, "suggestion_id": review.ID}); !strings.Contains(msg, "review") {
		t.Fatalf("stale possible review should fail: %q", msg)
	}
}
