package irc

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ergochat/irc-go/ircevent"
	"github.com/ergochat/irc-go/ircmsg"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/status"
)

// Login flows (irc.md "Accounts and login").
const (
	FlowLibera  = "libera"
	FlowOFTC    = "oftc"
	FlowBouncer = "bouncer"
	FlowServer  = "server"
)

// Step and field IDs.
const (
	StepIDDetails = "io.most.irc.details"
	StepIDCert    = "io.most.irc.certificate"
	StepIDDone    = "io.most.irc.complete"

	FieldHost     = "host"
	FieldPort     = "port"
	FieldTLS      = "tls"
	FieldNick     = "nick"
	FieldAuth     = "auth"
	FieldAccount  = "account"
	FieldPassword = "password"
	FieldChannels = "channels"
	FieldStay     = "stay"
	FieldUsername = "username"
	FieldCert     = "certificate"
)

// The labels of the select fields' options, and what they mean.
const (
	OptTLS       = "TLS (private)"
	OptPlain     = "Plain text (not private)"
	OptStayOpen  = "While mux is open"
	OptStayAll   = "Always (uses more battery)"
	OptSASL      = "SASL password"
	OptSASLCert  = "SASL client certificate"
	OptCertFP    = "Client certificate only (CertFP)"
	OptOFTCCert  = "Client certificate (CertFP)"
	OptNickServ  = "NickServ password"
	OptServerPwd = "Server password"
	OptNone      = "None"
)

var authOptions = map[string]string{
	OptSASL: AuthSASLPlain, OptSASLCert: AuthSASLExternal, OptCertFP: AuthCertFP, OptOFTCCert: AuthCertFP,
	OptNickServ: AuthNickServ, OptServerPwd: AuthServerPass, OptNone: AuthNone,
}

// preset is a server the method list names.
type preset struct{ host, name string }

var presets = map[string]preset{
	FlowLibera: {"irc.libera.chat", "Libera.Chat"},
	FlowOFTC:   {"irc.oftc.net", "OFTC"},
}

func (ic *IRCConnector) GetLoginFlows() []bridgev2.LoginFlow {
	return []bridgev2.LoginFlow{
		{ID: FlowBouncer, Name: "Bouncer (soju, ZNC)", Description: "Your own bouncer keeps history while the phone sleeps"},
		{ID: FlowLibera, Name: "Libera.Chat", Description: "irc.libera.chat, with your nick and NickServ account"},
		{ID: FlowOFTC, Name: "OFTC", Description: "irc.oftc.net, with your nick"},
		{ID: FlowServer, Name: "Other server", Description: "Any IRC server: host, port and sign-in"},
	}
}

func (ic *IRCConnector) CreateLogin(ctx context.Context, user *bridgev2.User, flowID string) (bridgev2.LoginProcess, error) {
	switch flowID {
	case FlowLibera, FlowOFTC, FlowBouncer, FlowServer:
		return &ircLogin{ic: ic, user: user, flow: flowID}, nil
	}
	return nil, bridgev2.ErrInvalidLoginFlowID
}

type ircLogin struct {
	ic   *IRCConnector
	user *bridgev2.User
	flow string
	meta *UserLoginMetadata
}

var _ bridgev2.LoginProcessUserInput = (*ircLogin)(nil)

func (il *ircLogin) Cancel() {}

func field(typ bridgev2.LoginInputFieldType, id, name, desc string) bridgev2.LoginInputDataField {
	return bridgev2.LoginInputDataField{Type: typ, ID: id, Name: name, Description: desc}
}

func optional(f bridgev2.LoginInputDataField) bridgev2.LoginInputDataField {
	f.Optional = true
	return f
}

func choice(id, name, desc, def string, options ...string) bridgev2.LoginInputDataField {
	f := field(bridgev2.LoginInputFieldTypeSelect, id, name, desc)
	f.Options, f.DefaultValue = options, def
	return f
}

