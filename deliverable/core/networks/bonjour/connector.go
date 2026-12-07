// Package bonjour is most's own bridgev2 connector for Bonjour chat, serverless link-local XMPP
// (XEP-0174, xmpp.md "Bonjour chat"): people on the same Wi-Fi who run Pidgin, Adium or another
// Bonjour client, found over mDNS and reached with direct XML streams.
//
// It runs only while the app hands it the Wi-Fi link (the app holds Android's multicast lock
// then), which by default is only while most is on screen.
package bonjour

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"strings"
	"sync"
	"unicode"

	"go.mau.fi/util/configupgrade"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/status"
)

// Network is the network ID.
const Network = "bonjour"

// Login flow, step and field IDs.
const (
	LoginFlowID      = "nickname"
	LoginStepID      = "io.most.bonjour.nickname"
	LoginStepDone    = "io.most.bonjour.complete"
	FieldNickname    = "nickname"
	FieldMode        = "mode"
	ModeOpen         = "open"
	ModeAlways       = "always"
	modeOpenLabel    = "Only while mux is open"
	modeAlwaysLabel  = "Always, also in the background"
	LoginID          = networkid.UserLoginID("local")
	maxNicknameRunes = 32
)

// Link is the Wi-Fi link the app found.
type Link struct {
	Interface string
	Index     int
	IPv4      []net.IP
}

// BonjourConnector is the bridgev2 network connector for Bonjour chat.
type BonjourConnector struct {
	br *bridgev2.Bridge

	// OpenPacketConn opens the mDNS socket on the link; tests replace it with an in-memory one.
	OpenPacketConn func(link *Link) (PacketConn, error)
	// Listen opens the TCP listener peers connect to; tests bind to loopback.
	Listen       func(link *Link) (net.Listener, error)
	PeersChanged func()
	// MayReceipt decides whether an automatic delivery receipt goes out in chat; the core asks
	// the Incognito gate (safety.md "Incognito and presence"). Nil sends none.
	MayReceipt func(chat networkid.PortalKey) bool
	// Away reports whether the advertised status must be away (Incognito). Nil advertises away.
	Away func() bool

	mu     sync.Mutex
	link   *Link
	client *BonjourClient
}

var _ bridgev2.NetworkConnector = (*BonjourConnector)(nil)

// New returns a connector that uses the real network.
func New() *BonjourConnector {
	return &BonjourConnector{OpenPacketConn: openLinkMulticast, Listen: listenLink}
}

// openLinkMulticast opens the real mDNS socket on the link's interface. Without an index (a
// desktop host with no app hook) it falls back to the system's default multicast interface.
func openLinkMulticast(link *Link) (PacketConn, error) {
	var ifi *net.Interface
	if link.Index > 0 {
		ifi = &net.Interface{Index: link.Index, Name: link.Interface, Flags: net.FlagUp | net.FlagMulticast}
	}
	return OpenMulticast(ifi)
}

// listenLink listens on a free TCP port of the link's address.
func listenLink(link *Link) (net.Listener, error) {
	addr := "0.0.0.0:0"
	if len(link.IPv4) == 1 {
		addr = net.JoinHostPort(link.IPv4[0].String(), "0")
	}
	return net.Listen("tcp4", addr)
}

func (bc *BonjourConnector) Init(br *bridgev2.Bridge)        { bc.br = br }
func (bc *BonjourConnector) Start(ctx context.Context) error { return nil }

func (bc *BonjourConnector) GetName() bridgev2.BridgeName {
	return bridgev2.BridgeName{
		DisplayName:      "Bonjour",
		NetworkURL:       "https://xmpp.org/extensions/xep-0174.html",
		NetworkID:        Network,
		BeeperBridgeType: Network,
		DefaultPort:      29341,
	}
}

func (bc *BonjourConnector) GetDBMetaTypes() database.MetaTypes {
	return database.MetaTypes{UserLogin: func() any { return &UserLoginMetadata{} }}
}

func (bc *BonjourConnector) GetCapabilities() *bridgev2.NetworkGeneralCapabilities {
	return &bridgev2.NetworkGeneralCapabilities{}
}

func (bc *BonjourConnector) GetConfig() (string, any, configupgrade.Upgrader) {
	return "", nil, configupgrade.NoopUpgrader
}

func (bc *BonjourConnector) GetBridgeInfoVersion() (info, capabilities int) { return 1, 1 }

// UserLoginMetadata is the one local account: the nickname others see, the host label of this
// device's instance name, and when it runs.
type UserLoginMetadata struct {
	Nickname string `json:"nickname"`
	Host     string `json:"host"`
	Mode     string `json:"mode"`
}

func (bc *BonjourConnector) LoadUserLogin(ctx context.Context, login *bridgev2.UserLogin) error {
	c := newClient(bc, login)
	login.Client = c
	bc.mu.Lock()
	bc.client = c
	bc.mu.Unlock()
	return nil
}

// Want reports whether the connector has an account and so wants the Wi-Fi link, and its mode.
func (bc *BonjourConnector) Want() (bool, string) {
	bc.mu.Lock()
	c := bc.client
	bc.mu.Unlock()
	if c == nil || c.removed.Load() || bc.br == nil || bc.br.GetCachedUserLoginByID(LoginID) == nil {
		return false, ""
	}
	return true, c.meta().Mode
}

