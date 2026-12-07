//go:build !no_whatsapp

package networks

import (
	"context"
	"errors"
	"time"

	"most/core/localmx"

	whatsapp "go.mau.fi/mautrix-whatsapp/pkg/connector"
	"go.mau.fi/mautrix-whatsapp/pkg/waid"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
)

func init() {
	OwnPresence.WhatsAppSend = WhatsAppSendPresence
	OwnPresence.WhatsAppSubscribe = WhatsAppSubscribePresence
	register(&Network{ID: "whatsapp", DisplayName: "WhatsApp", New: newWhatsApp, Wake: wakeWhatsApp, Reset: resetWhatsApp,
		Recommended: "qr", RecommendReason: "Most reliable"})
}

func newWhatsApp(s *Settings) (bridgev2.NetworkConnector, error) {
	connector := &whatsapp.WhatsAppConnector{}
	cfg, err := loadDefaults[whatsapp.Config](connector)
	if err != nil {
		return nil, err
	}
	// WhatsApp > Linked devices shows this name. Existing links keep the name they were created with.
	cfg.OSName = deviceName(s)
	cfg.BrowserName = "chrome"
	cfg.DisplaynameTemplate = `{{or .FullName .BusinessName .PushName .Phone .RedactedPhone "Unknown user"}}`
	cfg.ExtEvPolls = false
	cfg.URLPreviews = false
	cfg.CallStartNotices = true
	cfg.ArchiveTag = event.RoomTagLowPriority
	cfg.InitialAutoReconnect = true
	cfg.UseWhatsAppRetryStore = true
	cfg.AnimatedSticker.Target = "disable"
	// Careful history: only what WhatsApp sends at pairing, no full sync request.
	cfg.HistorySync.RequestFullSync = false
	cfg.HistorySync.MaxInitialConversations = 50
	cfg.HistorySync.DispatchWait = 5 * time.Second
	cfg.HistorySync.MediaRequests.AutoRequestMedia = false
	if err = cfg.PostProcess(); err != nil {
		return nil, err
	}
	wa := &waConnector{WhatsAppConnector: connector}
	if s != nil {
		wa.profileAbout = s.ProfileAbout
		wa.contactPresence = s.ContactPresence
	}
	return wa, nil
}

// waConnector adds most's own whatsmeow event handler to each login, for the call signals the
// connector ignores (CallAccept, CallReject, CallTerminate). Every other method is the connector's.
type waConnector struct {
	*whatsapp.WhatsAppConnector
	profileAbout    func(ProfileAboutEvent)
	contactPresence func(ContactPresenceEvent)
}

func (wa *waConnector) GetCapabilities() *bridgev2.NetworkGeneralCapabilities {
	return explicitReadCapabilities(wa.WhatsAppConnector.GetCapabilities())
}