var nickPattern = `^[A-Za-z\[\]\\^_{|}` + "`" + `][A-Za-z0-9\[\]\\^_{|}` + "`" + `-]{0,30}$`

func (il *ircLogin) Start(ctx context.Context) (*bridgev2.LoginStep, error) {
	nick := field(bridgev2.LoginInputFieldTypeUsername, FieldNick, "Nick", "The name others see")
	nick.Pattern = nickPattern
	password := optional(field(bridgev2.LoginInputFieldTypePassword, FieldPassword, "Password", "Your NickServ or server password"))
	channels := optional(field(bridgev2.LoginInputFieldTypeUsername, FieldChannels, "Channels", "Channels to join, separated by commas, such as #libera, #mux"))
	account := optional(field(bridgev2.LoginInputFieldTypeUsername, FieldAccount, "Account name", "Your services account, if it isn't your nick"))
	stay := choice(FieldStay, "Stay connected", "IRC needs a live connection; a bouncer keeps history while it's closed", OptStayOpen, OptStayOpen, OptStayAll)
	host := field(bridgev2.LoginInputFieldTypeDomain, FieldHost, "Server", "Host name, such as irc.example.org")
	port := field(bridgev2.LoginInputFieldTypeUsername, FieldPort, "Port", "6697 for TLS, 6667 for plain text")
	port.DefaultValue, port.Pattern = "6697", `^[0-9]{1,5}$`
	tlsField := choice(FieldTLS, "Connection", "", OptTLS, OptTLS, OptPlain)
	step := &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeUserInput, StepID: StepIDDetails, UserInputParams: &bridgev2.LoginUserInputParams{}}
	var fields []bridgev2.LoginInputDataField
	switch il.flow {
	case FlowLibera:
		step.Instructions = "Sign in to Libera.Chat. Register your nick with NickServ first, from another IRC client, to sign in with a password."
		fields = []bridgev2.LoginInputDataField{nick, choice(FieldAuth, "Sign in with", "", OptSASL, OptSASL, OptSASLCert, OptNone), account, password, channels, stay}
	case FlowOFTC:
		step.Instructions = "Sign in to OFTC. Register your nick with NickServ first, from another IRC client, to sign in with a password."
		fields = []bridgev2.LoginInputDataField{nick, choice(FieldAuth, "Sign in with", "", OptNickServ, OptNickServ, OptOFTCCert, OptNone), password, channels, stay}
	case FlowBouncer:
		step.Instructions = "Sign in to your soju or ZNC bouncer. For ZNC, write the username as user/network."
		user := field(bridgev2.LoginInputFieldTypeUsername, FieldUsername, "Username", "Your bouncer username")
		pw := field(bridgev2.LoginInputFieldTypePassword, FieldPassword, "Password", "Your bouncer password")
		bnick := optional(nick)
		bnick.Description = "The nick to use; empty uses your username"
		bstay := stay
		bstay.DefaultValue = OptStayAll
		fields = []bridgev2.LoginInputDataField{host, port, tlsField, user, pw, bnick, bstay}
	default:
		step.Instructions = "Sign in to an IRC server."
		fields = []bridgev2.LoginInputDataField{host, port, tlsField, nick,
			choice(FieldAuth, "Sign in with", "", OptSASL, OptSASL, OptSASLCert, OptCertFP, OptNickServ, OptServerPwd, OptNone),
			account, password, channels, stay}
	}
	step.UserInputParams.Fields = fields
	return step, nil
}

