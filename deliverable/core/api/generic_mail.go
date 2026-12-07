package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/idna"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/networks"
	"most/core/people"
	"most/core/secrets"
	"most/core/sources"
	"most/core/sources/gmail"
	"most/core/store"
)

const incomingMailFlow = "incoming_tls"
const incomingMailOnly = "Incoming mail only"

func genericMailSecretKey(id string) string { return id + "/incoming_tls" }

type incomingMailCredential struct {
	Server   string
	Username string
	Password string
	SMTP     *gmail.SMTPSettings `json:",omitempty"`
}

func genericMailProvider(network string) (gmail.Provider, string) {
	if network == gmail.POP3Network {
		return gmail.POP3Provider, "995"
	}
	return gmail.IMAPProvider, "993"
}

func genericMailNetworkInfo(network string) *NetworkInfo {
	provider, _ := genericMailProvider(network)
	caps := networks.IncomingMailCapabilities
	return &NetworkInfo{
		ID: network, DisplayName: provider.Name, Running: true, State: "RUNNING", Capabilities: &caps,
		Flows: []LoginFlow{{
			ID: incomingMailFlow, Name: "Connect incoming mail",
			Description: "Receives mail over TLS. Login works with a password or app password.",
			Recommended: true, Reason: "Connects directly to your incoming mail server",
		}},
	}
}

func (c *Core) genericMailOptions(id, address, network string, cred incomingMailCredential) gmail.Options {
	provider, _ := genericMailProvider(network)
	opts := gmail.Options{
		AccountID: id, Address: address, Provider: provider,
		OutgoingSMTP: cred.SMTP,
		Auth:         gmail.AppPassword{Username: cred.Username, Password: cred.Password},
		Store:        c.Store, Blobs: c.blobs, Sink: (*sink)(c), Log: c.log,
	}
	if network == gmail.POP3Network {
		opts.POP3Addr = cred.Server
	} else {
		opts.IMAPAddr = cred.Server
	}
	return opts
}

func (c *Core) startGenericMailAccounts() {
	c.genericMailMu.Lock()
	defer c.genericMailMu.Unlock()
	for _, network := range []string{gmail.IMAPNetwork, gmail.POP3Network} {
		accounts, err := c.Store.ListAccountsByNetwork(c.ctx, network)
		if err != nil {
			c.log.Warn().Str("network", network).Msg("Could not load incoming mail accounts")
			continue
		}
		for _, a := range accounts {
			cred, err := c.readIncomingMailCredential(a.ID)
			if err != nil {
				(*sink)(c).AccountState(c.ctx, a.ID, sources.StateBadCreds, "No usable saved login. Add this account again.")
				continue
			}
			c.startEmail(c.genericMailOptions(a.ID, a.LoginID, network, cred))
		}
	}
}

type genericMailLogin struct {
	c       *Core
	network string
}

func (l *genericMailLogin) Start(context.Context) (*bridgev2.LoginStep, error) {
	return l.step(""), nil
}
func (l *genericMailLogin) Cancel() {}

func (l *genericMailLogin) step(problem string) *bridgev2.LoginStep {
	provider, port := genericMailProvider(l.network)
	text := "Enter your provider’s incoming mail settings for " + provider.Name +
		" over TLS. To send mail, choose an SMTP security mode and enter your provider’s outgoing settings."
	if problem != "" {
		text = problem + "\n\n" + text
	}
	return &bridgev2.LoginStep{
		Type: bridgev2.LoginStepTypeUserInput, StepID: "most." + l.network + ".incoming", Instructions: text,
		UserInputParams: &bridgev2.LoginUserInputParams{Fields: []bridgev2.LoginInputDataField{
			{Type: bridgev2.LoginInputFieldTypeEmail, ID: "email", Name: "Email address"},
			{Type: bridgev2.LoginInputFieldTypeToken, ID: "server", Name: "Incoming server", Description: "Your provider’s hostname, without a URL or port"},
			{Type: bridgev2.LoginInputFieldTypeToken, ID: "port", Name: "TLS port", DefaultValue: port},
			{Type: bridgev2.LoginInputFieldTypeUsername, ID: "username", Name: "Username", Optional: true, Description: "Uses your email address if blank"},
			{Type: bridgev2.LoginInputFieldTypePassword, ID: "password", Name: "Password or app password", Validate: validateMailPassword},
			{Type: bridgev2.LoginInputFieldTypeToken, ID: "smtp_host", Name: "SMTP hostname", Optional: true},
			{Type: bridgev2.LoginInputFieldTypeToken, ID: "smtp_port", Name: "SMTP port", Optional: true},
			{Type: bridgev2.LoginInputFieldTypeSelect, ID: "smtp_mode", Name: "SMTP security", Optional: true, DefaultValue: incomingMailOnly, Options: []string{incomingMailOnly, "Implicit TLS", "STARTTLS"}},
			{Type: bridgev2.LoginInputFieldTypeUsername, ID: "smtp_username", Name: "SMTP username", Optional: true},
			{Type: bridgev2.LoginInputFieldTypePassword, ID: "smtp_password", Name: "SMTP password or app password", Optional: true, Validate: validateMailPassword},
		}},
	}
}

