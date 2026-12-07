//go:build !no_signal

package networks

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	signal "go.mau.fi/mautrix-signal/pkg/connector"
	"go.mau.fi/mautrix-signal/pkg/libsignalgo"
	"go.mau.fi/mautrix-signal/pkg/signalid"
	"go.mau.fi/mautrix-signal/pkg/signalmeow/events"
	"go.mau.fi/mautrix-signal/pkg/signalmeow/types"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/presence"
)

// SignalQRInstructions replaces the connector's text on its QR step (chat-networks.md "Signal").
const SignalQRInstructions = "On your phone, open Signal, go to Settings → Linked devices → Link a new device, and scan this code."

func init() {
	register(&Network{ID: "signal", DisplayName: "Signal", New: newSignal, Wake: wakeSignal, Reset: resetSignal,
		// The check runs when the phone wakes and beside other networks' keepalives; Signal asks
		// for no scheduled keepalive of its own, so linking it adds no wake-ups (battery.md).
		KeepaliveWanted: func(*bridgev2.UserLogin) bool { return false },
		// Only the linked-device QR login: most is a secondary device, like Signal Desktop. Any
		// flow upstream may add, such as registering most as the primary device, which would move
		// the user's number off their phone, stays hidden and is refused (safety.md).
		LoginFlows:         []string{"qr"},
		FlowLabels:         map[string]bridgev2.LoginFlow{"qr": {Name: "Link as a device", Description: "Scan a QR code with Signal on your phone (Settings → Linked devices)"}},
		Recommended:        "qr",
		RecommendReason:    "Your number stays on your phone",
		AdjustLoginStep:    adjustSignalStep,
		OwnHandle:          signalOwnHandle,
		CachedProfileAbout: signalCachedAbout,
		CanMentionUser:     signalCanMentionUser,
		CanKeepRevokedContent: func(metadata any) bool {
			meta, ok := metadata.(*signalid.MessageMetadata)
			return ok && meta != nil && !meta.ViewOnce
		},
	})
}

func signalCanMentionUser(_ context.Context, _ bridgev2.NetworkAPI, target networkid.UserID) bool {
	aci, err := signalid.ParseUserID(target)
	return err == nil && aci != uuid.Nil
}

// signalOwnHandle reads the account's username and its username link, the code Signal itself
// shows under Profile → QR code or link, from the account record the device already synced. It
// makes no request. Without a username there is no link, and the code falls back to the number.
func signalOwnHandle(_ context.Context, login *bridgev2.UserLogin) (OwnHandle, error) {
	sc, ok := login.Client.(*signal.SignalClient)
	if !ok || sc.Client == nil || sc.Client.Store == nil {
		return OwnHandle{}, errors.New("Signal is not connected")
	}
	ar := sc.Client.Store.AccountRecord
	if ar == nil {
		return OwnHandle{}, nil
	}
	return OwnHandle{Username: ar.GetUsername(), Link: signalUsernameLink(ar.GetUsername(), ar.GetUsernameLink().GetEntropy(), ar.GetUsernameLink().GetServerId())}, nil
}

// signalUsernameLink is Signal's username link: https://signal.me/#eu/ and the URL-safe base64 of
// the link's 32-byte entropy and 16-byte server ID, the form signalmeow resolves.
func signalUsernameLink(username string, entropy, serverID []byte) string {
	if username == "" || len(entropy) != 32 || len(serverID) != 16 {
		return ""
	}
	return "https://signal.me/#eu/" + base64.RawURLEncoding.EncodeToString(append(append([]byte{}, entropy...), serverID...))
}

// signalDisplaynameTemplate names a Signal contact.
const signalDisplaynameTemplate = `{{or .Nickname .ContactName .ProfileName .PhoneNumber .Username "Unknown user"}}`

func newSignal(s *Settings) (bridgev2.NetworkConnector, error) {
	connector := &signal.SignalConnector{}
	cfg, err := loadDefaults[signal.SignalConfig](connector)
	if err != nil {
		return nil, err
	}
	// Signal > Settings > Linked devices shows this name. Existing links keep the name they were
	// created with.
	cfg.DeviceName = deviceName(s)
	// The nickname the user set in Signal, then the phone's own contact names, as for WhatsApp,
	// then the Signal profile (chat-networks.md "Signal").
	cfg.DisplaynameTemplate = signalDisplaynameTemplate
	cfg.UseContactAvatars = true
	cfg.NumberInTopic = false
	cfg.NoteToSelfAvatar = ""
	cfg.ExtEvPolls = false
	if err = cfg.PostProcess(); err != nil {
		return nil, err
	}
	// The sender sees a delivery receipt as the second tick, so Incognito withholds it like any
	// receipt; Signal still delivers without it (safety.md "Incognito and presence").
	connector.MayDeliveryReceipt = signalMayDeliveryReceipt(s)
	return &signalConnector{SignalConnector: connector}, nil
}

