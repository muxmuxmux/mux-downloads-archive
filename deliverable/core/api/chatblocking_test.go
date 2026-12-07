package api

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"

	"most/core/localmx"
	"most/core/networks"
	"most/core/store"
)

type blockingTestClient struct {
	bridgev2.NetworkAPI
	calls []*bridgev2.MatrixBlockUser
	err   error
}

func (*blockingTestClient) IsLoggedIn() bool { return true }
func (*blockingTestClient) Disconnect()      {}
func (*blockingTestClient) IsThisUser(_ context.Context, userID networkid.UserID) bool {
	return userID == "fixture-owner"
}
func (*blockingTestClient) GetCapabilities(context.Context, *bridgev2.Portal) *event.RoomFeatures {
	return &event.RoomFeatures{}
}
func (c *blockingTestClient) HandleMatrixBlockUser(_ context.Context, msg *bridgev2.MatrixBlockUser) error {
	c.calls = append(c.calls, msg)
	return c.err
}

func TestChatBlockingUsesExactAccountAndProviderResult(t *testing.T) {
	for _, network := range []string{"gmessages", "telegram", "whatsapp", "signal", "messenger", "instagram", "line", "discord", "x", "xmpp"} {
		t.Run(network, func(t *testing.T) { testChatBlockingNetwork(t, network) })
	}
}

