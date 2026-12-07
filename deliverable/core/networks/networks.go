// Package networks knows the bridgev2 connectors linked into the core and how to configure each.
package networks

import (
	"context"
	"fmt"
	"sort"
	"time"

	"gopkg.in/yaml.v3"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/bridgeconfig"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
	"most/core/directory"
	"most/core/presence"
	"most/core/secrets"
)

// Settings holds the user-provided values some networks need.
type Settings struct {
	Telegram struct {
		APIID   int    `json:"api_id"`
		APIHash string `json:"api_hash,omitempty"`
	} `json:"telegram"`
	DeviceName string `json:"device_name,omitempty"`
	// Slack and LinkedIn options from the network settings screen (login-and-health.md "Network
	// settings"); they take effect when the bridge next starts.
	Slack struct {
		// UnmuteChannels turns off "Mute channels by default".
		UnmuteChannels bool `json:"unmute_channels,omitempty"`
	} `json:"slack,omitzero"`
	LinkedIn struct {
		// SyncConversations is how many recent conversations a sync fetches; 0 keeps the default.
		SyncConversations int `json:"sync_conversations,omitempty"`
	} `json:"linkedin,omitzero"`
	// Matrix options (matrix.md "Network settings").
	Matrix struct {
		// PrivateReceipts marks chats read with private receipts.
		PrivateReceipts bool `json:"private_receipts,omitempty"`
		// UnmuteLargeRooms turns off "Mute large rooms by default".
		UnmuteLargeRooms bool `json:"unmute_large_rooms,omitempty"`
	} `json:"matrix,omitzero"`
	// MatrixPickleKey reads the key of Matrix's encryption store from the core's secret store. The
	// core sets it; it is never saved with the settings.
	MatrixPickleKey func() ([]byte, error) `json:"-"`
	// Secrets is the core's secret store, for connectors that keep their logins' secrets there
	// (data-model.md "Secrets"). The core sets it; it is never saved with the settings.
	Secrets secrets.Store `json:"-"`
	// ProfileAbout passes a profile update the already connected account received. It never
	// persists in settings or requests additional profile information.
	ProfileAbout func(ProfileAboutEvent) `json:"-"`
	// ContactPresence passes contact presence the already connected account received
	// (chat-networks.md "Contact presence"). It never sends or requests presence.
	ContactPresence func(ContactPresenceEvent) `json:"-"`
	// ChatCustomization passes the chat customizations (theme, quick reaction, nicknames) an already
	// connected account received (chat-networks.md "Chat customizations"). It never sends or
	// requests anything.
	ChatCustomization func(ChatCustomizationEvent) `json:"-"`
	// ChatThemes passes the theme catalogue rows a network sent, for the chats that name them.
	ChatThemes func(ChatThemesEvent) `json:"-"`
	// MayBroadcast answers a connector that announces something by itself: session availability,
	// or an automatic delivery receipt in chat (empty when it belongs to no chat). It applies
	// presence.MayBroadcast to the current Incognito state (safety.md "Incognito and presence").
	// Nil, in tests that build a connector alone, refuses everything.
	MayBroadcast  func(kind presence.Kind, network string, chat networkid.PortalKey) bool `json:"-"`
	NearbyChanged func()                                                                  `json:"-"`
	// The Incognito inbox and its global settings (chat-networks.md "Incognito").
	Incognito                bool  `json:"incognito,omitempty"`
	StoryIncognito           bool  `json:"story_incognito,omitempty"`
	SuppressReadReceipts     *bool `json:"suppress_read_receipts,omitempty"`
	SuppressTypingIndicators *bool `json:"suppress_typing_indicators,omitempty"`
	HideReceiptBanner        bool  `json:"hide_receipt_banner,omitempty"`
	// FetchLinkPreviews lets the app fetch OpenGraph tags for links without a network preview
	// (chat-networks.md "Link previews"). Off by default: the site sees the phone's IP.
	FetchLinkPreviews bool `json:"fetch_link_previews,omitempty"`
	// One-time codes (views.md "One-time codes"): detection is on unless OTPOff; copying them
	// automatically is off unless OTPAutoCopy.
	OTPOff      bool `json:"otp_off,omitempty"`
	OTPAutoCopy bool `json:"otp_auto_copy,omitempty"`
	// Links (links.md "Settings"): the warning sheet is on unless LinkWarnOff; links open in the
	// in-app browser unless LinkOpenBrowser; the sheets show unwrapped redirects unless
	// LinkUnwrapOff; the Safe Browsing check is off unless SafeBrowsing.
	LinkWarnOff     bool `json:"link_warn_off,omitempty"`
	LinkOpenBrowser bool `json:"link_open_browser,omitempty"`
	LinkUnwrapOff   bool `json:"link_unwrap_off,omitempty"`
	SafeBrowsing    bool `json:"safe_browsing,omitempty"`
}

