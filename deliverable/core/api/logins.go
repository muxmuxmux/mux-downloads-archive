package api

// The opt-in sign-in file (data-exports.md "Sign-ins between devices"): the phone copies the
// sign-ins two devices may share, and lists the rest so the other device can link or sign in
// again. Restoring replays each copied sign-in through the same verifying code as a manual
// sign-in. Nothing here touches, refreshes or removes a sign-in on the exporting device, and no
// value from the file reaches the log.

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	slack "go.mau.fi/mautrix-slack/pkg/connector"
	"go.mau.fi/mautrix-slack/pkg/slackid"
	"maunium.net/go/mautrix/bridgev2"

	"most/core/loginbundle"
	"most/core/sources/github"
	"most/core/sources/gmail"
	srctracking "most/core/sources/tracking"
)

const (
	loginsConsumedMeta  = "logins.consumed"
	loginsChecklistMeta = "logins.checklist"
	maxConsumed         = 64
)

// loginsMu serializes previews and restores so one file cannot be applied twice at once.
var loginsMu sync.Mutex

type loginsExportParams struct {
	Passphrase    string `json:"passphrase"`
	ArchiveDigest string `json:"archive_digest"`
}

type loginsExportResult struct {
	File      []byte         `json:"file"`
	ExportID  string         `json:"export_id"`
	ExpiresMs int64          `json:"expires_ms"`
	Copied    int            `json:"copied"`
	Others    map[string]int `json:"others"`
}

type loginsOpenParams struct {
	File          []byte `json:"file"`
	Passphrase    string `json:"passphrase"`
	ArchiveDigest string `json:"archive_digest"`
}

// LoginItem is one account in a preview, a restore result or the checklist. It holds no secret.
type LoginItem struct {
	Network   string                `json:"network"`
	Account   string                `json:"account,omitempty"`
	Label     string                `json:"label,omitempty"`
	Kind      loginbundle.Kind      `json:"kind,omitempty"`
	Treatment loginbundle.Treatment `json:"treatment"`
	// Status: new or exists (preview); connected, exists or failed (restore); pending or done (checklist).
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}

type loginsPreview struct {
	ExportID  string      `json:"export_id"`
	ExpiresMs int64       `json:"expires_ms"`
	Items     []LoginItem `json:"items"`
}

type loginsRestoreResult struct {
	Results   []LoginItem `json:"results"`
	Checklist []LoginItem `json:"checklist"`
	Consumed  bool        `json:"consumed"`
}

func (c *Core) handleLogins(method string, params json.RawMessage) (any, error) {
	switch method {
	case "logins.export":
		p, err := parse[loginsExportParams](params)
		if err != nil {
			return nil, err
		}
		return c.exportLogins(c.ctx, p, time.Now(), false)
	case "logins.preview", "logins.restore":
		p, err := parse[loginsOpenParams](params)
		if err != nil {
			return nil, err
		}
		loginsMu.Lock()
		defer loginsMu.Unlock()
		h, payload, err := c.openLogins(p, time.Now())
		if err != nil {
			return nil, err
		}
		if method == "logins.preview" {
			return c.previewLogins(h, payload), nil
		}
		return c.restoreLogins(c.ctx, h, payload)
	case "logins.checklist":
		return c.loginChecklist(), nil
	case "logins.checklist_dismiss":
		p, err := parse[struct {
			Network string `json:"network"`
			Account string `json:"account"`
		}](params)
		if err != nil {
			return nil, err
		}
		return c.dismissLoginChecklist(p.Network, p.Account)
	}
	return nil, errors.New("unknown method")
}

// ---- export ----

func (c *Core) exportLogins(ctx context.Context, p loginsExportParams, now time.Time, fast bool) (*loginsExportResult, error) {
	payload, err := c.collectLogins(ctx)
	if err != nil {
		return nil, err
	}
	data, h, err := loginbundle.Seal(payload, loginbundle.Options{
		Passphrase: p.Passphrase, ArchiveDigest: p.ArchiveDigest, Now: now, Fast: fast,
	})
	if err != nil {
		return nil, err
	}
	res := &loginsExportResult{File: data, ExportID: h.ExportID, ExpiresMs: h.ExpiresMs, Copied: len(payload.Entries),
		Others: map[string]int{}}
	for _, o := range payload.Others {
		res.Others[string(o.Treatment)]++
	}
	c.log.Info().Int("copied", res.Copied).Int("others", len(payload.Others)).Msg("Sign-in file exported")
	return res, nil
}

