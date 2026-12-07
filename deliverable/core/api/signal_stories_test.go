//go:build !no_signal

package api

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	signal "go.mau.fi/mautrix-signal/pkg/connector"
	"go.mau.fi/mautrix-signal/pkg/libsignalgo"
	"go.mau.fi/mautrix-signal/pkg/signalid"
	"go.mau.fi/mautrix-signal/pkg/signalmeow/events"
	"go.mau.fi/mautrix-signal/pkg/signalmeow/protobuf/signalpb"
	signalstore "go.mau.fi/mautrix-signal/pkg/signalmeow/store"
	"google.golang.org/protobuf/proto"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/localmx"
	"most/core/networks"
	"most/core/store"
)

func TestSignalStoryForkCallback(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	net, err := networks.Get("signal")
	if err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	c.bridges["signal"] = &bridgeHandle{net: net}
	c.mu.Unlock()
	if err := c.startBridge("signal"); err != nil {
		t.Fatal(err)
	}
	h, err := c.bridge("signal")
	if err != nil {
		t.Fatal(err)
	}
	key, err := libsignalgo.GenerateIdentityKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	aci := uuid.New()
	signalStore := signalstore.NewStore(c.db, nil)
	if err := signalStore.PutDevice(ctx, &signalstore.DeviceData{
		ACI: aci, PNI: uuid.New(), ACIIdentityKeyPair: key, PNIIdentityKeyPair: key, DeviceID: 2,
	}); err != nil {
		t.Fatal(err)
	}
	login := &bridgev2.UserLogin{UserLogin: &database.UserLogin{ID: networkid.UserLoginID(aci.String()), Metadata: &signalid.UserLoginMetadata{}}}
	if err := h.br.Network.LoadUserLogin(ctx, login); err != nil {
		t.Fatal(err)
	}
	client := login.Client.(*signal.SignalClient).Client
	if !client.ReceiveStories {
		t.Fatal("mux did not enable bridge story delivery")
	}
	now := time.Now()
	sender := uuid.New()
	story := &events.Story{Sender: sender, Timestamp: uint64(now.Add(-30 * time.Minute).UnixMilli()),
		Message: &signalpb.StoryMessage{Attachment: &signalpb.StoryMessage_TextAttachment{
			TextAttachment: &signalpb.TextAttachment{Text: proto.String("A fictional Signal story")},
		}},
	}
	if !client.EventHandler(story) || !client.EventHandler(story) {
		t.Fatal("fork callback did not acknowledge the story or its duplicate")
	}
	expired := *story
	expired.Timestamp = uint64(now.Add(-24 * time.Hour).UnixMilli())
	if !client.EventHandler(&expired) {
		t.Fatal("fork callback did not acknowledge an expired story")
	}
	account := localmx.AccountID("signal", login.ID)
	var count int
	if err := c.Store.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_item WHERE account_id = ? AND event_type = 'signal.story'`, account).Scan(&count); err != nil || count != 1 {
		t.Fatalf("expected one live story: count=%d err=%v", count, err)
	}
	rings, err := c.graph.StoryPeopleInAccounts(ctx, map[string]bool{account: true})
	if err != nil || len(rings) != 1 || rings[0].Preview.Text != "A fictional Signal story" || rings[0].GroupID != 0 {
		t.Fatalf("unexpected story rings: %+v %v", rings, err)
	}
	target, err := c.graph.SeenTargetInAccounts(ctx, rings[0].Preview.Key, map[string]bool{account: true})
	if err != nil || target.SignalAuthor != sender.String() || target.Expires != int64(story.Timestamp)+int64((24*time.Hour).Milliseconds()) {
		t.Fatalf("unexpected receipt target: %+v %v", target, err)
	}
	if _, err := c.graph.SeenTargetInAccounts(ctx, rings[0].Preview.Key, map[string]bool{}); err == nil {
		t.Fatal("story receipt was addressable from a different profile")
	}
	c.mu.Lock()
	c.settings.StoryIncognito = true
	c.mu.Unlock()
	outcome, err := c.markStorySeen(rings[0].Preview.Key, "", "", false)
	got, _ := json.Marshal(outcome)
	if err != nil || string(got) != `{"outcome":"withheld"}` {
		t.Fatalf("explicit Incognito receipt outcome: %s %v", got, err)
	}
	var itemID int64
	if err := c.Store.DB.QueryRowContext(ctx, `SELECT id FROM most_item WHERE account_id = ? AND event_type = 'signal.story'`, account).Scan(&itemID); err != nil {
		t.Fatal(err)
	}
	groupRoom := string(localmx.RoomIDFor("signal", networkid.PortalKey{ID: "fictional-group", Receiver: login.ID}))
	groupID, _, err := c.Store.EnsureConversation(ctx, groupRoom, account, "group")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Store.SetConversationTitle(ctx, groupID, "Fictional group"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Store.DB.ExecContext(ctx, `UPDATE most_item SET payload = json_set(payload, '$.group_room', ?) WHERE id = ?`, groupRoom, itemID); err != nil {
		t.Fatal(err)
	}
	member := &store.StateEvent{RoomID: groupRoom, Type: "m.room.member", StateKey: string(localmx.OwnerMXID), Content: json.RawMessage(`{"membership":"join"}`)}
	if err := c.Store.PutState(ctx, member); err != nil {
		t.Fatal(err)
	}
	rings, err = c.graph.StoryPeopleInAccounts(ctx, map[string]bool{account: true})
	if err != nil || len(rings) != 1 || rings[0].GroupID != groupID || rings[0].Person.Name != "Fictional group" {
		t.Fatalf("group story escaped its scope: %+v %v", rings, err)
	}
	groupStories, err := c.graph.SignalGroupStories(ctx, groupID, map[string]bool{account: true})
	if err != nil || len(groupStories) != 1 || groupStories[0].Author == "" {
		t.Fatalf("unexpected scoped group stories: %+v %v", groupStories, err)
	}
	member.Content = json.RawMessage(`{"membership":"leave"}`)
	if err := c.Store.PutState(ctx, member); err != nil {
		t.Fatal(err)
	}
	groupStories, err = c.graph.SignalGroupStories(ctx, groupID, map[string]bool{account: true})
	if err != nil || len(groupStories) != 0 {
		t.Fatalf("group story remained visible after leaving: %+v %v", groupStories, err)
	}
}

func TestSignalStoryReceiptSettingsFailClosed(t *testing.T) {
	if signalStoryReceiptsEnabled(nil) || signalStoryReceiptsEnabled(&signalpb.AccountRecord{ReadReceipts: true}) ||
		signalStoryReceiptsEnabled(&signalpb.AccountRecord{StoryViewReceiptsEnabled: signalpb.OptionalBool_ENABLED}) ||
		signalStoryReceiptsEnabled(&signalpb.AccountRecord{ReadReceipts: true, StoryViewReceiptsEnabled: signalpb.OptionalBool_DISABLED}) {
		t.Fatal("receipt allowed without both explicit settings")
	}
	if !signalStoryReceiptsEnabled(&signalpb.AccountRecord{ReadReceipts: true, StoryViewReceiptsEnabled: signalpb.OptionalBool_ENABLED}) {
		t.Fatal("explicitly enabled story receipt settings were rejected")
	}
}