func validateMailPassword(value string) (string, error) {
	if !gmail.ValidMailCredential(value) {
		return "", errors.New("invalid password characters or length")
	}
	return value, nil
}

var dnsLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

func mailServerAddress(rawHost, rawPort string) (string, error) {
	host := strings.TrimSpace(rawHost)
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	if ip := net.ParseIP(host); ip != nil {
		host = ip.String()
	} else {
		ascii, err := idna.Lookup.ToASCII(strings.ToLower(strings.TrimSuffix(host, ".")))
		if err != nil || len(ascii) > 253 {
			return "", errors.New("enter a valid incoming server hostname")
		}
		for _, label := range strings.Split(ascii, ".") {
			if !dnsLabel.MatchString(label) {
				return "", errors.New("enter a valid incoming server hostname")
			}
		}
		host = ascii
	}
	port, err := strconv.ParseUint(strings.TrimSpace(rawPort), 10, 16)
	if err != nil || port == 0 {
		return "", errors.New("enter a TLS port from 1 to 65535")
	}
	return net.JoinHostPort(host, strconv.FormatUint(port, 10)), nil
}

func (l *genericMailLogin) SubmitUserInput(ctx context.Context, values map[string]string) (*bridgev2.LoginStep, error) {
	addr := people.NormalizeEmail(values["email"])
	if addr == "" {
		return l.step("Enter a valid email address."), nil
	}
	server, err := mailServerAddress(values["server"], values["port"])
	if err != nil {
		return l.step(err.Error()), nil
	}
	username := strings.TrimSpace(values["username"])
	if username == "" {
		username = strings.TrimSpace(values["email"])
	}
	cred := incomingMailCredential{Server: server, Username: username, Password: values["password"]}
	if !gmail.ValidMailCredential(cred.Username) || !gmail.ValidMailCredential(cred.Password) {
		return l.step("Enter a valid username and password."), nil
	}
	mode := values["smtp_mode"]
	switch mode {
	case incomingMailOnly:
		mode = ""
	case "Implicit TLS":
		mode = "tls"
	case "STARTTLS":
		mode = "starttls"
	}
	smtpInput := outgoingMailInput{Host: values["smtp_host"], Port: values["smtp_port"], Mode: mode,
		Username: values["smtp_username"], Password: values["smtp_password"]}
	if (smtpInput != outgoingMailInput{}) {
		cred.SMTP, err = smtpInput.settings()
		if err != nil {
			return l.step(err.Error()), nil
		}
	}
	key := sha256.Sum256([]byte(server + "\x00" + addr + "\x00" + username))
	id := l.network + ":" + hex.EncodeToString(key[:16])
	c := l.c
	opts := c.genericMailOptions(id, addr, l.network, cred)
	if err = gmail.VerifyContext(ctx, opts); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, gmail.ErrBadCredentials) {
			return l.step("The server rejected this username or password."), nil
		}
		if errors.Is(err, gmail.ErrPOP3UIDL) {
			return l.step("The server does not support UIDL, which is needed to avoid downloading duplicates."), nil
		}
		return l.step("Could not verify the incoming server over TLS. Check the hostname, port and protocol."), nil
	}
	if cred.SMTP != nil {
		err = gmail.VerifySMTP(cred.SMTP)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			return l.step(err.Error()), nil
		}
	}
	c.genericMailMu.Lock()
	defer c.genericMailMu.Unlock()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	secretKey := genericMailSecretKey(id)
	previous, err := c.secrets.Get(secretKey)
	if err != nil && !errors.Is(err, secrets.ErrNotFound) {
		return nil, err
	}
	if cred.SMTP == nil && previous != "" {
		var saved incomingMailCredential
		if json.Unmarshal([]byte(previous), &saved) == nil {
			cred.SMTP = saved.SMTP
			opts.OutgoingSMTP = saved.SMTP
		}
	}
	raw, err := json.Marshal(cred)
	if err != nil {
		return nil, err
	}
	if err = c.secrets.Put(secretKey, string(raw)); err != nil {
		return nil, err
	}
	if err = c.Store.UpsertAccount(ctx, &store.Account{
		ID: id, Kind: "email", Network: l.network, LoginID: addr, RemoteName: addr, State: sources.StateConnecting,
	}); err != nil {
		if previous != "" {
			return nil, errors.Join(err, c.secrets.Put(secretKey, previous))
		}
		return nil, errors.Join(err, c.secrets.Delete(secretKey))
	}
	c.startEmail(opts)
	c.publishAccount(id)
	return &bridgev2.LoginStep{
		Type: bridgev2.LoginStepTypeComplete, StepID: "most." + l.network + ".complete",
		Instructions:   "Connected. Your mail will sync on this device.",
		CompleteParams: &bridgev2.LoginCompleteParams{UserLoginID: networkid.UserLoginID(id)},
	}, nil
}