// collectLogins reads the allowlisted secrets of the accounts on this device. Only the keys named
// here are read; nothing else in the secret store or the database is copied.
func (c *Core) collectLogins(ctx context.Context) (loginbundle.Payload, error) {
	var p loginbundle.Payload
	accounts, err := c.Store.ListAccounts(ctx)
	if err != nil {
		return p, err
	}
	get := func(key string) string {
		v, err := c.secrets.Get(key)
		if err != nil {
			return ""
		}
		return v
	}
	for _, acc := range accounts {
		t, _ := loginbundle.TreatmentOf(acc.Network)
		label := acc.RemoteName
		if label == "" {
			label = acc.LoginID
		}
		other := loginbundle.Other{Network: acc.Network, Account: acc.ID, Label: label, Treatment: t}
		if t != loginbundle.Copy {
			if t != loginbundle.Never {
				p.Others = append(p.Others, other)
			}
			continue
		}
		var e *loginbundle.Entry
		switch acc.Network {
		case gmail.Network:
			if pass := get(gmailSecretKey(acc.ID)); pass != "" {
				e = &loginbundle.Entry{Kind: loginbundle.KindGmail, Values: map[string]loginbundle.Secret{
					"email": loginbundle.Secret(acc.LoginID), "app_password": loginbundle.Secret(pass)}}
			}
		case gmail.IMAPNetwork, gmail.POP3Network:
			if cred, err := c.readIncomingMailCredential(acc.ID); err == nil {
				e = &loginbundle.Entry{Kind: loginbundle.KindIncomingMail, Values: incomingMailValues(acc.LoginID, cred)}
			}
		case github.Network:
			if tok := get(githubTokenKey(acc.LoginID)); tok != "" {
				e = &loginbundle.Entry{Kind: loginbundle.KindGitHubToken, Values: map[string]loginbundle.Secret{
					"login": loginbundle.Secret(acc.LoginID), "token": loginbundle.Secret(tok)}}
			}
		case "slack":
			// Only a browser session (token and d cookie); a Slack app login is not copied.
			if login, err := c.bridgeLogin(acc); err == nil {
				if m, ok := login.Metadata.(*slackid.UserLoginMetadata); ok && m.Token != "" && m.CookieToken != "" && m.AppToken == "" {
					e = &loginbundle.Entry{Kind: loginbundle.KindSlack, Values: map[string]loginbundle.Secret{
						"auth_token": loginbundle.Secret(m.Token), "cookie_token": loginbundle.Secret(m.CookieToken)}}
				}
			}
		}
		if e == nil {
			// No usable saved value: the other device signs in on its own.
			other.Treatment = loginbundle.Reauth
			if acc.BridgeID != "" {
				other.Treatment = loginbundle.Link
			}
			p.Others = append(p.Others, other)
			continue
		}
		e.Network, e.Account, e.Label = acc.Network, acc.ID, label
		p.Entries = append(p.Entries, *e)
	}
	single := func(kind loginbundle.Kind, network, label, key string) {
		if v := get(key); v != "" {
			p.Entries = append(p.Entries, loginbundle.Entry{Kind: kind, Network: network, Label: label,
				Values: map[string]loginbundle.Secret{"value": loginbundle.Secret(v)}})
		}
	}
	single(loginbundle.KindGitHubClient, github.Network, "GitHub OAuth App", githubClientKey)
	single(loginbundle.KindOutlookClient, "outlook", "Outlook app registration", outlookClientKey)
	single(loginbundle.KindSafeBrowsing, "links", "Safe Browsing key", safeBrowsingKeyName)
	single(loginbundle.KindGiphy, "giphy", "Giphy key", giphyKeyName)
	c.mu.Lock()
	apiID, apiHash := c.settings.Telegram.APIID, c.settings.Telegram.APIHash
	c.mu.Unlock()
	if apiID != 0 && apiHash != "" {
		p.Entries = append(p.Entries, loginbundle.Entry{Kind: loginbundle.KindTelegramApp, Network: "telegram",
			Label: "Telegram app keys", Values: map[string]loginbundle.Secret{
				"api_id": loginbundle.Secret(strconv.Itoa(apiID)), "api_hash": loginbundle.Secret(apiHash)}})
	}
	if c.tracking != nil {
		for _, svc := range srctracking.Services {
			if k := c.tracking.Key(svc.ID); k != "" {
				p.Entries = append(p.Entries, loginbundle.Entry{Kind: loginbundle.KindTrackingKey, Network: "tracking",
					Account: svc.ID, Label: svc.Name, Values: map[string]loginbundle.Secret{"value": loginbundle.Secret(k)}})
			}
		}
	}
	return p, nil
}