func (il *ircLogin) SubmitUserInput(ctx context.Context, input map[string]string) (*bridgev2.LoginStep, error) {
	if il.meta != nil {
		// The certificate step.
		pem := strings.TrimSpace(input[FieldCert])
		if _, err := tls.X509KeyPair([]byte(pem), []byte(pem)); err != nil {
			return nil, fmt.Errorf("that isn't a certificate and private key in PEM: %w", err)
		}
		il.meta.CertPEM = pem
		return il.finish(ctx)
	}
	m, err := il.parseInput(input)
	if err != nil {
		return nil, err
	}
	il.meta = m
	if m.Auth == AuthSASLExternal || m.Auth == AuthCertFP {
		f := field(bridgev2.LoginInputFieldTypeToken, FieldCert, "Certificate and key (PEM)",
			"Paste the certificate and its private key, both in PEM, one after the other")
		return &bridgev2.LoginStep{
			Type: bridgev2.LoginStepTypeUserInput, StepID: StepIDCert,
			Instructions:    "Paste your client certificate. Register its fingerprint with NickServ first (on Libera.Chat: /msg NickServ CERT ADD).",
			UserInputParams: &bridgev2.LoginUserInputParams{Fields: []bridgev2.LoginInputDataField{f}},
		}, nil
	}
	return il.finish(ctx)
}

func (il *ircLogin) parseInput(input map[string]string) (*UserLoginMetadata, error) {
	get := func(k string) string { return strings.TrimSpace(input[k]) }
	m := &UserLoginMetadata{Flow: il.flow, Nick: get(FieldNick), Password: input[FieldPassword], Stay: StayOpen, TLS: true, Port: 6697}
	if get(FieldStay) == OptStayAll {
		m.Stay = StayAlways
	}
	if p, ok := presets[il.flow]; ok {
		m.Host = p.host
		m.NetworkName = p.name
	} else {
		m.Host = strings.ToLower(strings.TrimSuffix(get(FieldHost), "."))
		if m.Host == "" || strings.ContainsAny(m.Host, " /:@") {
			return nil, errors.New("write the server's host name, such as irc.example.org")
		}
		port, err := strconv.Atoi(get(FieldPort))
		if err != nil || port < 1 || port > 65535 {
			return nil, errors.New("the port must be a number from 1 to 65535")
		}
		m.Port = port
		m.TLS = get(FieldTLS) != OptPlain
	}
	if il.flow == FlowBouncer {
		m.Bouncer = true
		m.Account = get(FieldUsername)
		if m.Account == "" || m.Password == "" {
			return nil, errors.New("the bouncer needs your username and password")
		}
		if m.Nick == "" {
			m.Nick, _, _ = strings.Cut(m.Account, "/")
		}
		m.Auth = AuthSASLPlain
		return m, nil
	}
	if m.Nick == "" {
		return nil, errors.New("choose a nick")
	}
	m.Auth = authOptions[get(FieldAuth)]
	if m.Auth == "" {
		m.Auth = AuthNone
	}
	m.Account = get(FieldAccount)
	if (m.Auth == AuthSASLPlain || m.Auth == AuthNickServ || m.Auth == AuthServerPass) && m.Password == "" {
		return nil, errors.New("this sign-in method needs your password")
	}
	if m.Auth == AuthNone || m.Auth == AuthSASLExternal || m.Auth == AuthCertFP {
		m.Password = ""
	}
	if (m.Auth == AuthSASLExternal || m.Auth == AuthCertFP) && !m.TLS {
		return nil, errors.New("a client certificate needs a TLS connection")
	}
	m.Channels = parseChannels(input[FieldChannels])
	return m, nil
}

