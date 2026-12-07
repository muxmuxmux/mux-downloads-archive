//go:build goolm

// Package matrix is most's own bridgev2 connector for the user's real Matrix accounts, on any
// homeserver (matrix.md).
//
// It is a plain Matrix client built on mautrix-go, with end-to-end encryption through mautrix-go's
// crypto package (goolm). It has nothing to do with localmx, the fake homeserver the bridges write
// into: localmx maps this connector's rooms to conversations like any other connector's.
package matrix

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"go.mau.fi/util/configupgrade"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/id"
)

// Login flow IDs (matrix.md "Login").
const (
	LoginFlowIDPassword = "password"
	LoginFlowIDSSO      = "sso"
)

// DefaultServer pre-fills the homeserver field.
const DefaultServer = "matrix.org"

// LargeRoom is the member count above which a new group starts muted (matrix.md "Conversations").
const LargeRoom = 20

// MatrixConnector is the bridgev2 network connector for Matrix accounts.
type MatrixConnector struct {
	br *bridgev2.Bridge

	// DeviceName names this device in the account's session list.
	DeviceName string
	// PrivateReceipts marks chats read with m.read.private instead of m.read.
	PrivateReceipts bool
	// MuteLargeRooms starts new groups with more than LargeRoom members muted.
	MuteLargeRooms bool
	// PickleKey returns the key that encrypts the crypto store's secrets at rest.
	PickleKey func() ([]byte, error)
	// HTTPClient, when set, carries every request (tests).
	HTTPClient *http.Client
	// AllowHTTP lets the homeserver field name a plain http:// server (tests).
	AllowHTTP bool
	// SyncTimeout is the long-poll timeout of /sync.
	SyncTimeout time.Duration
	// KeyWait is how long a missing room key is waited for before it is requested (tests shorten it).
	KeyWait time.Duration
	// OnLive, when set, receives the positions of live locations (location-sharing.md "Matrix").
	OnLive func(LiveUpdate)
	// OnProfileStatus receives the other user's plain status text from this login's sync.
	OnProfileStatus func(*bridgev2.UserLogin, networkid.UserID, string)
	// OnPresence receives whether the other user is online, from presence this login's sync
	// received. Sync itself stays offline, so this never announces the user.
	OnPresence func(*bridgev2.UserLogin, networkid.UserID, bool)
}

var _ bridgev2.NetworkConnector = (*MatrixConnector)(nil)

// New returns a connector with the defaults of matrix.md.
func New(deviceName string, pickleKey func() ([]byte, error)) *MatrixConnector {
	return &MatrixConnector{
		DeviceName:     deviceName,
		MuteLargeRooms: true,
		PickleKey:      pickleKey,
		SyncTimeout:    30 * time.Second,
		KeyWait:        5 * time.Second,
	}
}

func (mc *MatrixConnector) Init(br *bridgev2.Bridge)        { mc.br = br }
func (mc *MatrixConnector) Start(ctx context.Context) error { return nil }

func (mc *MatrixConnector) GetName() bridgev2.BridgeName {
	return bridgev2.BridgeName{
		DisplayName:      "Matrix",
		NetworkURL:       "https://matrix.org",
		NetworkID:        "matrix",
		BeeperBridgeType: "matrix",
		DefaultPort:      29341,
	}
}

func (mc *MatrixConnector) GetDBMetaTypes() database.MetaTypes {
	return database.MetaTypes{
		UserLogin: func() any { return &UserLoginMetadata{} },
		Message:   func() any { return &MessageMetadata{} },
		Reaction:  func() any { return &ReactionMetadata{} },
	}
}

// GetCapabilities declares only DM creation (Start chat, people.md "Connect and add"): mux opens a
// direct chat with a Matrix user ID on the user's tap or first send, and looks nobody up.
func (mc *MatrixConnector) GetCapabilities() *bridgev2.NetworkGeneralCapabilities {
	return &bridgev2.NetworkGeneralCapabilities{
		Provisioning: bridgev2.ProvisioningCapabilities{
			ResolveIdentifier: bridgev2.ResolveIdentifierCapabilities{CreateDM: true},
		},
	}
}