func incomingMailValues(address string, cred incomingMailCredential) map[string]loginbundle.Secret {
	v := map[string]loginbundle.Secret{
		"email": loginbundle.Secret(address), "server": loginbundle.Secret(cred.Server),
		"username": loginbundle.Secret(cred.Username), "password": loginbundle.Secret(cred.Password),
	}
	if s := cred.SMTP; s != nil {
		v["smtp_addr"] = loginbundle.Secret(s.Addr)
		v["smtp_starttls"] = loginbundle.Secret(strconv.FormatBool(s.StartTLS))
		v["smtp_username"] = loginbundle.Secret(s.Auth.Username)
		v["smtp_password"] = loginbundle.Secret(s.Auth.Password)
	}
	return v
}

// ---- import ----

func (c *Core) openLogins(p loginsOpenParams, now time.Time) (loginbundle.Header, loginbundle.Payload, error) {
	h, payload, err := loginbundle.Open(p.File, p.Passphrase, p.ArchiveDigest, now)
	if err != nil {
		return h, payload, err
	}
	consumed, err := c.consumedLogins()
	if err != nil {
		return h, payload, err
	}
	if _, used := consumed[h.ExportID]; used {
		return h, loginbundle.Payload{}, errors.New("this sign-in file was already imported; export a new one from the phone")
	}
	return h, payload, nil
}

func (c *Core) accountExists(id string) bool {
	if id == "" {
		return false
	}
	acc, err := c.Store.GetAccount(c.ctx, id)
	return err == nil && acc != nil
}

func (c *Core) secretExists(key string) bool {
	_, err := c.secrets.Get(key)
	return err == nil
}

// entryPresent reports whether this device already has the entry's sign-in.
func (c *Core) entryPresent(e loginbundle.Entry) bool {
	switch e.Kind {
	case loginbundle.KindGmail:
		return c.accountExists(gmail.AccountID(string(e.Values["email"])))
	case loginbundle.KindIncomingMail, loginbundle.KindSlack:
		return c.accountExists(e.Account)
	case loginbundle.KindGitHubToken:
		return c.accountExists(github.AccountID(string(e.Values["login"])))
	case loginbundle.KindGitHubClient:
		return c.secretExists(githubClientKey)
	case loginbundle.KindOutlookClient:
		return c.secretExists(outlookClientKey)
	case loginbundle.KindSafeBrowsing:
		return c.secretExists(safeBrowsingKeyName)
	case loginbundle.KindGiphy:
		return c.secretExists(giphyKeyName)
	case loginbundle.KindTelegramApp:
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.settings.Telegram.APIID != 0
	case loginbundle.KindTrackingKey:
		return c.tracking != nil && c.tracking.Key(e.Account) != ""
	}
	return false
}

func (c *Core) previewLogins(h loginbundle.Header, p loginbundle.Payload) loginsPreview {
	out := loginsPreview{ExportID: h.ExportID, ExpiresMs: h.ExpiresMs, Items: []LoginItem{}}
	for _, e := range p.Entries {
		status := "new"
		if c.entryPresent(e) {
			status = "exists"
		}
		out.Items = append(out.Items, LoginItem{Network: e.Network, Account: e.Account, Label: e.Label, Kind: e.Kind,
			Treatment: loginbundle.Copy, Status: status})
	}
	for _, o := range p.Others {
		out.Items = append(out.Items, c.otherItem(o))
	}
	return out
}

func (c *Core) otherItem(o loginbundle.Other) LoginItem {
	// The table on this device decides, so a newer classification is never weakened by an older file.
	t, known := loginbundle.TreatmentOf(o.Network)
	if !known || t == loginbundle.Copy {
		t = o.Treatment
	}
	if t == loginbundle.Copy {
		t = loginbundle.Reauth
	}
	item := LoginItem{Network: o.Network, Account: o.Account, Label: o.Label, Treatment: t, Status: "pending"}
	if c.networkHasAccount(o.Network) {
		item.Status = "done"
	}
	return item
}

func (c *Core) networkHasAccount(network string) bool {
	list, err := c.Store.ListAccountsByNetwork(c.ctx, network)
	return err == nil && len(list) > 0
}

