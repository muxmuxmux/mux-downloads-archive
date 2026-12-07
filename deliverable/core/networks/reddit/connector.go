// Package reddit is most's own bridgev2 connector for Reddit Chat (chat-networks.md "Reddit").
//
// Reddit Chat runs on Matrix, on Reddit's homeserver matrix.redditspace.com. The connector is a
// Matrix client of that homeserver, built on mautrix-go's client, the way Reddit's web client is:
// the user's Reddit session cookies mint a chat token on the chat page, the token logs in with
// Reddit's com.reddit.token flow, and a long-poll /sync delivers the chats.
package reddit

import (
	"context"
	"net/http"
	"time"

	"go.mau.fi/util/configupgrade"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/id"
)

// Reddit's chat homeserver and web site.
const (
	DefaultHomeserver = "https://matrix.redditspace.com"
	DefaultWebURL     = "https://www.reddit.com"
)

// LoginFlowIDBrowser is the only login flow: a cookie step on Reddit's chat page.
const LoginFlowIDBrowser = "browser"

// RedditConnector is the bridgev2 network connector for Reddit Chat.
type RedditConnector struct {
	br *bridgev2.Bridge

	// HomeserverURL and WebURL are Reddit's; tests point them at fakes.
	HomeserverURL string
	WebURL        string
	// UserAgent is the desktop browser user agent of the login web view and of every request, so
	// Reddit sees one browser.
	UserAgent string
	// MuteChannels starts subreddit chat channels muted (chat-networks.md "Conversations").
	MuteChannels bool
	// HTTPClient, when set, carries every request (tests).
	HTTPClient *http.Client
	// SyncTimeout is the long-poll timeout of /sync.
	SyncTimeout time.Duration
}

var _ bridgev2.NetworkConnector = (*RedditConnector)(nil)

// New returns a connector for Reddit's real servers.
func New(userAgent string) *RedditConnector {
	return &RedditConnector{
		HomeserverURL: DefaultHomeserver,
		WebURL:        DefaultWebURL,
		UserAgent:     userAgent,
		MuteChannels:  true,
		SyncTimeout:   30 * time.Second,
	}
}

func (rc *RedditConnector) Init(br *bridgev2.Bridge)        { rc.br = br }
func (rc *RedditConnector) Start(ctx context.Context) error { return nil }

func (rc *RedditConnector) GetName() bridgev2.BridgeName {
	return bridgev2.BridgeName{
		DisplayName:      "Reddit",
		NetworkURL:       "https://www.reddit.com/chat",
		NetworkIcon:      "",
		NetworkID:        "reddit",
		BeeperBridgeType: "reddit",
		DefaultPort:      29340,
	}
}

func (rc *RedditConnector) GetDBMetaTypes() database.MetaTypes {
	return database.MetaTypes{
		UserLogin: func() any { return &UserLoginMetadata{} },
		Reaction:  func() any { return &ReactionMetadata{} },
	}
}

func (rc *RedditConnector) GetCapabilities() *bridgev2.NetworkGeneralCapabilities {
	return &bridgev2.NetworkGeneralCapabilities{}
}

func (rc *RedditConnector) GetConfig() (string, any, configupgrade.Upgrader) {
	return "", nil, configupgrade.NoopUpgrader
}

func (rc *RedditConnector) GetBridgeInfoVersion() (info, capabilities int) { return 1, 1 }

func (rc *RedditConnector) LoadUserLogin(ctx context.Context, login *bridgev2.UserLogin) error {
	login.Client = newClient(rc, login)
	return nil
}

// UserLoginMetadata is what a login keeps: Reddit's session cookies and the current chat session.
// It never holds a password.
type UserLoginMetadata struct {
	Cookies     map[string]string `json:"cookies"`
	AccessToken string            `json:"access_token"`
	// TokenExpires is when the chat token expires, in Unix milliseconds.
	TokenExpires int64       `json:"token_expires"`
	UserID       id.UserID   `json:"user_id"`
	DeviceID     id.DeviceID `json:"device_id"`
	Username     string      `json:"username"`
	NextBatch    string      `json:"next_batch,omitempty"`
	// Invites are the pending chat requests (requests.md), by room: they arrive once in the chat
	// sync, so they are kept here until the room is joined or left (on Reddit).
	Invites map[id.RoomID]*ChatRequest `json:"invites,omitempty"`
}

// ChatRequest is one pending Reddit chat request, from its invite's stripped state.
type ChatRequest struct {
	Inviter     id.UserID `json:"inviter"`
	InviterName string    `json:"inviter_name,omitempty"`
	RoomName    string    `json:"room_name,omitempty"`
	TS          int64     `json:"ts,omitempty"`
}

// ReactionMetadata remembers the Reddit event of a reaction, so removing it can redact it and a
// redaction from Reddit can find it.
type ReactionMetadata struct {
	EventID id.EventID `json:"event_id"`
}

// transport is the HTTP transport of every request.
func (rc *RedditConnector) transport() http.RoundTripper {
	if rc.HTTPClient != nil && rc.HTTPClient.Transport != nil {
		return rc.HTTPClient.Transport
	}
	return http.DefaultTransport
}

// newMatrixClient is a client of Reddit's homeserver with the browser user agent.
func (rc *RedditConnector) newMatrixClient(userID id.UserID, accessToken string) (*mautrix.Client, error) {
	cli, err := mautrix.NewClient(rc.HomeserverURL, userID, accessToken)
	if err != nil {
		return nil, err
	}
	cli.UserAgent = rc.UserAgent
	cli.Client = &http.Client{Transport: rc.transport(), Timeout: rc.SyncTimeout + time.Minute}
	cli.DefaultHTTPRetries = 0
	return cli, nil
}

// GhostID is the bridgev2 user ID of a Reddit Matrix user: the localpart, "t2_<id>".
func GhostID(userID id.UserID) networkid.UserID {
	return networkid.UserID(userID.Localpart())
}

// SystemUser is Reddit's own system account.
const SystemUser networkid.UserID = "t2_1qwk"
