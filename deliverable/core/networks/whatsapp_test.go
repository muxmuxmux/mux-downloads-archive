//go:build !no_whatsapp

package networks

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	whatsapp "go.mau.fi/mautrix-whatsapp/pkg/connector"
	"go.mau.fi/mautrix-whatsapp/pkg/waid"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/localmx"
	"most/core/store"
)

type statusReceiptClientFixture struct {
	connected, loggedIn bool
	privacy             types.PrivacySetting
	privacyErr, sendErr error
	privacyCalls, sends int
	privacyFresh        bool
	ids                 []types.MessageID
	chat, sender        types.JID
	kinds               []types.ReceiptType
}

func (c *statusReceiptClientFixture) IsConnected() bool { return c.connected }
func (c *statusReceiptClientFixture) IsLoggedIn() bool  { return c.loggedIn }
func (c *statusReceiptClientFixture) TryFetchPrivacySettings(_ context.Context, fresh bool) (*types.PrivacySettings, error) {
	c.privacyCalls++
	c.privacyFresh = fresh
	return &types.PrivacySettings{ReadReceipts: c.privacy}, c.privacyErr
}

func (c *statusReceiptClientFixture) MarkRead(_ context.Context, ids []types.MessageID, _ time.Time, chat, sender types.JID,
	kinds ...types.ReceiptType,
) error {
	c.sends++
	c.ids, c.chat, c.sender, c.kinds = ids, chat, sender, kinds
	return c.sendErr
}

func TestWhatsAppStatusReceiptUsesOneExactPostAndRespectsPrivacy(t *testing.T) {
	sender := types.NewJID("9001", types.HiddenUserServer)
	msgID := waid.MakeMessageID(types.StatusBroadcastJID, sender, "fixture-post")
	for _, tc := range []struct {
		name                string
		receipt             WhatsAppStoryReceipt
		privacy             types.PrivacySetting
		kind                types.ReceiptType
		privacyErr, sendErr error
		connected, loggedIn bool
	}{
		{name: "standard", receipt: WhatsAppReceiptSubmitted, privacy: types.PrivacySettingAll, kind: types.ReceiptTypeRead, connected: true, loggedIn: true},
		{name: "read receipts off", receipt: WhatsAppReceiptPrivate, privacy: types.PrivacySettingNone, kind: types.ReceiptTypeReadSelf, connected: true, loggedIn: true},
		{name: "offline", receipt: WhatsAppReceiptDisconnected, loggedIn: true},
		{name: "not authenticated", receipt: WhatsAppReceiptDisconnected, connected: true},
		{name: "missing privacy", receipt: WhatsAppReceiptPrivacyUnknown, connected: true, loggedIn: true},
		{name: "privacy request error", receipt: WhatsAppReceiptPrivacyUnknown, privacyErr: errors.New("fixture failure"), connected: true, loggedIn: true},
		{name: "uncertain socket write", receipt: WhatsAppReceiptUnconfirmed, privacy: types.PrivacySettingAll, kind: types.ReceiptTypeRead, sendErr: errors.New("fixture failure"), connected: true, loggedIn: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &statusReceiptClientFixture{connected: tc.connected, loggedIn: tc.loggedIn,
				privacy: tc.privacy, privacyErr: tc.privacyErr, sendErr: tc.sendErr}
			got := sendWhatsAppStatusReceipt(context.Background(), client, func(types.JID) bool { return false }, msgID, func() bool { return true })
			if got != tc.receipt {
				t.Fatalf("got %q, want %q", got, tc.receipt)
			}
			if tc.kind == "" {
				if client.sends != 0 || tc.receipt == WhatsAppReceiptDisconnected && client.privacyCalls != 0 {
					t.Fatalf("an unavailable receipt was attempted: privacy=%d, writes=%d", client.privacyCalls, client.sends)
				}
			} else if client.sends != 1 || client.privacyCalls != 1 || !client.privacyFresh || client.chat != types.StatusBroadcastJID || client.sender != sender ||
				!slices.Equal(client.ids, []types.MessageID{"fixture-post"}) || !slices.Equal(client.kinds, []types.ReceiptType{tc.kind}) {
				t.Fatal("receipt did not select exactly this post, its original LID, status broadcast, and allowed visibility")
			}
		})
	}
}