func (c *Core) restoreLogins(ctx context.Context, h loginbundle.Header, p loginbundle.Payload) (*loginsRestoreResult, error) {
	res := &loginsRestoreResult{Results: []LoginItem{}}
	connected, failed := 0, 0
	// A copied sign-in the server refused becomes a checklist row, so the user can sign in.
	others := append([]loginbundle.Other(nil), p.Others...)
	for _, e := range p.Entries {
		item := LoginItem{Network: e.Network, Account: e.Account, Label: e.Label, Kind: e.Kind, Treatment: loginbundle.Copy}
		if c.entryPresent(e) {
			item.Status = "exists"
		} else if reason, err := c.restoreEntry(ctx, e); err != nil {
			return nil, err
		} else if reason != "" {
			item.Status, item.Reason = "failed", reason
			failed++
			if e.Account != "" {
				others = append(others, loginbundle.Other{Network: e.Network, Account: e.Account, Label: e.Label,
					Treatment: loginbundle.Reauth})
			}
		} else {
			item.Status = "connected"
			connected++
		}
		res.Results = append(res.Results, item)
	}
	// A restore in which nothing could be verified, for example while offline, leaves the file
	// usable until it expires.
	if connected > 0 || failed == 0 {
		if err := c.consumeLogins(h); err != nil {
			return nil, err
		}
		res.Consumed = true
	}
	if err := c.saveLoginChecklist(others); err != nil {
		return nil, err
	}
	res.Checklist = c.loginChecklist()
	c.log.Info().Int("connected", connected).Int("failed", failed).Int("entries", len(p.Entries)).
		Msg("Sign-in file restored")
	return res, nil
}

// restoreEntry verifies and saves one copied sign-in. A non-empty reason is a refusal to show the
// user; it never contains a secret. err is reserved for local failures.
func (c *Core) restoreEntry(ctx context.Context, e loginbundle.Entry) (string, error) {
	v := func(k string) string { return string(e.Values[k]) }
	switch e.Kind {
	case loginbundle.KindGmail:
		return loginStepReason((&gmailLogin{c: c}).SubmitUserInput(ctx, map[string]string{
			"email": v("email"), "app_password": v("app_password")}))
	case loginbundle.KindIncomingMail:
		if e.Network != gmail.IMAPNetwork && e.Network != gmail.POP3Network {
			return "Unknown mail account type.", nil
		}
		host, port, err := net.SplitHostPort(v("server"))
		if err != nil {
			return "The saved incoming server is not valid.", nil
		}
		fields := map[string]string{"email": v("email"), "server": host, "port": port,
			"username": v("username"), "password": v("password"), "smtp_mode": incomingMailOnly}
		if addr := v("smtp_addr"); addr != "" {
			sh, sp, err := net.SplitHostPort(addr)
			if err != nil {
				return "The saved SMTP server is not valid.", nil
			}
			fields["smtp_host"], fields["smtp_port"] = sh, sp
			fields["smtp_username"], fields["smtp_password"] = v("smtp_username"), v("smtp_password")
			fields["smtp_mode"] = "Implicit TLS"
			if v("smtp_starttls") == "true" {
				fields["smtp_mode"] = "STARTTLS"
			}
		}
		return loginStepReason((&genericMailLogin{c: c, network: e.Network}).SubmitUserInput(ctx, fields))
	case loginbundle.KindGitHubToken:
		res, err := github.Verify(ctx, testGitHub.api, v("token"))
		if err != nil {
			return "GitHub did not accept the token.", nil
		}
		if !strings.EqualFold(res.Login, v("login")) {
			return "The token now belongs to a different GitHub login.", nil
		}
		if _, err = (&githubLogin{c: c, flow: "token"}).finish(ctx, v("token")); err != nil {
			return "GitHub did not accept the token.", nil
		}
		return "", nil
	case loginbundle.KindSlack:
		return c.restoreSlack(v("auth_token"), v("cookie_token"))
	case loginbundle.KindGitHubClient:
		return "", c.secrets.Put(githubClientKey, strings.TrimSpace(v("value")))
	case loginbundle.KindOutlookClient:
		return "", c.secrets.Put(outlookClientKey, strings.TrimSpace(v("value")))
	case loginbundle.KindSafeBrowsing:
		return "", c.secrets.Put(safeBrowsingKeyName, strings.TrimSpace(v("value")))
	case loginbundle.KindGiphy:
		return "", c.setGiphyKey(v("value"))
	case loginbundle.KindTrackingKey:
		if c.tracking == nil {
			return "Tracking is not available on this device.", nil
		}
		if err := c.tracking.SetKey(ctx, e.Account, v("value")); err != nil {
			return "This tracking service is not available on this device.", nil
		}
		c.trackingChanged()
		return "", nil
	case loginbundle.KindTelegramApp:
		id, err := strconv.Atoi(v("api_id"))
		if err != nil || id == 0 || len(v("api_hash")) < 16 {
			return "The saved Telegram app keys are not valid.", nil
		}
		c.mu.Lock()
		err = c.setTelegramKeys(id, v("api_hash"))
		c.mu.Unlock()
		if err != nil {
			return "", err
		}
		// The keys are saved either way; a network this build does not run starts with a later one.
		if err = c.startBridge("telegram"); err != nil {
			c.log.Warn().Msg("Telegram app keys restored; Telegram is not running")
		}
		return "", nil
	}
	return "This sign-in type needs a newer version of Mux.", nil
}

