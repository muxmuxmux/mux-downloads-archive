//go:build !no_signal

package networks

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	signal "go.mau.fi/mautrix-signal/pkg/connector"
	"go.mau.fi/mautrix-signal/pkg/libsignalgo"
	"go.mau.fi/mautrix-signal/pkg/signalmeow"
	signalstore "go.mau.fi/mautrix-signal/pkg/signalmeow/store"
	"go.mau.fi/mautrix-signal/pkg/signalmeow/types"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/presence"
)

func TestSignalMentionRequiresACI(t *testing.T) {
	ctx := context.Background()
	const peer = "18d674f6-d641-4c87-80bd-741053584749"
	if !signalCanMentionUser(ctx, nil, peer) || signalCanMentionUser(ctx, nil, "pni_"+peer) ||
		signalCanMentionUser(ctx, nil, "00000000-0000-0000-0000-000000000000") {
		t.Fatal("only a nonzero ACI can become a Signal mention")
	}
}

// TestSignalRegistered checks the Signal network (chat-networks.md "Signal"): only the linked-device
// QR login is offered and recommended, nothing that would register most as the primary device.
func TestSignalRegistered(t *testing.T) {
	n, err := Get("signal")
	if err != nil {
		t.Fatal(err)
	}
	if n.DisplayName != "Signal" || n.NeedsConfig(&Settings{}) != "" {
		t.Errorf("unexpected network: %+v", n)
	}
	s := &Settings{DeviceName: "most on Pixel"}
	connector, err := n.New(s)
	if err != nil {
		t.Fatal(err)
	}
	sc, ok := connector.(*signalConnector)
	if !ok {
		t.Fatalf("connector is %T", connector)
	}
	if sc.Config.DeviceName != "most on Pixel" {
		t.Errorf("device name = %q", sc.Config.DeviceName)
	}
	flows := n.Flows(connector)
	if len(flows) != 1 || flows[0].ID != "qr" || flows[0].Name != "Link as a device" || n.Recommended != "qr" || n.RecommendReason == "" {
		t.Errorf("offered flows = %+v, recommended %q", flows, n.Recommended)
	}
	for _, f := range connector.GetLoginFlows() {
		if f.ID != "qr" && n.OffersFlow(f.ID) {
			t.Errorf("connector flow %q is offered; only the linked-device QR login may be", f.ID)
		}
	}
	for _, id := range []string{"register", "primary", "bogus"} {
		if n.OffersFlow(id) {
			t.Errorf("flow %q is offered", id)
		}
	}

	qr := &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeDisplayAndWait, StepID: signal.LoginStepQR, Instructions: "Scan the QR code"}
	n.AdjustLoginStep(qr)
	if qr.Instructions != SignalQRInstructions {
		t.Errorf("QR step instructions = %q", qr.Instructions)
	}
	done := &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeComplete, StepID: signal.LoginStepComplete, Instructions: "Done"}
	n.AdjustLoginStep(done)
	if done.Instructions != "Done" {
		t.Errorf("complete step changed: %q", done.Instructions)
	}
	if n.Reset(&bridgev2.UserLogin{}) {
		t.Error("a login without a Signal client was reset")
	}
}

// TestLibsignalLoads calls into the linked Rust libsignal-ffi.
func TestLibsignalLoads(t *testing.T) {
	key, err := libsignalgo.GeneratePrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	pub, err := key.GetPublicKey()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := pub.Serialize()
	if err != nil || len(raw) != 33 {
		t.Fatalf("public key = %x, %v", raw, err)
	}
	if libsignalgo.Version != "v0.106.1" {
		t.Errorf("libsignalgo expects libsignal %s; update build-libsignal.sh and deps.lock", libsignalgo.Version)
	}
}

// TestSignalUsernameLink builds Signal's own username link from the account record's link data,
// in the form signalmeow decodes: 32 bytes of entropy, then the 16-byte server ID.
func TestSignalUsernameLink(t *testing.T) {
	entropy := bytes.Repeat([]byte{1}, 32)
	server := bytes.Repeat([]byte{2}, 16)
	link := signalUsernameLink("alice.01", entropy, server)
	if !strings.HasPrefix(link, "https://signal.me/#eu/") {
		t.Fatalf("link: %q", link)
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(link, "https://signal.me/#eu/"))
	if err != nil || len(raw) != 48 || !bytes.Equal(raw[:32], entropy) || !bytes.Equal(raw[32:], server) {
		t.Fatalf("decoded: %v %x", err, raw)
	}
	if signalUsernameLink("", entropy, server) != "" || signalUsernameLink("alice.01", entropy[:5], server) != "" {
		t.Error("no username or no link data, no link")
	}
	if n, _ := Get("signal"); n.OwnHandle == nil {
		t.Error("Signal reads its own handle")
	}
}