func TestWhatsAppStatusReceiptRejectsNonStatusAndOwnSender(t *testing.T) {
	peer := types.NewJID("16135550101", types.DefaultUserServer)
	own := types.NewJID("16135550102", types.DefaultUserServer)
	client := &statusReceiptClientFixture{connected: true, loggedIn: true, privacy: types.PrivacySettingAll}
	for _, msg := range []networkid.MessageID{
		waid.MakeMessageID(peer, peer, "fixture-dm"),
		waid.MakeMessageID(types.NewJID("other", types.BroadcastServer), peer, "fixture-broadcast"),
		waid.MakeMessageID(types.StatusBroadcastJID, own, "fixture-own"),
		waid.MakeMessageID(types.StatusBroadcastJID, peer, ""),
		waid.MakeFakeMessageID(types.StatusBroadcastJID, peer, "fixture-fake"),
	} {
		if got := sendWhatsAppStatusReceipt(context.Background(), client, func(jid types.JID) bool { return jid == own }, msg, func() bool { return true }); got != WhatsAppReceiptUnavailable {
			t.Fatalf("wrong route admitted: %q", got)
		}
	}
	if client.privacyCalls != 0 || client.sends != 0 {
		t.Fatal("disallowed route contacted WhatsApp")
	}
	// Use the actual pinned provider type without any transport or account.
	login := &bridgev2.UserLogin{Client: &whatsapp.WhatsAppClient{Client: &whatsmeow.Client{}}}
	if got := Graph.WhatsAppMarkStatusSeen(context.Background(), login, waid.MakeMessageID(types.StatusBroadcastJID, peer, "fixture-post"), func() bool { return true }); got != WhatsAppReceiptDisconnected {
		t.Fatalf("production hook used a disconnected WhatsApp client: %q", got)
	}
}

func TestWhatsAppStoryPermitRunsAfterPrivacyPreflight(t *testing.T) {
	peer := types.NewJID("16135550101", types.DefaultUserServer)
	client := &statusReceiptClientFixture{connected: true, loggedIn: true, privacy: types.PrivacySettingAll}
	permit := func() bool {
		if client.privacyCalls != 1 {
			t.Fatal("permit checked before privacy")
		}
		return false
	}
	if got := sendWhatsAppStatusReceipt(context.Background(), client, func(types.JID) bool { return false },
		waid.MakeMessageID(types.StatusBroadcastJID, peer, "fixture-post"), permit); got != WhatsAppReceiptWithheld || client.sends != 0 {
		t.Fatalf("blocked permit could send: %q, writes=%d", got, client.sends)
	}
}

// TestWhatsAppPlaceholderNotice pins localmx's reading of the pinned connector's placeholder: its
// notice text maps to a pending item (chat-networks.md "WhatsApp messages waiting for decryption").
func TestWhatsAppPlaceholderNotice(t *testing.T) {
	content, _ := json.Marshal(map[string]any{
		"msgtype": "m.notice", "body": whatsapp.UndecryptableMessageNotice, "fi.mau.whatsapp.undecryptable": true,
	})
	m, ok := localmx.MapEvent("m.room.message", content, "")
	if !ok || m.Kind != store.KindPending || m.Summary != localmx.PendingSummary {
		t.Fatalf("placeholder maps to %+v, %v", m, ok)
	}
}

func TestWhatsAppProfileAboutFromVerifiedPersonEvent(t *testing.T) {
	ts := time.Unix(30, 0)
	status, ok := whatsAppProfileAbout(&events.UserAbout{JID: types.NewJID("700", types.HiddenUserServer), Status: "Biking", Timestamp: ts})
	if !ok || status.Network != "whatsapp" || len(status.NativeIDs) != 1 ||
		status.NativeIDs[0] != "lid-700" || status.Text != "Biking" || !status.Updated.Equal(ts) {
		t.Fatal("confirmed WhatsApp profile update lost its source")
	}
	if _, ok = whatsAppProfileAbout(&events.UserAbout{JID: types.StatusBroadcastJID, Timestamp: ts}); ok {
		t.Fatal("story broadcast was mistaken for a person's About")
	}
}

func TestWhatsAppCompleteJoinedGroupEvidence(t *testing.T) {
	owner := types.NewJID("16135550100", types.DefaultUserServer)
	phone := types.NewJID("16135550101", types.DefaultUserServer)
	lid := types.NewJID("9001", types.HiddenUserServer)
	info := types.GroupInfo{ParticipantCount: 3, Participants: []types.GroupParticipant{
		{JID: owner}, {JID: lid, PhoneNumber: phone}, {JID: types.NewJID("16135550102", types.DefaultUserServer)},
	}}
	peers := func() []string {
		return whatsAppSnapshotPeers(&info, func(jid types.JID) bool { return jid == owner },
			func(types.JID) types.JID { return types.EmptyJID })
	}
	if got := peers(); !slices.Equal(got, []string{"16135550101", "16135550102"}) {
		t.Fatalf("wrong verified provider peers: %v", got)
	}
	info.IsIncognito = true
	if got := peers(); len(got) != 0 {
		t.Fatal("accepted an incognito roster")
	}
	info.IsIncognito = false
	info.ParticipantCount++
	if got := peers(); len(got) != 0 {
		t.Fatal("accepted an incomplete roster")
	}
	info.ParticipantCount--
	info.Participants[0].JID = types.NewJID("16135550103", types.DefaultUserServer)
	if got := peers(); len(got) != 0 {
		t.Fatal("accepted a roster without the receiving user")
	}
}
