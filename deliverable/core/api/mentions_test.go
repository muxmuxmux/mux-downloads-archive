package api

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/bridgeconfig"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"most/core/localmx"
	"most/core/networks"
	"most/core/store"
)

func TestMentionTextUsesExactUTF16SpansAndPreservesReply(t *testing.T) {
	alice := localmx.GhostMXID("slack", "fixture-alice")
	recipients := []mentionRecipient{{mentionCandidate: mentionCandidate{ID: "alice"}, mxid: alice}}
	const text = "🙂 @A<&\n@everyone @B"
	evt, err := mentionTextEvent("!fixture:most.local", text, "$reply", []mentionSpan{
		{ID: "alice", Start: 18, End: 20},
		{ID: "alice", Start: 3, End: 7},
	}, recipients)
	if err != nil {
		t.Fatal(err)
	}
	content := evt.Content.AsMessage()
	if content.Body != text || content.Format != event.FormatHTML || content.GetRelatesTo().GetReplyTo() != "$reply" ||
		content.Mentions.Room || len(content.Mentions.UserIDs) != 1 || content.Mentions.UserIDs[0] != alice ||
		strings.Count(content.FormattedBody, alice.URI().MatrixToURL()) != 2 ||
		!strings.Contains(content.FormattedBody, "@A&lt;&amp;</a><br>@everyone ") {
		t.Fatalf("unexpected mention or reply content: %+v", content)
	}
	for _, bad := range [][]mentionSpan{
		{{ID: "alice", Start: 1, End: 7}},                                  // inside the leading surrogate pair
		{{ID: "alice", Start: 3, End: 8}},                                  // includes a line break
		{{ID: "alice", Start: 4, End: 7}},                                  // no leading at sign
		{{ID: "alice", Start: 3, End: 4}},                                  // empty at sign
		{{ID: "alice", Start: 3, End: 7}, {ID: "alice", Start: 3, End: 7}}, // overlapping
	} {
		if _, err := mentionTextEvent(evt.RoomID, text, "", bad, recipients); !errors.Is(err, errMentionSpan) {
			t.Fatalf("accepted an invalid span %v: %v", bad, err)
		}
	}
	if _, err := mentionTextEvent(evt.RoomID, strings.Repeat("@A ", maxMentionSpans+1), "", make([]mentionSpan, maxMentionSpans+1), recipients); !errors.Is(err, errMentionSpan) {
		t.Fatalf("allowed more than %d spans: %v", maxMentionSpans, err)
	}
}

type mentionTestClient struct {
	bridgev2.NetworkAPI
	caps event.FormattingFeatureMap
	sent chan *event.MessageEventContent
}

func (c mentionTestClient) IsLoggedIn() bool                                  { return true }
func (c mentionTestClient) Disconnect()                                       {}
func (c mentionTestClient) IsThisUser(context.Context, networkid.UserID) bool { return false }
func (c mentionTestClient) GetCapabilities(context.Context, *bridgev2.Portal) *event.RoomFeatures {
	return &event.RoomFeatures{Formatting: c.caps}
}
func (c mentionTestClient) HandleMatrixMessage(_ context.Context, msg *bridgev2.MatrixMessage) (*bridgev2.MatrixMessageResponse, error) {
	c.sent <- msg.Content
	return &bridgev2.MatrixMessageResponse{DB: &database.Message{ID: "fixture-message"}}, nil
}

func putMentionMember(t *testing.T, c *Core, room id.RoomID, member id.UserID, membership event.Membership, name string) {
	t.Helper()
	data, err := json.Marshal(event.MemberEventContent{Membership: membership, Displayname: name})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Store.PutState(c.ctx, &store.StateEvent{RoomID: room.String(), Type: event.StateMember.Type, StateKey: member.String(), Content: data}); err != nil {
		t.Fatal(err)
	}
}