func (wa *waConnector) LoadUserLogin(ctx context.Context, login *bridgev2.UserLogin) error {
	if err := wa.WhatsAppConnector.LoadUserLogin(ctx, login); err != nil {
		return err
	}
	if wc, ok := login.Client.(*whatsapp.WhatsAppClient); ok && wc.Client != nil {
		wc.Client.AddEventHandler(func(evt any) {
			if m, ok := evt.(*events.Message); ok {
				if e, ok := whatsAppLiveUpdate(m); ok {
					e.Login = login
					emitLive(e)
				}
				return
			}
			e := CallEvent{Network: "whatsapp", Login: login}
			switch v := evt.(type) {
			case *events.JoinedGroup:
				saveWhatsAppRoster(login, v.JID, whatsAppJoinedPeers(wc, &v.GroupInfo))
				return
			case *events.GroupInfo:
				if v.Delete != nil || v.Link != nil || v.Unlink != nil || v.Suspended ||
					v.ParticipantVersionID != "" || len(v.Join) != 0 || len(v.Leave) != 0 {
					saveWhatsAppRoster(login, v.JID, nil)
				}
				return
			case *events.UserAbout:
				if about, ok := whatsAppProfileAbout(v); ok && wa.profileAbout != nil {
					about.Login = login
					// Read the linked device's existing LID mapping if it has the other key.
					if alt, err := wc.GetStore().GetAltJID(context.Background(), v.JID.ToNonAD()); err == nil && !alt.IsEmpty() {
						if id := waid.MakeUserID(alt); id != "" && string(id) != about.NativeIDs[0] {
							about.NativeIDs = append(about.NativeIDs, string(id))
						}
					}
					wa.profileAbout(about)
				}
				return
			case *events.Presence:
				if wa.contactPresence != nil {
					if p, ok := whatsAppPresence(v, time.Now()); ok {
						if alt, err := wc.GetStore().GetAltJID(context.Background(), v.From.ToNonAD()); err == nil && !alt.IsEmpty() {
							if id := waid.MakeUserID(alt); id != "" {
								other := p.Contacts[0]
								other.NativeID = string(id)
								p.Contacts = append(p.Contacts, other)
							}
						}
						p.Login = login
						wa.contactPresence(p)
					}
				}
				return
			case *events.Connected:
				// The connector sets the user unavailable as it connects; the core decides again.
				if wa.contactPresence != nil {
					wa.contactPresence(ContactPresenceEvent{Network: "whatsapp", Login: login, Connected: true})
				}
				return
			case *events.CallOffer:
				// The connector writes the ringing message; this says whether it is video (the
				// offer's <video> child) and which call it is (chat-networks.md "Incoming calls").
				e.Kind, e.CallID, e.TS, e.Group = "offer", v.CallID, v.Timestamp, !v.GroupJID.IsEmpty()
				e.Video = whatsAppOfferIsVideo(v.Data)
				if v.Data != nil {
					for _, child := range v.Data.GetChildren() {
						e.Tags = append(e.Tags, child.Tag)
					}
				}
			case *events.CallOfferNotice:
				e.Kind, e.CallID, e.TS, e.Video = "offer", v.CallID, v.Timestamp, v.Media == "video"
				e.Group = v.Type == "group" || !v.GroupJID.IsEmpty()
			case *events.CallAccept:
				e.Kind, e.CallID, e.TS = "accept", v.CallID, v.Timestamp
			case *events.CallReject:
				e.Kind, e.CallID, e.TS = "reject", v.CallID, v.Timestamp
			case *events.CallTerminate:
				e.Kind, e.CallID, e.Reason, e.TS = "terminate", v.CallID, v.Reason, v.Timestamp
			default:
				return
			}
			emitCall(e)
		})
	}
	return nil
}

func saveWhatsAppRoster(login *bridgev2.UserLogin, jid types.JID, peers []string) {
	local, ok := login.Bridge.Matrix.(*localmx.Connector)
	if !ok || !login.Bridge.Config.SplitPortals || jid.Server != types.GroupServer || jid.User == "" {
		return
	}
	key := networkid.PortalKey{ID: waid.MakePortalID(jid), Receiver: login.ID}
	if err := local.SetGroupRosterProof(context.Background(), "whatsapp", key, peers); err != nil {
		login.Log.Err(err).Msg("Could not store WhatsApp group roster evidence")
	}
}

func whatsAppJoinedPeers(wc *whatsapp.WhatsAppClient, info *types.GroupInfo) []string {
	return whatsAppSnapshotPeers(info, wc.IsOwnJID, func(lid types.JID) types.JID {
		pn, _ := wc.GetStore().LIDs.GetPNForLID(context.Background(), lid)
		return pn
	})
}

func whatsAppSnapshotPeers(info *types.GroupInfo, own func(types.JID) bool, alt func(types.JID) types.JID) []string {
	if info.IsParent || info.IsIncognito || !info.LinkedParentJID.IsEmpty() || info.IsDefaultSubGroup || info.Suspended ||
		info.ParticipantCount != len(info.Participants) || len(info.Participants) < 3 ||
		len(info.Participants) > localmx.GroupRosterProofLimit+1 {
		return nil
	}
	var peers []string
	var self int
	for _, seat := range info.Participants {
		jid := seat.JID.ToNonAD()
		if own(jid) {
			self++
			continue
		}
		if jid.User == "" || jid.Server != types.DefaultUserServer && jid.Server != types.HiddenUserServer {
			return nil
		}
		if jid.Server == types.HiddenUserServer {
			addr := seat.PhoneNumber.ToNonAD()
			if addr.IsEmpty() {
				addr = alt(jid).ToNonAD()
			}
			if addr.User != "" && addr.Server == types.DefaultUserServer {
				jid = addr
			}
		}
		peers = append(peers, string(waid.MakeUserID(jid)))
	}
	if self != 1 {
		return nil
	}
	return peers
}