// ProfileAboutEvent is the provider's own About field tied to its verified identity keys.
type ProfileAboutEvent struct {
	Network   string
	Login     *bridgev2.UserLogin
	NativeIDs []string
	Text      string
	Updated   time.Time
	Expires   time.Time
}

// mayBroadcast asks s.MayBroadcast, refusing when it is not set.
func (s *Settings) mayBroadcast(kind presence.Kind, network string, chat networkid.PortalKey) bool {
	if s == nil || s.MayBroadcast == nil {
		return false
	}
	return s.MayBroadcast(kind, network, chat)
}

// BroadcastRefresher is a network client that applies a changed MayBroadcast answer to its live
// session itself, such as XMPP replacing its session to go quiet.
type BroadcastRefresher interface {
	RefreshBroadcast()
}

// ContactPresenceEvent is one batch of received contact presence. Reset drops the
// account's earlier presence before Contacts apply.
type ContactPresenceEvent struct {
	Network  string
	Login    *bridgev2.UserLogin
	Reset    bool
	Contacts []ContactPresence
	// Connected marks a session that just (re)connected, so the core can decide its own
	// presence again.
	Connected bool
}

// OwnPresence holds the connector calls that send the user's own presence or ask for others'.
// A build without the network leaves them nil. Callers ask presence.MayBroadcast first.
var OwnPresence struct {
	WhatsAppSend      func(ctx context.Context, login *bridgev2.UserLogin, available bool) error
	WhatsAppSubscribe func(ctx context.Context, login *bridgev2.UserLogin, nativeIDs []string) (int, error)
}

// ContactPresence is one contact's state. Online is false for every non-online state.
type ContactPresence struct {
	NativeID string
	Online   bool
	Expires  time.Time
}

// Explicit receipts follow confirmed posts in Mux instead of running before every bridge event.
func explicitReadCapabilities(caps *bridgev2.NetworkGeneralCapabilities) *bridgev2.NetworkGeneralCapabilities {
	copy := *caps
	copy.ImplicitReadReceipts = false
	return &copy
}

// Network is one linked chat network.
type ProfileAboutSnapshot struct {
	NativeID string
	Text     string
	Expires  time.Time
}