func (il *ircLogin) finish(ctx context.Context) (*bridgev2.LoginStep, error) {
	m := il.meta
	res, err := il.ic.probe(ctx, m)
	if err != nil {
		return nil, err
	}
	if res.nick != "" && !m.Bouncer {
		m.Nick = res.nick
	}
	if res.network != "" {
		m.NetworkName = res.network
	}
	m.Networks = res.networks
	m.BouncerAuth = res.bouncerAuth
	m.Tags, m.ReadMarker, m.History = res.tags, res.readMarker, res.history
	var loginID networkid.UserLoginID
	var remoteName string
	if m.Bouncer {
		loginID = networkid.UserLoginID(strings.ToLower(m.Account) + "@" + m.Host)
		if len(m.Networks) > 0 {
			remoteName = m.Account + " on " + m.Host
		} else {
			remoteName = m.Nick + " on " + firstNonEmpty(m.NetworkName, m.Host)
		}
	} else {
		loginID = networkid.UserLoginID(casefold("rfc1459", m.Nick) + "@" + m.Host)
		remoteName = m.Nick + " on " + firstNonEmpty(m.NetworkName, m.Host)
	}
	if old, _ := il.ic.br.GetExistingUserLoginByID(ctx, loginID); old != nil {
		// Logging in again keeps the conversations and the catch-up position.
		if om, ok := old.Metadata.(*UserLoginMetadata); ok {
			m.LastSeen = om.LastSeen
		}
		if old.Client != nil {
			old.Client.Disconnect()
		}
	}
	ul, err := il.user.NewLogin(ctx, &database.UserLogin{
		ID:            loginID,
		RemoteName:    remoteName,
		RemoteProfile: status.RemoteProfile{Name: m.Nick, Username: m.Nick},
		Metadata:      m,
	}, &bridgev2.NewLoginParams{DeleteOnConflict: true})
	if err != nil {
		return nil, fmt.Errorf("couldn't save the login: %w", err)
	}
	go ul.Client.Connect(ul.Log.WithContext(context.Background()))
	return &bridgev2.LoginStep{
		Type:         bridgev2.LoginStepTypeComplete,
		StepID:       StepIDDone,
		Instructions: "Connected to IRC as " + remoteName,
		CompleteParams: &bridgev2.LoginCompleteParams{
			UserLoginID: ul.ID,
			UserLogin:   ul,
		},
	}, nil
}

func firstNonEmpty(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}

type probeResult struct {
	nick, network             string
	tags, readMarker, history bool
	networks                  []BouncerNetwork
	bouncerAuth               string
}

// probe connects once with the login's settings before it is saved, so a refused password or an
// unreachable server shows on the login screen (irc.md "Accounts and login"). A bouncer is tried
// with SASL first and with PASS when it offers no SASL.
func (ic *IRCConnector) probe(ctx context.Context, m *UserLoginMetadata) (*probeResult, error) {
	if m.Bouncer {
		m.BouncerAuth = "sasl"
		res, err := ic.probeOnce(ctx, m)
		if errors.Is(err, ircevent.SASLFailed) {
			m.BouncerAuth = "pass"
			res, err = ic.probeOnce(ctx, m)
		}
		if err == nil {
			res.bouncerAuth = m.BouncerAuth
		}
		return res, friendly(m, err)
	}
	res, err := ic.probeOnce(ctx, m)
	return res, friendly(m, err)
}

// refusedError is a numeric the server refused the login with.
type refusedError struct{ code, text string }

func (e *refusedError) Error() string { return e.code + " " + e.text }

func friendly(m *UserLoginMetadata, err error) error {
	if err == nil {
		return nil
	}
	var refused *refusedError
	var netErr net.Error
	switch {
	case errors.As(err, &refused):
		switch refused.code {
		case ircevent.ERR_PASSWDMISMATCH:
			return fmt.Errorf("the server refused the password: %s", refused.text)
		case ircevent.ERR_YOUREBANNEDCREEP:
			return fmt.Errorf("the network banned this connection: %s", refused.text)
		default:
			return fmt.Errorf("the server refused the password or certificate (SASL): %s", refused.text)
		}
	case errors.Is(err, ircevent.SASLFailed):
		return errors.New("the server doesn't offer SASL; pick another sign-in method")
	case errors.As(err, &netErr) || strings.Contains(err.Error(), "tls:") || strings.Contains(err.Error(), "x509"):
		return fmt.Errorf("couldn't connect to %s:%d: %w", m.Host, m.Port, err)
	}
	return fmt.Errorf("couldn't sign in to %s: %w", m.Host, err)
}

