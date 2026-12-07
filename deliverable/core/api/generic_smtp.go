package api

import (
	"encoding/json"
	"errors"
	"net"
	"strings"

	"most/core/sources/gmail"
)

type outgoingMailInput struct {
	Host     string `json:"host"`
	Port     string `json:"port"`
	Mode     string `json:"mode"`
	Username string `json:"username"`
	Password string `json:"password"`
}

func (p outgoingMailInput) settings() (*gmail.SMTPSettings, error) {
	addr, err := mailServerAddress(p.Host, p.Port)
	if err != nil {
		return nil, errors.New("Enter a valid SMTP hostname and port (1–65535).")
	}
	if p.Mode != "tls" && p.Mode != "starttls" {
		return nil, errors.New("Select implicit TLS or STARTTLS for SMTP.")
	}
	user := strings.TrimSpace(p.Username)
	if !gmail.ValidMailCredential(user) || !gmail.ValidMailCredential(p.Password) {
		return nil, errors.New("Enter a valid SMTP username and password.")
	}
	return &gmail.SMTPSettings{Addr: addr, StartTLS: p.Mode == "starttls",
		Auth: gmail.AppPassword{Username: user, Password: p.Password}}, nil
}

type outgoingMailInfo struct {
	Configured bool   `json:"configured"`
	Host       string `json:"host"`
	Port       string `json:"port"`
	Mode       string `json:"mode"`
	Username   string `json:"username"`
}

func smtpInfo(s *gmail.SMTPSettings) outgoingMailInfo {
	if s == nil {
		return outgoingMailInfo{}
	}
	host, port, _ := net.SplitHostPort(s.Addr)
	mode := "tls"
	if s.StartTLS {
		mode = "starttls"
	}
	return outgoingMailInfo{Configured: true, Host: host, Port: port, Mode: mode, Username: s.Auth.Username}
}

func (c *Core) readIncomingMailCredential(id string) (incomingMailCredential, error) {
	var cred incomingMailCredential
	raw, err := c.secrets.Get(genericMailSecretKey(id))
	if err != nil || json.Unmarshal([]byte(raw), &cred) != nil || cred.Server == "" ||
		!gmail.ValidMailCredential(cred.Username) || !gmail.ValidMailCredential(cred.Password) {
		return incomingMailCredential{}, errors.New("No usable saved incoming mail login.")
	}
	return cred, nil
}

func (c *Core) handleGenericSMTP(method string, raw json.RawMessage) (outgoingMailInfo, error) {
	var p struct {
		AccountID string `json:"account_id"`
		Remove    bool   `json:"remove"`
		outgoingMailInput
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return outgoingMailInfo{}, errors.New("Invalid outgoing mail settings.")
	}
	c.genericMailMu.Lock()
	acc, err := c.Store.GetAccount(c.ctx, p.AccountID)
	if err != nil || acc == nil || !gmail.IsGenericMailNetwork(acc.Network) {
		c.genericMailMu.Unlock()
		return outgoingMailInfo{}, errors.New("Select an IMAP or POP3 account.")
	}
	cred, err := c.readIncomingMailCredential(p.AccountID)
	c.genericMailMu.Unlock()
	if err != nil {
		return outgoingMailInfo{}, err
	}
	if method == "email.get_smtp" {
		return smtpInfo(cred.SMTP), nil
	}
	var settings *gmail.SMTPSettings
	if !p.Remove {
		settings, err = p.settings()
		if err != nil {
			return outgoingMailInfo{}, err
		}
		if err = gmail.VerifySMTP(settings); err != nil {
			return outgoingMailInfo{}, err
		}
	}
	c.genericMailMu.Lock()
	defer c.genericMailMu.Unlock()
	// Re-read after verification so a concurrent login or removal cannot be overwritten.
	if err := c.ctx.Err(); err != nil {
		return outgoingMailInfo{}, err
	}
	cred, err = c.readIncomingMailCredential(p.AccountID)
	if err != nil {
		return outgoingMailInfo{}, err
	}
	cred.SMTP = settings
	data, err := json.Marshal(cred)
	if err != nil {
		return outgoingMailInfo{}, errors.New("Could not encode outgoing mail settings.")
	}
	if err = c.secrets.Put(genericMailSecretKey(p.AccountID), string(data)); err != nil {
		return outgoingMailInfo{}, errors.New("Could not save outgoing mail settings.")
	}
	if running := c.gmailByID(p.AccountID); running != nil {
		running.SetOutgoingSMTP(settings)
	}
	c.publishAccount(p.AccountID)
	return smtpInfo(settings), nil
}