// SetLink hands the connector the Wi-Fi link, or nil to stop.
func (bc *BonjourConnector) SetLink(link *Link) {
	bc.mu.Lock()
	bc.link = link
	c := bc.client
	bc.mu.Unlock()
	if c != nil {
		c.linkChanged(link)
	}
}

func (bc *BonjourConnector) currentLink() *Link {
	bc.mu.Lock()
	defer bc.mu.Unlock()
	return bc.link
}

func (bc *BonjourConnector) GetLoginFlows() []bridgev2.LoginFlow {
	return []bridgev2.LoginFlow{{
		ID:          LoginFlowID,
		Name:        "Nickname",
		Description: "Chat with Bonjour clients such as Pidgin on the same Wi-Fi",
	}}
}

func (bc *BonjourConnector) CreateLogin(ctx context.Context, user *bridgev2.User, flowID string) (bridgev2.LoginProcess, error) {
	if flowID != LoginFlowID {
		return nil, bridgev2.ErrInvalidLoginFlowID
	}
	return &nicknameLogin{bc: bc, user: user}, nil
}

// SetupInstructions is the setup step's text (xmpp.md "Bonjour chat"): what it reaches, and its
// privacy and battery costs.
const SetupInstructions = "Bonjour chat finds people on the same Wi-Fi who run Pidgin or another Bonjour (link-local XMPP) client, and chats with them directly, without a server. " +
	"Few apps still speak it: macOS Messages dropped it years ago. " +
	"Everyone on the Wi-Fi can see the name you pick and that this phone is here, and messages travel unencrypted over the local network. " +
	"It only runs while mux is open unless you choose Always, which keeps Wi-Fi multicast awake and costs some battery."

type nicknameLogin struct {
	bc   *BonjourConnector
	user *bridgev2.User
}

var _ bridgev2.LoginProcessUserInput = (*nicknameLogin)(nil)

func (nl *nicknameLogin) Start(ctx context.Context) (*bridgev2.LoginStep, error) {
	return &bridgev2.LoginStep{
		Type:         bridgev2.LoginStepTypeUserInput,
		StepID:       LoginStepID,
		Instructions: SetupInstructions,
		UserInputParams: &bridgev2.LoginUserInputParams{Fields: []bridgev2.LoginInputDataField{{
			Type:        bridgev2.LoginInputFieldTypeUsername,
			ID:          FieldNickname,
			Name:        "Your name on this Wi-Fi",
			Description: "Shown to everyone nearby, up to 32 characters",
		}, {
			Type:    bridgev2.LoginInputFieldTypeSelect,
			ID:      FieldMode,
			Name:    "When",
			Options: []string{modeOpenLabel, modeAlwaysLabel},
		}}},
	}, nil
}

func (nl *nicknameLogin) Cancel() {}

// ParseMode turns the mode field (its label or its value) into a mode; the default is "open".
func ParseMode(s string) string {
	switch strings.TrimSpace(s) {
	case ModeAlways, modeAlwaysLabel:
		return ModeAlways
	default:
		return ModeOpen
	}
}

// CleanNickname trims the nickname to 32 printable characters.
func CleanNickname(s string) string {
	var b strings.Builder
	n := 0
	for _, r := range strings.TrimSpace(s) {
		if !unicode.IsPrint(r) {
			continue
		}
		if n == maxNicknameRunes {
			break
		}
		b.WriteRune(r)
		n++
	}
	return strings.TrimSpace(b.String())
}

// userLabel is the user part of the instance name: the nickname in lowercase letters and digits.
func userLabel(nick string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(nick) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == ' ' || r == '-' || r == '_':
			if b.Len() > 0 && !strings.HasSuffix(b.String(), "-") {
				b.WriteByte('-')
			}
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "most"
	}
	return out
}

func randomHost() string {
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	return "most-" + hex.EncodeToString(b)
}

func (nl *nicknameLogin) SubmitUserInput(ctx context.Context, input map[string]string) (*bridgev2.LoginStep, error) {
	nick := CleanNickname(input[FieldNickname])
	if nick == "" {
		return nil, fmt.Errorf("enter the name people nearby will see")
	}
	meta := &UserLoginMetadata{Nickname: nick, Host: randomHost(), Mode: ParseMode(input[FieldMode])}
	if old, _ := nl.bc.br.GetExistingUserLoginByID(ctx, LoginID); old != nil {
		// Changing the name or mode keeps this device's instance name.
		if om, ok := old.Metadata.(*UserLoginMetadata); ok && om.Host != "" {
			meta.Host = om.Host
		}
		if old.Client != nil {
			old.Client.Disconnect()
		}
	}
	ul, err := nl.user.NewLogin(ctx, &database.UserLogin{
		ID:            LoginID,
		RemoteName:    nick,
		RemoteProfile: status.RemoteProfile{Name: nick},
		Metadata:      meta,
	}, &bridgev2.NewLoginParams{DeleteOnConflict: true})
	if err != nil {
		return nil, fmt.Errorf("couldn't save the account: %w", err)
	}
	ul.Client.Connect(ul.Log.WithContext(context.Background()))
	return &bridgev2.LoginStep{
		Type:         bridgev2.LoginStepTypeComplete,
		StepID:       LoginStepDone,
		Instructions: "Bonjour chat is on as " + nick,
		CompleteParams: &bridgev2.LoginCompleteParams{
			UserLoginID: ul.ID,
			UserLogin:   ul,
		},
	}, nil
}