func TestMentionWhatsAppKeepsJoinedLIDAndInvalidatesItsTokenOnLeave(t *testing.T) {
	c, _ := newBareCore(t)
	if _, err := c.Store.DB.ExecContext(c.ctx, `
		CREATE TABLE whatsmeow_lid_map (lid TEXT PRIMARY KEY, pn TEXT);
		INSERT INTO whatsmeow_lid_map (lid, pn) VALUES ('800000000001', '16135550111')`); err != nil {
		t.Fatal(err)
	}
	const network = "whatsapp"
	room := localmx.RoomIDFor(network, networkid.PortalKey{ID: "fixture@g.us", Receiver: "1"})
	convID := groupConversation(t, c, room.String(), "Fixture group")
	conv, err := c.Store.GetConversation(c.ctx, convID)
	if err != nil {
		t.Fatal(err)
	}
	pn, lid := localmx.GhostMXID(network, "16135550111"), localmx.GhostMXID(network, "lid-800000000001")
	putMentionMember(t, c, room, pn, event.MembershipJoin, "Alice Example")
	putMentionMember(t, c, room, lid, event.MembershipJoin, "Alice Example")
	r := &chatRoom{conv: conv}
	first, err := c.joinedMentionRecipients(r)
	if err != nil || len(first) != 1 || first[0].mxid != lid {
		t.Fatalf("expected one native LID mention target: %+v, %v", first, err)
	}
	putMentionMember(t, c, room, lid, event.MembershipLeave, "Alice Example")
	next, err := c.joinedMentionRecipients(r)
	if err != nil || len(next) != 1 || next[0].mxid != pn || next[0].ID == first[0].ID {
		t.Fatalf("joined phone seat must have its own token after the LID leaves: %+v, %v", next, err)
	}
	if _, err := mentionTextEvent(room, "@Alice Example", "", []mentionSpan{{ID: first[0].ID, Start: 0, End: 14}}, next); !errors.Is(err, errMentionUnavailable) {
		t.Fatalf("stale LID mention could redirect to its phone alias: %v", err)
	}
}