// SetSignalStoryHandler installs the receiver before any linked account connects.
func (c *signalConnector) SetSignalStoryHandler(handler func(*signal.SignalClient, *events.Story) bool) {
	c.StoryHandler = handler
}

type signalConnector struct{ *signal.SignalConnector }

func (c *signalConnector) GetCapabilities() *bridgev2.NetworkGeneralCapabilities {
	return explicitReadCapabilities(c.SignalConnector.GetCapabilities())
}

func adjustSignalStep(step *bridgev2.LoginStep) {
	if step.StepID == signal.LoginStepQR {
		step.Instructions = SignalQRInstructions
	}
}

// signalKeepaliveWait is how long a wake-up keepalive may go unanswered before the check reports it.
const signalKeepaliveWait = 8 * time.Second

// wakeSignal sends one keepalive request (GET /v1/keepalive, the request Signal's own clients send
// on the websocket) on the login's authenticated websocket. While the phone sleeps, signalmeow's
// 30-second ping does not run, so the server may have dropped the socket unnoticed; an unanswered
// keepalive lets the core reset it (chat-networks.md "Signal").
func wakeSignal(ctx context.Context, login *bridgev2.UserLogin) WakeResult {
	sc, ok := login.Client.(*signal.SignalClient)
	if !ok || sc.Client == nil || !sc.Client.IsLoggedIn() || sc.Client.AuthedWS == nil || !sc.Client.AuthedWS.IsConnected() {
		return WakeResult{}
	}
	return signalKeepalive(ctx, func(ctx context.Context) error {
		_, err := sc.Client.AuthedWS.SendRequest(ctx, "GET", "/v1/keepalive", nil, nil)
		return err
	})
}

// signalKeepalive runs one keepalive with the check's wait: answered, or the whole check ran out
// of time (the phone went back to sleep) is checked; an error within the wait is unanswered.
func signalKeepalive(ctx context.Context, send func(context.Context) error) WakeResult {
	kctx, cancel := context.WithTimeout(ctx, signalKeepaliveWait)
	err := send(kctx)
	cancel()
	if err == nil || ctx.Err() != nil {
		return WakeResult{Checked: true}
	}
	return WakeResult{Checked: true, Unanswered: true}
}

// resetSignal makes signalmeow drop its websockets and reconnect on its own.
func resetSignal(login *bridgev2.UserLogin) bool {
	sc, ok := login.Client.(*signal.SignalClient)
	if !ok || sc.Client == nil || !sc.Client.IsLoggedIn() || sc.Client.AuthedWS == nil {
		return false
	}
	sc.Client.ForceReconnect()
	return true
}

// The pinned SQL store exposes these reads separately from the mutable RecipientStore interface.
type signalRecipientReader interface {
	LoadRecipientByACI(context.Context, uuid.UUID) (*types.Recipient, error)
	LoadRecipientByPNI(context.Context, uuid.UUID) (*types.Recipient, error)
}

func signalCachedAbout(ctx context.Context, login *bridgev2.UserLogin, portalID networkid.PortalID) (string, error) {
	if login == nil {
		return "", nil
	}
	sc, ok := login.Client.(*signal.SignalClient)
	if !ok || sc == nil || sc.UserLogin != login || sc.Client == nil || sc.Client.Store == nil {
		return "", nil
	}
	peer, group, err := signalid.ParsePortalID(portalID)
	if err != nil || group != "" || peer.IsEmpty() {
		return "", nil
	}
	reader, ok := sc.Client.Store.RecipientStore.(signalRecipientReader)
	if !ok {
		return "", nil
	}

	var contact *types.Recipient
	switch peer.Type {
	case libsignalgo.ServiceIDTypeACI:
		contact, err = reader.LoadRecipientByACI(ctx, peer.UUID)
		if contact != nil && contact.ACI != peer.UUID {
			return "", nil
		}
	case libsignalgo.ServiceIDTypePNI:
		contact, err = reader.LoadRecipientByPNI(ctx, peer.UUID)
		if contact != nil && contact.PNI != peer.UUID {
			return "", nil
		}
	default:
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return signalAboutText(contact), nil
}

func signalAboutText(contact *types.Recipient) string {
	if contact == nil || contact.Blocked || contact.Profile.FetchedAt.IsZero() {
		return ""
	}
	return strings.TrimSpace(strings.TrimSpace(contact.Profile.AboutEmoji) + " " + strings.TrimSpace(contact.Profile.About))
}

// signalMayDeliveryReceipt asks the gate about one automatic delivery receipt in chat.
func signalMayDeliveryReceipt(s *Settings) func(*bridgev2.UserLogin, networkid.PortalKey) bool {
	return func(_ *bridgev2.UserLogin, chat networkid.PortalKey) bool {
		return s.mayBroadcast(presence.Receipt, "signal", chat)
	}
}