func whatsAppProfileAbout(v *events.UserAbout) (ProfileAboutEvent, bool) {
	if v == nil || v.JID.User == "" || v.Timestamp.IsZero() ||
		(v.JID.Server != types.DefaultUserServer && v.JID.Server != types.HiddenUserServer) {
		return ProfileAboutEvent{}, false
	}
	return ProfileAboutEvent{Network: "whatsapp", NativeIDs: []string{string(waid.MakeUserID(v.JID.ToNonAD()))},
		Text: v.Status, Updated: v.Timestamp}, true
}

// whatsAppLiveUpdate reads a live location update (location-sharing.md "WhatsApp"). The start of a
// live location comes in its chat and the connector bridges it; later positions, where WhatsApp
// sends them to a linked device at all [unverified], come on a broadcast JID that the connector
// refuses. They name no message, so they apply to the sender's newest live location.
func whatsAppLiveUpdate(m *events.Message) (LiveEvent, bool) {
	if m == nil || m.Message == nil || m.Info.IsFromMe {
		return LiveEvent{}, false
	}
	ll := m.Message.GetLiveLocationMessage()
	chat := m.Info.Chat
	if ll == nil || chat.Server != types.BroadcastServer || chat == types.StatusBroadcastJID {
		return LiveEvent{}, false
	}
	if ll.DegreesLatitude == nil || ll.DegreesLongitude == nil {
		return LiveEvent{}, false
	}
	e := LiveEvent{Network: "whatsapp", Lat: ll.GetDegreesLatitude(), Lng: ll.GetDegreesLongitude(), Updated: m.Info.Timestamp}
	for _, j := range []types.JID{m.Info.Sender, m.Info.SenderAlt} {
		if !j.IsEmpty() {
			e.SenderIDs = append(e.SenderIDs, waid.MakeUserID(j.ToNonAD()))
		}
	}
	return e, len(e.SenderIDs) > 0
}

func deviceName(s *Settings) string {
	if s != nil && s.DeviceName != "" {
		return s.DeviceName
	}
	return "mux"
}

func resetWhatsApp(login *bridgev2.UserLogin) bool {
	wc, ok := login.Client.(*whatsapp.WhatsAppClient)
	return ok && resetWhatsmeow(wc.Client)
}

func wakeWhatsApp(ctx context.Context, login *bridgev2.UserLogin) WakeResult {
	wc, ok := login.Client.(*whatsapp.WhatsAppClient)
	if !ok {
		return WakeResult{}
	}
	return wakeWhatsmeow(ctx, wc.Client)
}

func init() { Graph.WhatsAppMarkStatusSeen = whatsAppMarkStatusSeen }

// whatsAppMarkStatusSeen sends the read receipt of exactly one status (graph.md "Stories and
// statuses"): the connector's own Matrix receipt would mark every status in its time window, so
// the login's whatsmeow client is asked for just this one, as the WhatsApp app does when the user
// views it. The caller's permit applies the current story-viewing policy before dispatch.
func whatsAppMarkStatusSeen(ctx context.Context, login *bridgev2.UserLogin, msgID networkid.MessageID, permit StoryReceiptPermit) WhatsAppStoryReceipt {
	if login == nil {
		return WhatsAppReceiptDisconnected
	}
	wc, ok := login.Client.(*whatsapp.WhatsAppClient)
	if !ok || wc == nil || wc.Client == nil {
		return WhatsAppReceiptDisconnected
	}
	return sendWhatsAppStatusReceipt(ctx, wc.Client, wc.IsOwnJID, msgID, permit)
}

type whatsAppStatusReceiptClient interface {
	IsConnected() bool
	IsLoggedIn() bool
	TryFetchPrivacySettings(context.Context, bool) (*types.PrivacySettings, error)
	MarkRead(context.Context, []types.MessageID, time.Time, types.JID, types.JID, ...types.ReceiptType) error
}