type Network struct {
	// ID is both the bridgev2 bridge ID and the most_account network name.
	ID          string
	DisplayName string
	// NeedsConfig explains what the user must provide before the network can start ("" = ready).
	NeedsConfig func(s *Settings) string
	// New builds a fresh, configured connector.
	New func(s *Settings) (bridgev2.NetworkConnector, error)
	// CachedProfileAbout reads provider text already stored by this login for an exact DM.
	CachedProfileAbout func(context.Context, *bridgev2.UserLogin, networkid.PortalID) (string, error)
	// FetchProfileAbout is a user-initiated read for an exact DM. It returns the peer identity and text.
	FetchProfileAbout func(context.Context, *bridgev2.UserLogin, networkid.PortalID) (ProfileAboutSnapshot, error)
	// FetchChatLook is a read when the user opens an exact DM: the chat's theme and wallpaper from
	// the peer's full profile (chat-networks.md "Telegram"). The event names no portal.
	FetchChatLook func(context.Context, *bridgev2.UserLogin, networkid.PortalID) (ChatCustomizationEvent, error)
	// Wake checks one login's connection after the phone woke or changed network (apps.md), or is
	// nil when the network checks itself.
	Wake func(ctx context.Context, login *bridgev2.UserLogin) WakeResult
	// Reset reconnects a login whose keepalive went unanswered, in the network's own lightweight
	// way, or is nil to have the core recreate the login's client.
	Reset SoftReset
	// LoginFlows lists the connector's login flow IDs most offers, in the order most offers them, or
	// is nil to offer them all in the connector's order (login-and-health.md).
	LoginFlows []string
	// FlowLabels replaces the name and description of some offered flows, by flow ID.
	FlowLabels map[string]bridgev2.LoginFlow
	// FlowNames gives offered flows most's own names, by flow ID (login-and-health.md).
	FlowNames map[string]string
	// Recommended is the flow most recommends and a one-line reason (login-and-health.md "Sign-in
	// methods"); the Accounts sheet lists it first, marked Recommended.
	Recommended     string
	RecommendReason string
	// AdjustLoginStep, when set, adds most's own hints or defaults to a connector's login step
	// before the UI sees it (login-and-health.md). It must still collect the same fields.
	AdjustLoginStep func(step *bridgev2.LoginStep)
	// CookieDesktop, when set, names the pages of the network's cookie steps that the web view
	// loads as a desktop site; every other page keeps the web view's own user agent
	// (login-and-health.md).
	CookieDesktop *DesktopPages
	// CookieAccounts, when set, tells the network's cookie steps how to find the signed-in
	// accounts for the confirmation sheet and which one the connector can use
	// (login-and-health.md "Confirming the account").
	CookieAccounts *AccountPicker
	// CookieFallback, when set, is the flow a failed cookie step offers as its other way to sign in
	// (login-and-health.md "Login errors"), such as Google Chat's paste flow.
	CookieFallback string
	// AccountName, when set, turns a login's remote name into the account's name
	// (login-and-health.md "Several accounts per network").
	AccountName func(remoteName string) string
	// Directory, when set, reads one page of the account's directory where the connector lists no
	// contacts (directory.md "Directory sources"): from cursor ("" first), up to size entries.
	Directory func(ctx context.Context, login *bridgev2.UserLogin, cursor string, size int) (directory.Page, error)
	// AdjustBridge, when set, changes the shared bridge config for this network only.
	AdjustBridge func(cfg *bridgeconfig.BridgeConfig)
	// StartMuted, when set, reports from a new room's m.bridge info whether its conversation starts
	// muted on this device, such as Discord's guild channels (chat-networks.md "Discord").
	StartMuted func(info *event.BridgeEventContent) bool
	// Spaces, when set, lists the account's spaces the user can choose to bridge, such as Discord's
	// guilds, and SetSpace picks one (chat-networks.md "Discord"). The choice takes effect when the
	// account next connects.
	Spaces   func(login *bridgev2.UserLogin) ([]Space, error)
	SetSpace func(ctx context.Context, login *bridgev2.UserLogin, spaceID string, bridged bool) error
	// Requests, when set, lists the account's pending requests that are not chats (requests.md):
	// Discord friend requests, Reddit chat requests. It reads what the connector already holds and
	// makes no request to the network.
	Requests func(ctx context.Context, login *bridgev2.UserLogin) ([]PolledRequest, error)
	// AnswerRequest, when set, accepts or declines one of them, only on the user's tap.
	AnswerRequest func(ctx context.Context, login *bridgev2.UserLogin, kind, nativeID string, accept bool) error
	// AcceptMessageRequest, when set, accepts a pending message request whose connector has no
	// accept call of its own (requests.md), only on the user's tap.
	AcceptMessageRequest func(ctx context.Context, login *bridgev2.UserLogin, portal *bridgev2.Portal) error
	// OwnHandle, when set, reads the account's own public handle that the connector's remote
	// profile lacks, for the user's Connect codes (views.md "Connect"): LinkedIn's public profile
	// slug, Signal's username link.
	OwnHandle func(ctx context.Context, login *bridgev2.UserLogin) (OwnHandle, error)
	// PublicHandles, when set, reads other members' public handles that search results lack, in one
	// request, by user ID: LinkedIn's public profile slugs (data-exports.md "File imports"). Core
	// calls it for a member the user opened, or in small background batches, under the lookup
	// budget. A member without a handle is absent from the result.
	PublicHandles func(ctx context.Context, login *bridgev2.UserLogin, userIDs []string) (map[string]string, error)
	// LAN, when set, marks a network that runs on the local network's multicast, such as Bonjour
	// chat (xmpp.md "Bonjour chat"): the app holds Android's multicast lock and hands it the Wi-Fi
	// link only while it wants one.
	LAN *LANHooks
	// BenignErrors are error lines the connector logs that are expected in most, each given as the
	// texts the line must all contain; the core logs them at debug level instead.
	BenignErrors [][]string
	// KeepaliveWanted, when set, reports whether a login needs the shared keepalive now, such as
	// an IRC login whose connection is open; nil means every login with a Wake does.
	KeepaliveWanted func(login *bridgev2.UserLogin) bool
	// AppVisible, when set, tells the network's connector whether the app is on screen
	// (core-api.md "app.visible"), for connections kept only while the app is open (irc.md).
	AppVisible func(br *bridgev2.Bridge, visible bool)
	// LiveLocation, when set, sends live locations (location-sharing.md "Sending"); only on the
	// user's Share tap.
	LiveLocation *LiveSender
	// CanMentionUser checks local connector data needed to turn a joined ghost into a native
	// mention. A nil hook means the connector needs only the joined ghost's ID.
	CanMentionUser func(context.Context, bridgev2.NetworkAPI, networkid.UserID) bool
	// InvitesAsRequests, when set, makes a room the user is only invited to a pending request that
	// Requests accepts by joining and declines by leaving, such as a Google Chat space invitation
	// (requests.md). The network must bridge the user's leave (AdjustBridge) for Decline to reach it.
	InvitesAsRequests bool
	// CanKeepRevokedContent checks bridge-native metadata before keeping a confirmed revoke.
	CanKeepRevokedContent func(metadata any) bool
	// Caps is the network's row in the capabilities table (capabilities.go, networks.md),
	// attached by register.
	Caps Capabilities
}

