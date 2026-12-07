// Package irc is most's own bridgev2 connector for IRC (irc.md).
//
// Each login connects to one IRC server or bouncer with ergochat/irc-go's ircevent connection
// (TLS, SASL, IRCv3 capabilities, batches, labeled responses). A soju bouncer with the
// soju.im/bouncer-networks extension gives one connection per upstream network under the same
// login. Channels are group portals, queries are DM portals, and nicks are ghosts.
package irc

import (
	"context"
	"crypto/x509"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"go.mau.fi/util/configupgrade"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
)

// Network is the bridge ID and most_account network of IRC.
const Network = "irc"

// Connection choices (irc.md "Battery and connection").
const (
	StayOpen   = "open"   // connected only while most is open
	StayAlways = "always" // connected in the background too
)

// Sign-in methods of a login (irc.md "Accounts and login").
const (
	AuthNone         = "none"
	AuthSASLPlain    = "sasl_plain"
	AuthSASLExternal = "sasl_external"
	AuthCertFP       = "certfp"
	AuthNickServ     = "nickserv"
	AuthServerPass   = "pass"
)

// IRCConnector is the bridgev2 network connector for IRC.
type IRCConnector struct {
	br *bridgev2.Bridge

	// DialContext, when set, opens every TCP connection (tests).
	DialContext func(ctx context.Context, network, addr string) (net.Conn, error)
	// RootCAs, when set, replaces the system roots for TLS (tests).
	RootCAs *x509.CertPool
	// PauseAfter is how long after the core reports most hidden a While most is open connection
	// closes. The core already reports it after the shared nearby grace (battery.md "Nearby features
	// after leaving the app"), so it is 0 outside tests.
	PauseAfter time.Duration
	// ReconnectEvery is the shortest time between two connection attempts of one network.
	ReconnectEvery time.Duration
	// Timeout bounds registration, history and labeled requests.
	Timeout time.Duration

	visible atomic.Bool

	mu      sync.Mutex
	clients map[networkid.UserLoginID]*IRCClient
}

var _ bridgev2.NetworkConnector = (*IRCConnector)(nil)

// New returns a connector with the default timings.
func New() *IRCConnector {
	return &IRCConnector{
		PauseAfter:     0,
		ReconnectEvery: time.Minute,
		Timeout:        30 * time.Second,
		clients:        map[networkid.UserLoginID]*IRCClient{},
	}
}

func (ic *IRCConnector) Init(br *bridgev2.Bridge)        { ic.br = br }
func (ic *IRCConnector) Start(ctx context.Context) error { return nil }

func (ic *IRCConnector) GetName() bridgev2.BridgeName {
	return bridgev2.BridgeName{
		DisplayName:      "IRC",
		NetworkURL:       "https://ircv3.net",
		NetworkID:        Network,
		BeeperBridgeType: Network,
		DefaultPort:      29341,
	}
}

func (ic *IRCConnector) GetDBMetaTypes() database.MetaTypes {
	return database.MetaTypes{
		UserLogin: func() any { return &UserLoginMetadata{} },
	}
}

func (ic *IRCConnector) GetCapabilities() *bridgev2.NetworkGeneralCapabilities {
	return &bridgev2.NetworkGeneralCapabilities{
		Provisioning: bridgev2.ProvisioningCapabilities{
			ResolveIdentifier: bridgev2.ResolveIdentifierCapabilities{CreateDM: true, LookupUsername: true},
		},
		// +typing=active lasts 6 s at the receiver; repeat it while the user types.
		TypingRepeatInterval: 4 * time.Second,
	}
}

func (ic *IRCConnector) GetConfig() (string, any, configupgrade.Upgrader) {
	return "", nil, configupgrade.NoopUpgrader
}

func (ic *IRCConnector) GetBridgeInfoVersion() (info, capabilities int) { return 1, 1 }

func (ic *IRCConnector) LoadUserLogin(ctx context.Context, login *bridgev2.UserLogin) error {
	c := newClient(ic, login)
	ic.mu.Lock()
	if ic.clients == nil {
		ic.clients = map[networkid.UserLoginID]*IRCClient{}
	}
	ic.clients[login.ID] = c
	ic.mu.Unlock()
	login.Client = c
	return nil
}

// SetVisible tells the connector whether most is on the screen (core-api.md "app.visible"):
// While most is open connections open when it is, and close a while after it is not.
func (ic *IRCConnector) SetVisible(visible bool) {
	if ic.visible.Swap(visible) == visible {
		return
	}
	ic.mu.Lock()
	clients := make([]*IRCClient, 0, len(ic.clients))
	for _, c := range ic.clients {
		clients = append(clients, c)
	}
	ic.mu.Unlock()
	for _, c := range clients {
		c.visibilityChanged()
	}
}

// Visible reports whether most is on the screen, as the connector last heard.
func (ic *IRCConnector) Visible() bool { return ic.visible.Load() }

func (ic *IRCConnector) forget(c *IRCClient) {
	ic.mu.Lock()
	if ic.clients[c.login.ID] == c {
		delete(ic.clients, c.login.ID)
	}
	ic.mu.Unlock()
}

// UserLoginMetadata is what a login keeps: where to connect, how to sign in, and the channels the
// user joined. The password and certificate never reach the log.
type UserLoginMetadata struct {
	Flow     string   `json:"flow"`
	Host     string   `json:"host"`
	Port     int      `json:"port"`
	TLS      bool     `json:"tls"`
	Nick     string   `json:"nick"`
	Auth     string   `json:"auth"`
	Account  string   `json:"account,omitempty"`
	Password string   `json:"password,omitempty"`
	CertPEM  string   `json:"cert_pem,omitempty"`
	Channels []string `json:"channels,omitempty"`
	Stay     string   `json:"stay"`

	// Bouncer is set for the Bouncer method; BouncerAuth is how it accepted the login ("sasl" or
	// "pass"), and Networks the soju networks it listed.
	Bouncer     bool             `json:"bouncer,omitempty"`
	BouncerAuth string           `json:"bouncer_auth,omitempty"`
	Networks    []BouncerNetwork `json:"networks,omitempty"`

	// NetworkName is the server's NETWORK name ("Libera.Chat").
	NetworkName string `json:"network_name,omitempty"`
	// What the server offered at the last connection: client tags (replies, reactions), read
	// markers and chathistory. They decide the conversations' capabilities while disconnected.
	Tags       bool `json:"tags,omitempty"`
	ReadMarker bool `json:"read_marker,omitempty"`
	History    bool `json:"history,omitempty"`
	// LastSeen is when a connection of this login last heard from the server, in Unix
	// milliseconds, for chathistory TARGETS and ZNC playback.
	LastSeen int64 `json:"last_seen,omitempty"`
}

// BouncerNetwork is one upstream network of a soju bouncer.
type BouncerNetwork struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Host string `json:"host,omitempty"`
}