func (ic *IRCConnector) probeOnce(ctx context.Context, m *UserLoginMetadata) (*probeResult, error) {
	user := m.Nick
	if m.Bouncer {
		user = m.Account
	}
	logger := ic.br.Log.With().Str("component", "irc-login").Logger()
	var sockMu sync.Mutex
	var socks []net.Conn
	conn, err := ic.baseConn(m, user, &logger, func(s net.Conn) {
		sockMu.Lock()
		socks = append(socks, s)
		sockMu.Unlock()
	})
	if err != nil {
		return nil, err
	}
	defer func() {
		sockMu.Lock()
		defer sockMu.Unlock()
		for _, s := range socks {
			_ = s.Close()
		}
	}()
	var refused *refusedError
	var refMu sync.Mutex
	refuse := func(msg ircmsg.Message) {
		refMu.Lock()
		if refused == nil {
			refused = &refusedError{code: msg.Command, text: strings.Join(msg.Params[min(1, len(msg.Params)):], " ")}
		}
		refMu.Unlock()
	}
	for _, code := range []string{ircevent.ERR_SASLFAIL, ircevent.ERR_SASLTOOLONG, ircevent.ERR_NICKLOCKED, ircevent.ERR_PASSWDMISMATCH, ircevent.ERR_YOUREBANNEDCREEP} {
		conn.AddCallback(code, refuse)
	}
	ready := make(chan struct{}, 1)
	conn.AddConnectCallback(func(ircmsg.Message) {
		select {
		case ready <- struct{}{}:
		default:
		}
	})
	networks := make(chan *ircevent.Batch, 1)
	conn.AddBatchCallback(func(b *ircevent.Batch) bool {
		if b.Command == "BATCH" && len(b.Params) > 1 && b.Params[1] == "soju.im/bouncer-networks" {
			select {
			case networks <- b:
			default:
			}
			return true
		}
		return false
	})
	connErr := make(chan error, 1)
	go func() { connErr <- conn.Connect() }()
	select {
	case err = <-connErr:
	case <-ctx.Done():
		conn.Quit()
		return nil, ctx.Err()
	}
	refMu.Lock()
	ref := refused
	refMu.Unlock()
	if err != nil {
		if ref != nil {
			return nil, ref
		}
		return nil, err
	}
	defer conn.Quit()
	// Wait for the end of the MOTD, so ISUPPORT is complete.
	select {
	case <-ready:
	case <-time.After(ic.Timeout):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	refMu.Lock()
	ref = refused
	refMu.Unlock()
	if ref != nil {
		return nil, ref
	}
	caps := conn.AcknowledgedCaps()
	has := func(names ...string) bool {
		for _, n := range names {
			if _, ok := caps[n]; ok {
				return true
			}
		}
		return false
	}
	l := &link{} // for clientTags
	res := &probeResult{
		nick:       conn.CurrentNick(),
		network:    conn.ISupport()["NETWORK"],
		tags:       l.clientTags(conn, "+draft/react"),
		readMarker: has("draft/read-marker"),
		history:    has("draft/chathistory", "chathistory") && has("batch"),
	}
	if m.Bouncer && has("soju.im/bouncer-networks") && has("batch") {
		_ = conn.Send("BOUNCER", "LISTNETWORKS")
		select {
		case b := <-networks:
			res.networks = parseNetworks(b)
		case <-time.After(ic.Timeout):
			return nil, errors.New("the bouncer didn't list its networks")
		}
	}
	return res, nil
}

// parseNetworks reads soju's BOUNCER NETWORK lines: "<id> name=...;host=...".
func parseNetworks(b *ircevent.Batch) []BouncerNetwork {
	var out []BouncerNetwork
	for _, msg := range flatten(b, nil) {
		if msg.Command != "BOUNCER" || len(msg.Params) < 3 || msg.Params[0] != "NETWORK" {
			continue
		}
		n := BouncerNetwork{ID: msg.Params[1]}
		for _, kv := range strings.Split(msg.Params[2], ";") {
			k, v, _ := strings.Cut(kv, "=")
			v = ircmsg.UnescapeTagValue(v)
			switch k {
			case "name":
				n.Name = v
			case "host":
				n.Host = v
			}
		}
		if n.Name == "" {
			n.Name = n.ID
		}
		out = append(out, n)
	}
	return out
}