// DesktopPages are the pages of a cookie step the web view loads as a desktop site with
// UserAgent: those whose URL matches URLPattern. When a page offers the network's phone app instead
// of its web client (AppPagePattern matches its text), the web view loads URL as a desktop site.
type DesktopPages struct {
	URLPattern     string `json:"url_pattern"`
	UserAgent      string `json:"user_agent"`
	URL            string `json:"url"`
	AppPagePattern string `json:"app_page_pattern,omitempty"`
}

// AccountPicker is how a cookie step finds and picks the signed-in account. Probe is a JavaScript
// expression run in the page once the required values are there, whose promise resolves to
// {accounts: [{index, name, email}], current}; what it finds is shown on the device only, never
// sent to the core or logged. UsableIndex, when set, is the only account index the connector can
// use; picking another loads SwitchURL followed by the URL-encoded SwitchContinue, with {email}
// replaced, which signs the login browser in to only that account. Isolated runs the step in its own
// web view profile, so the sign-ins of the user's other apps and steps are not in it.
type AccountPicker struct {
	Probe          string `json:"probe,omitempty"`
	UsableIndex    string `json:"usable_index,omitempty"`
	SwitchURL      string `json:"switch_url,omitempty"`
	SwitchContinue string `json:"switch_continue,omitempty"`
	Isolated       bool   `json:"isolated,omitempty"`
}

// BenignErrors lists every linked network's benign error lines, each with its network's ID first.
func BenignErrors() [][]string {
	var out [][]string
	for _, id := range IDs() {
		for _, texts := range registry[id].BenignErrors {
			out = append(out, append([]string{`"network":"` + id + `"`}, texts...))
		}
	}
	return out
}

// LANHooks connect a local-network connector to the app's Wi-Fi link (xmpp.md "Bonjour chat").
type LANHooks struct {
	// Want reports whether the connector wants the link (it has an account) and its mode: "open"
	// runs only while the app is on screen, "always" also in the background.
	Want func(connector bridgev2.NetworkConnector) (want bool, mode string)
	// SetLink hands the connector the Wi-Fi link to use, or nil to stop it.
	SetLink func(connector bridgev2.NetworkConnector, link *LANLink)
}

// LANLink is the Wi-Fi link the app found: its interface name and index and its IPv4 addresses.
// The app supplies them because Go can't list interfaces on Android 11 and later.
type LANLink struct {
	Interface string   `json:"interface,omitempty"`
	Index     int      `json:"index,omitempty"`
	IPv4      []string `json:"ipv4,omitempty"`
}

// OwnHandle is an account's own public handle: the username others look it up by, and the
// network's own link to the account when it can't be built from the username.
type OwnHandle struct {
	Username string
	Link     string
}

// PolledRequest is one pending request that is not a chat (requests.md).
type PolledRequest struct {
	Kind     string // store.RequestFriend, store.RequestChat
	NativeID string
	Name     string
	Handle   string
	Avatar   string
	Context  string
	URL      string
	TS       int64 // ms; 0 when the network gives no time
}

// Space is one space of an account (a Discord guild), and whether most bridges it.
type Space struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Bridged bool   `json:"bridged"`
}