func sendWhatsAppStatusReceipt(ctx context.Context, client whatsAppStatusReceiptClient, isOwnJID func(types.JID) bool,
	msgID networkid.MessageID, permit StoryReceiptPermit,
) WhatsAppStoryReceipt {
	parsed, err := waid.ParseMessageID(msgID)
	if err != nil || parsed.ID == "" || parsed.Chat != types.StatusBroadcastJID || parsed.Sender.User == "" ||
		(parsed.Sender.Server != types.DefaultUserServer && parsed.Sender.Server != types.HiddenUserServer) || isOwnJID(parsed.Sender) {
		return WhatsAppReceiptUnavailable
	}
	if !client.IsConnected() || !client.IsLoggedIn() {
		return WhatsAppReceiptDisconnected
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// MarkRead otherwise treats a failed privacy check as an empty setting and can write a public receipt.
	privacy, err := client.TryFetchPrivacySettings(ctx, true)
	if err != nil || privacy == nil || ctx.Err() != nil {
		return WhatsAppReceiptPrivacyUnknown
	}
	var kind types.ReceiptType
	var result WhatsAppStoryReceipt
	switch privacy.ReadReceipts {
	case types.PrivacySettingNone:
		kind, result = types.ReceiptTypeReadSelf, WhatsAppReceiptPrivate
	case types.PrivacySettingAll:
		kind, result = types.ReceiptTypeRead, WhatsAppReceiptSubmitted
	default:
		return WhatsAppReceiptPrivacyUnknown
	}
	if !permit() {
		return WhatsAppReceiptWithheld
	}
	// If a write errors, the caller can't know how much was sent. Never retry it automatically.
	if err := client.MarkRead(ctx, []types.MessageID{parsed.ID}, time.Now(), parsed.Chat, parsed.Sender, kind); err != nil {
		return WhatsAppReceiptUnconfirmed
	}
	return result
}

// whatsAppPresenceTTL bounds an available update; WhatsApp sends unavailable when the contact
// leaves, and mux subscribes again on resume.
const whatsAppPresenceTTL = 30 * time.Minute

// whatsAppPresence maps a contact's presence update. Only available counts as online; last seen
// is not presence (chat-networks.md "Contact presence").
func whatsAppPresence(v *events.Presence, now time.Time) (ContactPresenceEvent, bool) {
	id := waid.MakeUserID(v.From.ToNonAD())
	if id == "" {
		return ContactPresenceEvent{}, false
	}
	p := ContactPresence{NativeID: string(id), Online: !v.Unavailable}
	if p.Online {
		p.Expires = now.Add(whatsAppPresenceTTL)
	}
	return ContactPresenceEvent{Network: "whatsapp", Contacts: []ContactPresence{p}}, true
}

// WhatsAppSendPresence sends the user's own available or unavailable presence on the linked
// session. Callers ask presence.MayBroadcast first (safety.md "Incognito and presence").
func WhatsAppSendPresence(ctx context.Context, login *bridgev2.UserLogin, available bool) error {
	wc, ok := login.Client.(*whatsapp.WhatsAppClient)
	if !ok || wc.Client == nil || !wc.Client.IsLoggedIn() {
		return errors.New("WhatsApp is not connected")
	}
	presence := types.PresenceUnavailable
	if available {
		presence = types.PresenceAvailable
	}
	return wc.Client.SendPresence(ctx, presence)
}

// WhatsAppSubscribePresence asks WhatsApp for these contacts' presence. WhatsApp answers only
// while the user is available and their own Last seen and online privacy allows it.
func WhatsAppSubscribePresence(ctx context.Context, login *bridgev2.UserLogin, nativeIDs []string) (int, error) {
	wc, ok := login.Client.(*whatsapp.WhatsAppClient)
	if !ok || wc.Client == nil || !wc.Client.IsLoggedIn() {
		return 0, errors.New("WhatsApp is not connected")
	}
	n := 0
	for _, native := range nativeIDs {
		jid := waid.ParseUserID(networkid.UserID(native))
		if jid.IsEmpty() || (jid.Server != types.DefaultUserServer && jid.Server != types.HiddenUserServer) {
			continue
		}
		if err := wc.Client.SubscribePresence(ctx, jid); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// whatsAppOfferIsVideo reports whether a CallOffer's node offers video: a <video> child in the
// offer **[unverified against a live video call]**.
func whatsAppOfferIsVideo(node *waBinary.Node) bool {
	if node == nil {
		return false
	}
	if _, ok := node.GetOptionalChildByTag("video"); ok {
		return true
	}
	for _, child := range node.GetChildren() {
		if child.Tag == "video" {
			return true
		}
	}
	return false
}