func (mc *MatrixConnector) GetConfig() (string, any, configupgrade.Upgrader) {
	return "", nil, configupgrade.NoopUpgrader
}

func (mc *MatrixConnector) GetBridgeInfoVersion() (info, capabilities int) { return 1, 1 }

func (mc *MatrixConnector) LoadUserLogin(ctx context.Context, login *bridgev2.UserLogin) error {
	login.Client = newClient(mc, login)
	return nil
}

// UserLoginMetadata is what a login keeps: the homeserver session. It never holds a password or a
// recovery key.
type UserLoginMetadata struct {
	HomeserverURL string      `json:"homeserver_url"`
	AccessToken   string      `json:"access_token"`
	UserID        id.UserID   `json:"user_id"`
	DeviceID      id.DeviceID `json:"device_id"`
	NextBatch     string      `json:"next_batch,omitempty"`
	// Direct is the account's m.direct rooms, each with the other user.
	Direct map[id.RoomID]id.UserID `json:"direct,omitempty"`
	// BackupVersion and BackupKeys describe the last key backup restored with the recovery key.
	BackupVersion id.KeyBackupVersion `json:"backup_version,omitempty"`
	BackupKeys    int                 `json:"backup_keys,omitempty"`
	// Verified is set once the recovery key cross-signed this device.
	Verified bool `json:"verified,omitempty"`
	// Invites are the pending room invitations, read-only Requests (requests.md): they arrive in
	// the sync, so they are kept until the room shows up joined or left.
	Invites map[id.RoomID]*Invite `json:"invites,omitempty"`
	// MarkedUnread and PushMuted are the rooms another client marked unread or muted with a push
	// rule, as last applied; only changes are applied again (matrix.md "Conversations").
	// PushRulesSeen is set once m.push_rules was read.
	MarkedUnread  map[id.RoomID]bool `json:"marked_unread,omitempty"`
	PushMuted     map[id.RoomID]bool `json:"push_muted,omitempty"`
	PushRulesSeen bool               `json:"push_rules_seen,omitempty"`
}

// MessageMetadata marks a message stored as a placeholder because its room key had not arrived:
// the encrypted event, kept until it can be decrypted (matrix.md "Messages waiting for their key").
type MessageMetadata struct {
	SessionID id.SessionID    `json:"session_id,omitempty"`
	Encrypted json.RawMessage `json:"encrypted,omitempty"`
}

// ReactionMetadata remembers the Matrix event of a reaction, so removing it can redact it and a
// redaction can find it.
type ReactionMetadata struct {
	EventID id.EventID `json:"event_id"`
}

// transport is the HTTP transport of every request.
func (mc *MatrixConnector) transport() http.RoundTripper {
	if mc.HTTPClient != nil && mc.HTTPClient.Transport != nil {
		return mc.HTTPClient.Transport
	}
	return http.DefaultTransport
}

// newMatrixClient is a client of a homeserver.
func (mc *MatrixConnector) newMatrixClient(homeserverURL string, userID id.UserID, accessToken string) (*mautrix.Client, error) {
	cli, err := mautrix.NewClient(homeserverURL, userID, accessToken)
	if err != nil {
		return nil, err
	}
	cli.UserAgent = "most/1 " + mautrix.DefaultUserAgent
	cli.Client = &http.Client{Transport: mc.transport(), Timeout: mc.SyncTimeout + time.Minute}
	cli.DefaultHTTPRetries = 0
	return cli, nil
}

// GhostID is the bridgev2 user ID of a Matrix user: the full Matrix ID, since users come from any
// server.
func GhostID(userID id.UserID) networkid.UserID { return networkid.UserID(userID) }

// LoginID is the login ID of an account: its Matrix ID.
func LoginID(userID id.UserID) networkid.UserLoginID { return networkid.UserLoginID(userID) }