func TestMentionCandidatesAndSendUseExactJoinedRoom(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	n, err := networks.Get("slack")
	if err != nil {
		t.Skip("Slack unavailable in this test build")
	}
	network := *n
	network.AdjustBridge = func(cfg *bridgeconfig.BridgeConfig) {
		if n.AdjustBridge != nil {
			n.AdjustBridge(cfg)
		}
		cfg.SplitPortals = false
	}
	c.mu.Lock()
	c.bridges["slack"] = &bridgeHandle{net: &network}
	c.mu.Unlock()
	if err := c.startBridge("slack"); err != nil {
		t.Fatal(err)
	}
	h, err := c.bridge("slack")
	if err != nil {
		t.Fatal(err)
	}
	owner, err := h.br.GetUserByMXID(ctx, localmx.OwnerMXID)
	if err != nil {
		t.Fatal(err)
	}
	caps := event.FormattingFeatureMap{event.FmtUserLink: event.CapLevelFullySupported}
	sent := make(chan *event.MessageEventContent, 4)
	addLogin := func(loginID networkid.UserLoginID) *bridgev2.UserLogin {
		t.Helper()
		login, err := owner.NewLogin(ctx, &database.UserLogin{ID: loginID}, &bridgev2.NewLoginParams{
			LoadUserLogin: func(_ context.Context, login *bridgev2.UserLogin) error {
				login.Client = mentionTestClient{caps: caps, sent: sent}
				return nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		return login
	}
	login := addLogin("fixture-owner")
	other := addLogin("fixture-other")
	account := localmx.AccountID("slack", login.ID)
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: account, Kind: "chat", Network: "slack"}); err != nil {
		t.Fatal(err)
	}
	alice := localmx.GhostMXID("slack", "fixture-alice")
	identity, _, err := c.Store.EnsureIdentity(ctx, "slack", "fixture-alice", alice.String())
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Store.SetIdentityHandle(ctx, identity, "alice_fixture"); err != nil {
		t.Fatal(err)
	}
	if err := c.Store.SetIdentityAvatar(ctx, identity, "mxc://most.local/fixture-avatar"); err != nil {
		t.Fatal(err)
	}
	newRoom := func(key networkid.PortalKey) (int64, id.RoomID) {
		t.Helper()
		p, err := h.br.GetPortalByKey(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		p.MXID = localmx.RoomIDFor("slack", key)
		if err := p.Save(ctx); err != nil {
			t.Fatal(err)
		}
		conv, _, err := c.Store.EnsureConversation(ctx, p.MXID.String(), account, "group")
		if err != nil {
			t.Fatal(err)
		}
		putMentionMember(t, c, p.MXID, localmx.OwnerMXID, event.MembershipJoin, "You")
		putMentionMember(t, c, p.MXID, localmx.GhostMXID("slack", "fixture-alice"), event.MembershipJoin, "Alice Example")
		putMentionMember(t, c, p.MXID, localmx.GhostMXID("slack", "fixture-bob"), event.MembershipInvite, "Bob Example")
		putMentionMember(t, c, p.MXID, localmx.GhostMXID("slack", networkid.UserID(login.ID)), event.MembershipJoin, "Local ghost")
		putMentionMember(t, c, p.MXID, localmx.GhostMXID("signal", "foreign"), event.MembershipJoin, "Wrong bridge")
		return conv, p.MXID
	}
	key := networkid.PortalKey{ID: "fixture-room", Receiver: login.ID}
	conversationID, room := newRoom(key)
	otherRoom, _ := newRoom(networkid.PortalKey{ID: "fixture-second-room", Receiver: login.ID})
	profile, err := c.Store.CreateProfile(ctx, "Work", "", "")
	if err != nil {
		t.Fatal(err)
	}
	candidates := func(conv int64, scope string) []mentionCandidate {
		t.Helper()
		var rows []mentionCandidate
		if err := json.Unmarshal(call(t, c, "channel.mention_candidates", map[string]any{"conversation_id": conv, "profile_id": scope}), &rows); err != nil {
			t.Fatal(err)
		}
		return rows
	}
	if rows := candidates(conversationID, profile.ID); len(rows) != 0 {
		t.Fatalf("out-of-scope profile got candidates: %+v", rows)
	}
	if err := c.Store.SetAccountMember(ctx, profile.ID, account, true); err != nil {
		t.Fatal(err)
	}
	rows := candidates(conversationID, profile.ID)
	if len(rows) != 1 || rows[0].Name != "Alice Example" || rows[0].ID == "" ||
		rows[0].Handle != "alice_fixture" || rows[0].Avatar != "mxc://most.local/fixture-avatar" {
		t.Fatalf("only Alice is joined: %+v", rows)
	}
	selection := []mentionSpan{{ID: rows[0].ID, Start: 0, End: 14}}
	assertRejected := func(conv int64, scope string) {
		t.Helper()
		params := map[string]any{"conversation_id": conv, "profile_id": scope, "text": "@Alice Example", "mentions": selection}
		raw, _ := json.Marshal(map[string]any{"method": "channel.send", "params": params})
		var reply struct {
			OK    bool   `json:"ok"`
			Error string `json:"error"`
		}
		if err := json.Unmarshal(c.Call(raw), &reply); err != nil || reply.OK || reply.Error != errMentionUnavailable.Error() {
			t.Fatalf("mention admitted outside the validated route: %+v, %v", reply, err)
		}
		var items int
		if err := c.Store.DB.QueryRowContext(ctx, "SELECT count(*) FROM most_item WHERE conversation_id=?", conv).Scan(&items); err != nil || items != 0 {
			t.Fatalf("rejected mention was stored: %d, %v", items, err)
		}
	}
	assertRejected(otherRoom, profile.ID)
	assertRejected(conversationID, "missing-profile")
	delete(caps, event.FmtUserLink)
	if rows := candidates(conversationID, profile.ID); len(rows) != 0 {
		t.Fatal("room capability no longer permits mentions")
	}
	assertRejected(conversationID, profile.ID)
	caps[event.FmtUserLink] = event.CapLevelFullySupported
	sharedKey := networkid.PortalKey{ID: "fixture-shared-room"}
	shared, _ := newRoom(sharedKey)
	if rows := candidates(shared, profile.ID); len(rows) != 0 {
		t.Fatal("shared room without an exact user_portal link should be unavailable")
	}
	if err := h.br.DB.UserPortal.Put(ctx, database.UserPortalFor(login.UserLogin, sharedKey)); err != nil {
		t.Fatal(err)
	}
	if rows := candidates(shared, profile.ID); len(rows) != 1 {
		t.Fatal("shared room's exact user_portal was rejected")
	}
	if err := h.br.DB.UserPortal.Put(ctx, database.UserPortalFor(other.UserLogin, sharedKey)); err != nil {
		t.Fatal(err)
	}
	if rows := candidates(shared, profile.ID); len(rows) != 0 {
		t.Fatal("ambiguous shared room must stay unavailable")
	}
	putMentionMember(t, c, room, alice, event.MembershipLeave, "Alice Example")
	assertRejected(conversationID, profile.ID)
	putMentionMember(t, c, room, alice, event.MembershipJoin, "Alice Example")
	call(t, c, "channel.send", map[string]any{"conversation_id": conversationID, "profile_id": profile.ID, "text": "@Alice Example", "mentions": selection})
	select {
	case content := <-sent:
		if content.Mentions == nil || len(content.Mentions.UserIDs) != 1 || content.Mentions.UserIDs[0] != alice {
			t.Fatalf("connector received wrong mention: %+v", content)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("connector received no message")
	}
}