// AccountNameOf returns the name most shows for a login with this remote name.
func (n *Network) AccountNameOf(remoteName string) string {
	if n == nil || n.AccountName == nil || remoteName == "" {
		return remoteName
	}
	return n.AccountName(remoteName)
}

// Flows returns the connector's login flows that most offers, in the order it offers them.
func (n *Network) Flows(connector bridgev2.NetworkConnector) []bridgev2.LoginFlow {
	all := connector.GetLoginFlows()
	out := all
	if n.LoginFlows != nil {
		out = make([]bridgev2.LoginFlow, 0, len(n.LoginFlows))
		for _, id := range n.LoginFlows {
			for _, f := range all {
				if f.ID == id {
					out = append(out, f)
				}
			}
		}
	}
	if n.FlowLabels != nil || n.FlowNames != nil {
		out = append([]bridgev2.LoginFlow(nil), out...)
		for i := range out {
			if l, ok := n.FlowLabels[out[i].ID]; ok {
				out[i].Name, out[i].Description = l.Name, l.Description
			}
			if name, ok := n.FlowNames[out[i].ID]; ok {
				out[i].Name = name
			}
		}
	}
	return out
}

// OffersFlow reports whether most offers the login flow.
func (n *Network) OffersFlow(flowID string) bool {
	if n.LoginFlows == nil {
		return true
	}
	for _, id := range n.LoginFlows {
		if id == flowID {
			return true
		}
	}
	return false
}

var registry = map[string]*Network{}

func register(n *Network) {
	if _, ok := registry[n.ID]; ok {
		panic("network registered twice: " + n.ID)
	}
	if n.NeedsConfig == nil {
		n.NeedsConfig = func(*Settings) string { return "" }
	}
	n.Caps = declared[n.ID] // TestEveryNetworkDeclaresEveryCapability checks every network has a row
	registry[n.ID] = n
}

// Get returns a linked network by ID.
func Get(id string) (*Network, error) {
	n, ok := registry[id]
	if !ok {
		return nil, fmt.Errorf("network %q is not linked into this build (have %v)", id, IDs())
	}
	return n, nil
}

// IDs lists the linked networks in a stable order.
func IDs() []string {
	order := map[string]int{"whatsapp": 0, "telegram": 1, "messenger": 2, "gmessages": 3, "linkedin": 4, "slack": 5}
	ids := make([]string, 0, len(registry))
	for id := range registry {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		oi, iok := order[ids[i]]
		oj, jok := order[ids[j]]
		if iok && jok {
			return oi < oj
		} else if iok != jok {
			return iok
		}
		return ids[i] < ids[j]
	})
	return ids
}

// loadDefaults fills a connector's config struct from its built-in example config.
func loadDefaults[T any](connector bridgev2.NetworkConnector) (*T, error) {
	example, data, _ := connector.GetConfig()
	cfg, ok := data.(*T)
	if !ok {
		return nil, fmt.Errorf("unexpected config type %T", data)
	}
	if err := yaml.Unmarshal([]byte(example), cfg); err != nil {
		return nil, fmt.Errorf("failed to parse default config: %w", err)
	}
	return cfg, nil
}

// BridgeConfig is the bridgev2 configuration shared by every network.
func BridgeConfig(commandPrefix string) *bridgeconfig.BridgeConfig {
	return &bridgeconfig.BridgeConfig{
		CommandPrefix:             commandPrefix,
		PersonalFilteringSpaces:   false,
		PrivateChatPortalMeta:     true,
		SplitPortals:              true,
		NoBridgeInfoStateKey:      true,
		BridgeStatusNotices:       "none",
		BridgeMatrixLeave:         false,
		DeduplicateMatrixMessages: true,
		CrossRoomReplies:          true,
		KickMatrixUsers:           false,
		EnableSendStateRequests:   false,
		PhoneNumbersInProfile:     true,
		// Network pins and archives reach mux as tags; mux applies only their changes (views.md
		// "Network pins and archives").
		OnlyBridgeTags: []event.RoomTag{event.RoomTagFavourite, event.RoomTagLowPriority},
		Permissions: bridgeconfig.PermissionConfig{
			"*": {SendEvents: true, Commands: false, Login: true, DoublePuppet: true, Admin: true},
		},
		// Human-like history: about what a phone app loads at first, no background paging.
		Backfill: bridgeconfig.BackfillConfig{
			Enabled:              true,
			MaxInitialMessages:   50,
			MaxCatchupMessages:   500,
			UnreadHoursThreshold: 720,
		},
	}
}