// Signal's wake check (chat-networks.md "Signal"): a keepalive that fails within its wait is
// unanswered, so the core resets the websockets; an answered one, or a check whose time ran out,
// is not. A login that is not Signal's is not checked.
func TestSignalWakeCheck(t *testing.T) {
	if n, _ := Get("signal"); n.Wake == nil || n.Reset == nil {
		t.Fatal("Signal needs a wake check for its reset to run")
	}
	if n, _ := Get("signal"); n.KeepaliveWanted == nil || n.KeepaliveWanted(&bridgev2.UserLogin{}) {
		t.Error("Signal must not schedule keepalive wake-ups of its own")
	}
	if got := signalKeepalive(context.Background(), func(context.Context) error { return nil }); got != (WakeResult{Checked: true}) {
		t.Errorf("answered: %+v", got)
	}
	if got := signalKeepalive(context.Background(), func(context.Context) error { return errors.New("closed") }); got != (WakeResult{Checked: true, Unanswered: true}) {
		t.Errorf("failed: %+v", got)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := signalKeepalive(ctx, func(c context.Context) error { return c.Err() }); got.Unanswered {
		t.Errorf("the check ran out of time, which is not unanswered: %+v", got)
	}
	if got := wakeSignal(context.Background(), &bridgev2.UserLogin{}); got != (WakeResult{}) {
		t.Errorf("a login without a Signal client: %+v", got)
	}
}

func TestSignalCachedAboutText(t *testing.T) {
	if text := signalAboutText(nil); text != "" {
		t.Fatalf("missing profile gave %q", text)
	}
	contact := &types.Recipient{}
	contact.Profile.About = " Out riding "
	contact.Profile.AboutEmoji = "🚲"
	if text := signalAboutText(contact); text != "" {
		t.Fatalf("unfetched profile gave %q", text)
	}
	contact.Profile.FetchedAt = time.Unix(100, 0)
	if text := signalAboutText(contact); text != "🚲 Out riding" {
		t.Fatalf("valid profile gave %q", text)
	}
	contact.Blocked = true
	if text := signalAboutText(contact); text != "" {
		t.Fatalf("blocked profile gave %q", text)
	}
	contact.Blocked = false
	contact.Profile.About, contact.Profile.AboutEmoji = "", ""
	if text := signalAboutText(contact); text != "" {
		t.Fatalf("cleared profile gave %q", text)
	}
}

// Embedding a nil mutable interface makes an accidental write or upserting lookup fail the test.
type signalAboutReadFixture struct {
	signalstore.RecipientStore
	aci, pni uuid.UUID
	contact  *types.Recipient
}

func (f *signalAboutReadFixture) LoadRecipientByACI(_ context.Context, id uuid.UUID) (*types.Recipient, error) {
	f.aci = id
	return f.contact, nil
}

func (f *signalAboutReadFixture) LoadRecipientByPNI(_ context.Context, id uuid.UUID) (*types.Recipient, error) {
	f.pni = id
	return f.contact, nil
}

func TestSignalCachedAboutUsesExactReadOnlyRecipient(t *testing.T) {
	peer := uuid.MustParse("00552266-1122-4333-8555-000000000001")
	other := uuid.MustParse("00552266-1122-4333-8555-000000000002")
	cache := &signalAboutReadFixture{}
	device := &signalstore.Device{RecipientStore: cache}
	login := &bridgev2.UserLogin{}
	client := &signal.SignalClient{UserLogin: login, Client: &signalmeow.Client{Store: device}}
	login.Client = client
	aci := networkid.PortalID(peer.String())
	pni := networkid.PortalID("PNI:" + peer.String())
	check := func(login *bridgev2.UserLogin, portal networkid.PortalID, want string) {
		t.Helper()
		got, err := signalCachedAbout(context.Background(), login, portal)
		if err != nil || got != want {
			t.Fatalf("cached About = %q, %v; want %q", got, err, want)
		}
	}
	check(login, aci, "")
	if cache.aci != peer || cache.pni != uuid.Nil {
		t.Fatal("ACI miss did not perform exactly the ACI lookup")
	}
	cache.aci = uuid.Nil
	cache.contact = &types.Recipient{ACI: peer, PNI: other}
	cache.contact.Profile.FetchedAt = time.Unix(100, 0)
	cache.contact.Profile.About = "Out riding"
	check(login, pni, "")
	if cache.pni != peer || cache.aci != uuid.Nil {
		t.Fatal("PNI looked up a different address or fell back to ACI")
	}
	cache.contact.PNI = peer
	check(login, pni, "Out riding")
	check(login, aci, "Out riding")
	cache.contact.Blocked = true
	check(login, pni, "")
	cache.contact.Blocked = false
	cache.aci, cache.pni = uuid.Nil, uuid.Nil
	check(&bridgev2.UserLogin{Client: client}, aci, "")
	check(login, networkid.PortalID(strings.Repeat("a", 44)), "")
	if cache.aci != uuid.Nil || cache.pni != uuid.Nil {
		t.Fatal("another login or a group accessed the recipient")
	}
	device.RecipientStore = struct{ signalstore.RecipientStore }{}
	check(login, aci, "")
}

// Signal's automatic delivery receipts go through the gate (safety.md "Incognito and presence").
func TestSignalDeliveryReceiptsAskTheGate(t *testing.T) {
	chat := networkid.PortalKey{ID: "11111111-2222-3333-4444-555555555555", Receiver: "login"}
	for _, incognito := range []bool{false, true} {
		var asked []networkid.PortalKey
		s := &Settings{MayBroadcast: func(kind presence.Kind, network string, c networkid.PortalKey) bool {
			if kind != presence.Receipt || network != "signal" {
				t.Errorf("asked %s on %q", kind, network)
			}
			asked = append(asked, c)
			return presence.MayBroadcast(kind, presence.State{Incognito: incognito, SuppressRead: true})
		}}
		if got := signalMayDeliveryReceipt(s)(nil, chat); got == incognito || len(asked) != 1 || asked[0] != chat {
			t.Errorf("incognito=%v: allowed %v, asked %v", incognito, got, asked)
		}
	}
	if signalMayDeliveryReceipt(&Settings{})(nil, chat) {
		t.Error("without the core's gate no delivery receipt may go out")
	}
	connector, err := newSignal(&Settings{})
	if err != nil {
		t.Fatal(err)
	}
	if connector.(*signalConnector).MayDeliveryReceipt == nil {
		t.Error("newSignal leaves delivery receipts ungated")
	}
}