// restoreSlack signs in with a copied Slack session through the connector's own token sign-in,
// which checks it with Slack before the login is saved.
func (c *Core) restoreSlack(token, cookie string) (string, error) {
	start, err := c.loginStart("slack", slack.LoginFlowIDAuthToken)
	if err != nil || start == nil || start.Step == nil {
		return "Slack is not available on this device.", nil
	}
	done, err := c.loginSubmit(start.LoginID, start.Step.StepID, map[string]string{
		"auth_token": token, "cookie_token": cookie,
	})
	if err != nil || done == nil || !done.Done {
		_ = c.loginCancel(start.LoginID)
		return "Slack did not accept this session. Sign in to Slack on this device instead.", nil
	}
	return "", nil
}

// loginStepReason turns a login process's answer into a restore result: complete is success, any
// other step carries the instructions it would have shown, which name the problem.
func loginStepReason(step *bridgev2.LoginStep, err error) (string, error) {
	if err != nil {
		return "", err
	}
	if step != nil && step.Type == bridgev2.LoginStepTypeComplete {
		return "", nil
	}
	if step == nil {
		return "The sign-in did not complete.", nil
	}
	reason, _, _ := strings.Cut(step.Instructions, "\n\n")
	return strings.TrimPrefix(reason, "⚠ "), nil
}

// ---- single use ----

func (c *Core) consumedLogins() (map[string]int64, error) {
	raw, err := c.Store.Meta(c.ctx, loginsConsumedMeta)
	if err != nil {
		return nil, err
	}
	out := map[string]int64{}
	if raw != "" {
		if err = json.Unmarshal([]byte(raw), &out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (c *Core) consumeLogins(h loginbundle.Header) error {
	consumed, err := c.consumedLogins()
	if err != nil {
		return err
	}
	consumed[h.ExportID] = h.ExpiresMs
	if len(consumed) > maxConsumed {
		// Drop the soonest-expiring IDs; an expired file is refused on its own.
		ids := make([]string, 0, len(consumed))
		for id := range consumed {
			ids = append(ids, id)
		}
		sort.Slice(ids, func(i, j int) bool { return consumed[ids[i]] < consumed[ids[j]] })
		for _, id := range ids[:len(ids)-maxConsumed] {
			delete(consumed, id)
		}
	}
	raw, err := json.Marshal(consumed)
	if err != nil {
		return err
	}
	return c.Store.SetMeta(c.ctx, loginsConsumedMeta, string(raw))
}

// ---- checklist ----

func (c *Core) savedChecklist() []loginbundle.Other {
	raw, err := c.Store.Meta(c.ctx, loginsChecklistMeta)
	var list []loginbundle.Other
	if err == nil && raw != "" {
		_ = json.Unmarshal([]byte(raw), &list)
	}
	return list
}

func (c *Core) saveLoginChecklist(others []loginbundle.Other) error {
	list := c.savedChecklist()
	seen := map[string]bool{}
	for _, o := range list {
		seen[o.Network+"\x00"+o.Account] = true
	}
	for _, o := range others {
		if t, _ := loginbundle.TreatmentOf(o.Network); t == loginbundle.Never {
			continue
		}
		if k := o.Network + "\x00" + o.Account; !seen[k] {
			seen[k] = true
			list = append(list, o)
		}
	}
	raw, err := json.Marshal(list)
	if err != nil {
		return err
	}
	return c.Store.SetMeta(c.ctx, loginsChecklistMeta, string(raw))
}

func (c *Core) loginChecklist() []LoginItem {
	out := []LoginItem{}
	for _, o := range c.savedChecklist() {
		out = append(out, c.otherItem(o))
	}
	return out
}

func (c *Core) dismissLoginChecklist(network, account string) ([]LoginItem, error) {
	list := c.savedChecklist()
	kept := list[:0]
	for _, o := range list {
		if o.Network != network || o.Account != account {
			kept = append(kept, o)
		}
	}
	raw, err := json.Marshal(kept)
	if err != nil {
		return nil, err
	}
	if err = c.Store.SetMeta(c.ctx, loginsChecklistMeta, string(raw)); err != nil {
		return nil, err
	}
	return c.loginChecklist(), nil
}