func testChatBlockingNetwork(t *testing.T, network string) {
	t.Helper()
	c, _ := newBareCore(t)
	ctx := c.ctx
	n, err := networks.Get(network)
	if err != nil {
		t.Skipf("%s unavailable in this test build", network)
	}
	c.mu.Lock()
	c.settings.Telegram.APIID, c.settings.Telegram.APIHash = 1, "fictional-api-hash"
	c.bridges[network] = &bridgeHandle{net: n}
	c.mu.Unlock()
	if err := c.startBridge(network); err != nil {
		t.Fatal(err)
	}
	h, err := c.bridge(network)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := h.br.GetUserByMXID(ctx, localmx.OwnerMXID)
	if err != nil {
		t.Fatal(err)
	}
	addLogin := func(loginID networkid.UserLoginID, client *blockingTestClient) string {
		t.Helper()
		_, err := owner.NewLogin(ctx, &database.UserLogin{ID: loginID}, &bridgev2.NewLoginParams{
			LoadUserLogin: func(_ context.Context, login *bridgev2.UserLogin) error {
				login.Client = client
				return nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		account := localmx.AccountID(network, loginID)
		if err := c.Store.UpsertAccount(ctx, &store.Account{ID: account, Kind: "chat", Network: network,
			BridgeID: network, LoginID: string(loginID), State: "CONNECTED"}); err != nil {
			t.Fatal(err)
		}
		return account
	}
	client, other := &blockingTestClient{}, &blockingTestClient{}
	account := addLogin("fixture-owner", client)
	addLogin("fixture-other", other)

	newRoom := func(native string, loginID networkid.UserLoginID, recipient networkid.UserID, kind database.RoomType) (int64, *bridgev2.Portal) {
		t.Helper()
		key := networkid.PortalKey{ID: networkid.PortalID(native), Receiver: loginID}
		row := &database.Portal{BridgeID: h.br.ID, PortalKey: key, MXID: localmx.RoomIDFor(network, key),
			OtherUserID: recipient, RoomType: kind}
		if err := h.br.DB.Portal.Insert(ctx, row); err != nil {
			t.Fatal(err)
		}
		portal, err := h.br.GetExistingPortalByKey(ctx, key)
		if err != nil || portal == nil {
			t.Fatalf("setting up test portal: %v", err)
		}
		conv, _, err := c.Store.EnsureConversation(ctx, portal.MXID.String(), account, "dm")
		if err != nil {
			t.Fatal(err)
		}
		return conv, portal
	}
	conversation, portal := newRoom("fixture-target", "fixture-owner", "fixture-alice", database.RoomTypeDM)
	wrongReceiver, _ := newRoom("fixture-wrong-account", "fixture-other", "fixture-alice", database.RoomTypeDM)
	self, _ := newRoom("fixture-self", "fixture-owner", "fixture-owner", database.RoomTypeDM)
	group, _ := newRoom("fixture-group", "fixture-owner", "fixture-alice", database.RoomTypeGroupDM)
	profile, err := c.Store.CreateProfile(ctx, "Work", "", "")
	if err != nil {
		t.Fatal(err)
	}
	invoke := func(id int64, scope, action string) string {
		return callErr(c, "chat.blocking", map[string]any{"conversation_id": id, "profile_id": scope, "action": action})
	}
	for _, id := range []int64{wrongReceiver, self, group} {
		if got := invoke(id, store.EverythingProfile, "block"); got != errChatBlockingUnavailable.Error() {
			t.Fatalf("an invalid target should be unavailable, got %q", got)
		}
	}
	if got := invoke(conversation, profile.ID, "block"); got != errChatBlockingUnavailable.Error() {
		t.Fatalf("an account outside the profile should be unavailable, got %q", got)
	}
	if got := invoke(conversation, "", "block"); got != errChatBlockingUnavailable.Error() {
		t.Fatalf("a missing scope should be unavailable, got %q", got)
	}
	if err := c.Store.SetAccountMember(ctx, profile.ID, account, true); err != nil {
		t.Fatal(err)
	}
	features := func() Features {
		t.Helper()
		var f Features
		if err := json.Unmarshal(call(t, c, "channel.features", map[string]any{"conversation_id": conversation}), &f); err != nil {
			t.Fatal(err)
		}
		return f
	}
	_, reportCap, _, _ := networks.PersonCaps(network)
	report := reportCap.Supported
	if f := features(); !f.NetworkBlock || f.NetworkBlocked || f.NetworkBlockReportSpam != report {
		t.Fatalf("wrong moderation features: %+v", f)
	}
	action := "block"
	if report {
		action = "block_report_spam"
	} else if got := invoke(conversation, profile.ID, "block_report_spam"); got == "" {
		t.Fatal("provider report was accepted without support")
	}
	if got := invoke(conversation, profile.ID, "report"); got != "unsupported chat blocking action" {
		t.Fatalf("report-only must be unsupported: %q", got)
	}
	if _, err := c.Store.SetAccountState(ctx, account, "DISCONNECTED", "", "", ""); err != nil {
		t.Fatal(err)
	}
	if got := invoke(conversation, profile.ID, action); got != errChatBlockingUnavailable.Error() || features().NetworkBlock {
		t.Fatalf("disconnected account still offered blocking: %q", got)
	}
	if _, err := c.Store.SetAccountState(ctx, account, "CONNECTED", "", "", ""); err != nil {
		t.Fatal(err)
	}
	if len(client.calls)+len(other.calls) != 0 {
		t.Fatal("an ineligible action reached a provider")
	}
	client.err = errors.New("fixture provider rejection")
	if got := invoke(conversation, profile.ID, action); got != "the network did not confirm the blocking action" || portal.UserBlocked {
		t.Fatalf("unconfirmed action changed state or lost its error: %q, blocked=%v", got, portal.UserBlocked)
	}
	client.err = nil
	call(t, c, "chat.blocking", map[string]any{"conversation_id": conversation, "profile_id": profile.ID, "action": action})
	if len(other.calls) != 0 || len(client.calls) != 2 || client.calls[1].Portal != portal || !client.calls[1].Content.Block ||
		client.calls[1].Content.ReportSpam != report || !features().NetworkBlocked {
		t.Fatal("action did not reach the exact portal once and preserve its provider result")
	}
	if got := invoke(conversation, profile.ID, "block_report_spam"); got == "" || len(client.calls) != 2 {
		t.Fatal("an already blocked chat repeated a report")
	}
	call(t, c, "chat.blocking", map[string]any{"conversation_id": conversation, "profile_id": profile.ID, "action": "unblock"})
	if len(client.calls) != 3 || client.calls[2].Content.Block || client.calls[2].Content.ReportSpam || features().NetworkBlocked {
		t.Fatal("unblock did not act only on the exact chat")
	}
	if row, err := c.Store.GetConversation(ctx, conversation); err != nil || row == nil {
		t.Fatalf("blocked conversation did not retain its local history container: %v", err)
	}
}
