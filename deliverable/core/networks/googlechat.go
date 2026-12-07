//go:build !no_googlechat

package networks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	gchat "github.com/Deniel9204/mautrix-googlechat/pkg/connector"
	"github.com/Deniel9204/mautrix-googlechat/pkg/gchatmeow"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/bridgeconfig"

	"most/core/loginseal"
	"most/core/secrets"
)

// Google Chat (chat-networks.md "Google Chat"): the community bridgev2 connector, wrapped so the
// login's cookies live only in the secret store, with most's own paste flow beside the connector's
// cookie step.

const (
	// GoogleChatBrowserFlowID is the connector's only flow, a cookie step on chat.google.com.
	GoogleChatBrowserFlowID = "cookies"
	// GoogleChatPasteFlowID is most's own flow: cookies pasted from a desktop browser, for when
	// Google refuses to sign in inside the web view.
	GoogleChatPasteFlowID = "paste"

	googleChatCookieStep = gchat.LoginStepIDCookies
	googleChatPasteStep  = "io.most.googlechat.paste"
	// googleChatUserAgentField is the connector's pseudo-field for the browser's user agent.
	googleChatUserAgentField = "user_agent"

	// GoogleChatInitialChats is how many recent chats a login syncs: fewer than the connector's 20.
	GoogleChatInitialChats = 10
	// GoogleChatInitialMessages and GoogleChatCatchupMessages bound the history a chat loads at
	// first and after a reconnect, below the shared limits.
	GoogleChatInitialMessages = 20
	GoogleChatCatchupMessages = 100
)

// GoogleChatAccountWarning is shown on both sign-in methods (safety.md "Google Chat").
const GoogleChatAccountWarning = "Signing in gives mux the session of your whole Google account, not just Chat: " +
	"whoever holds these cookies can use your Gmail, Drive and everything else. mux keeps them only on this " +
	"device, in its secret store. Google may sign this session out, ask you to verify it's you, or lock the " +
	"account. If you have a secondary Google account, use that one."

// GoogleChatBrowserInstructions replace the connector's developer-tools text on the cookie step.
const GoogleChatBrowserInstructions = "Sign in to your Google account below. mux then opens chat.google.com as a " +
	"desktop site, because Google shows phones an app download page there, and reads the five session cookies " +
	"the connector needs (COMPASS, SSID, SID, OSID and HSID). If Google says this browser or app may not be " +
	"secure, go back and choose Paste from a desktop browser.\n\n" + GoogleChatAccountWarning

// GoogleChatSignInURL is where the browser step starts: Google's own sign-in page, which runs with the
// web view's own phone user agent and returns to Chat (chat-networks.md "Google Chat").
const GoogleChatSignInURL = "https://accounts.google.com/ServiceLogin?continue=https%3A%2F%2Fchat.google.com%2F"

// GoogleChatSignedInPattern matches the pages after sign-in, on chat.google.com or mail.google.com.
// The step is submitted on one of them as soon as every required cookie is there, whether or not
// Chat's web client renders.
const GoogleChatSignedInPattern = `^https://(chat|mail)\.google\.com/`

// googleChatExtraCookies are Google's other .google.com session cookies, read when present so the
// connector's cookie jar starts like the browser's; none is required.
var googleChatExtraCookies = []string{"APISID", "SAPISID", "__Secure-1PSID", "__Secure-3PSID", "__Secure-1PAPISID", "__Secure-3PAPISID"}

// GoogleChatDesktop makes the web view load chat.google.com, and only it, as a desktop site: with
// the phone's user agent Google serves a page offering the Google Chat app instead of the web
// client, so COMPASS, the cookie chat.google.com sets, would never come. Sign-in on
// accounts.google.com keeps the web view's own user agent. The user agent is the connector's own
// default, the browser its requests then present as.
var GoogleChatDesktop = &DesktopPages{
	URLPattern:     `^https://chat\.google\.com/`,
	UserAgent:      gchatmeow.DefaultUserAgent(),
	URL:            "https://chat.google.com/",
	AppPagePattern: `(?i)standalone app|install the google chat|get the google chat app|play\.google\.com/store/apps/details\?id=com\.google\.android\.apps\.dynamite`,
}

// GoogleChatPasteInstructions explain the paste flow.
const GoogleChatPasteInstructions = "On a computer:\n" +
	"1. Open a private (incognito) window and sign in at https://chat.google.com.\n" +
	"2. Open the developer tools (F12), then Network. Reload the page, pick any request to chat.google.com and " +
	"choose Copy > Copy as cURL (bash).\n" +
	"3. Close the private window without signing out. A browser session you keep using changes the cookies and " +
	"signs mux out.\n\n" +
	"Paste the copied text below. A request's Cookie header, or a JSON object of COMPASS, SSID, SID, OSID and HSID, " +
	"works too. Move it to this phone without leaving a copy in a chat or a cloud clipboard, and clear the " +
	"clipboard afterwards.\n\n" + GoogleChatAccountWarning

func init() {
	register(&Network{
		ID:          "googlechat",
		DisplayName: "Google Chat",
		New:         newGoogleChat,
		LoginFlows:  []string{GoogleChatBrowserFlowID, GoogleChatPasteFlowID},
		FlowLabels: map[string]bridgev2.LoginFlow{
			GoogleChatBrowserFlowID: {Name: "Browser", Description: "Sign in on Google's own page here. Google may refuse to sign in inside an app."},
			GoogleChatPasteFlowID:   {Name: "Paste from a desktop browser", Description: "Copy the session from a private window on a computer."},
		},
		Recommended:     GoogleChatBrowserFlowID,
		RecommendReason: "Nothing to copy; you sign in on Google's own page",
		AdjustLoginStep: adjustGoogleChatStep,
		AdjustBridge:    adjustGoogleChatBridge,
		// A space invitation is a request in Requests, accepted or declined there (requests.md).
		InvitesAsRequests: true,
		CookieDesktop:     GoogleChatDesktop,
		CookieAccounts:    GoogleChatAccounts,
		// A refused browser sign-in offers the paste flow (login-and-health.md "Login errors").
		CookieFallback: GoogleChatPasteFlowID,
	})
}

// GoogleChatAccountProbe lists the Google accounts signed in to the login browser, by their /u/N
// index, from each chat.google.com/u/N/ page's own data (its "oPEP7c" entry holds the account's
// address **[unverified]**). It runs only on chat.google.com, where those pages are same-origin, and
// stops at the first index Google redirects away from or repeats.
const GoogleChatAccountProbe = `(async function () {
  if (location.host !== 'chat.google.com') return {accounts: []};
  var m = location.pathname.match(/^\/u\/(\d+)(\/|$)/);
  var current = m ? m[1] : '0';
  var seen = {}, out = [];
  for (var i = 0; i < 6; i++) {
    var r;
    try { r = await fetch('/u/' + i + '/', {credentials: 'include'}); } catch (e) { break; }
    if (!r.ok || r.url.indexOf('://chat.google.com/u/' + i + '/') < 0) break;
    var t = await r.text();
    var e = t.match(/"oPEP7c":"((?:[^"\\]|\\.)*)"/);
    if (!e) break;
    var email = JSON.parse('"' + e[1] + '"');
    if (seen[email]) break;
    seen[email] = true;
    out.push({index: String(i), email: email});
  }
  return {accounts: out, current: current};
})()`

// GoogleChatAccounts is how the browser step confirms the account. The connector always talks to
// chat.google.com/u/0 (account 0, the first signed in): its API, event stream and token URLs are
// fixed to /u/0. So the step runs in its own web view profile, where the user signs in to only the
// account they mean, and picking another account signs that profile out and back in to only it.
var GoogleChatAccounts = &AccountPicker{
	Probe:          GoogleChatAccountProbe,
	UsableIndex:    "0",
	SwitchURL:      "https://accounts.google.com/Logout?continue=",
	SwitchContinue: GoogleChatSignInURL + "&Email={email}",
	Isolated:       true,
}

func adjustGoogleChatStep(step *bridgev2.LoginStep) {
	if step.StepID != googleChatCookieStep || step.Type != bridgev2.LoginStepTypeCookies || step.CookiesParams == nil {
		return
	}
	step.Instructions = GoogleChatBrowserInstructions
	p := step.CookiesParams
	p.URL = GoogleChatSignInURL
	p.WaitForURLPattern = GoogleChatSignedInPattern
	have := map[string]bool{}
	for _, f := range p.Fields {
		have[f.ID] = true
	}
	for _, name := range googleChatExtraCookies {
		if have[name] {
			continue
		}
		p.Fields = append(p.Fields, bridgev2.LoginCookieField{ID: name, Sources: []bridgev2.LoginCookieFieldSource{
			{Type: bridgev2.LoginCookieTypeCookie, Name: name, CookieDomain: ".google.com"},
		}})
	}
}

// adjustGoogleChatBridge loads less history than other networks: Google watches unusual traffic on
// the whole account (safety.md).
func adjustGoogleChatBridge(cfg *bridgeconfig.BridgeConfig) {
	cfg.Backfill.MaxInitialMessages = GoogleChatInitialMessages
	cfg.Backfill.MaxCatchupMessages = GoogleChatCatchupMessages
	cfg.Backfill.Threads.MaxInitialMessages = 0
	cfg.Backfill.Queue.Enabled = false
	// Declining a space invitation is the user's own leave of the invited room (requests.md);
	// most sends no other leave, so this reaches the connector only for a Decline.
	cfg.BridgeMatrixLeave = true
	// The connector scopes only DMs to the login and keys spaces without a receiver, which bridgev2
	// refuses with split portals ("receiver must always be set"). So Google Chat runs without them:
	// a space is one room, whichever account sees it (chat-networks.md "Google Chat").
	cfg.SplitPortals = false
}

func newGoogleChat(s *Settings) (bridgev2.NetworkConnector, error) {
	inner := &gchat.GChatConnector{}
	cfg, err := loadDefaults[gchat.Config](inner)
	if err != nil {
		return nil, err
	}
	// Plain names, without the upstream " (Google Chat)" suffix, so name suggestions can match them
	// (people.md).
	cfg.DisplaynameTemplate = `{{ or .Name .Email "Unknown user" }}`
	cfg.InitialChatSync = GoogleChatInitialChats
	// Link-chip media is fetched from third-party sites, which see the phone's IP; only with Fetch
	// link previews on (chat-networks.md "Link previews").
	cfg.DisableInlineURLMedia = s == nil || !s.FetchLinkPreviews
	gc := &GoogleChatConnector{GChatConnector: inner}
	if s != nil {
		gc.secrets = s.Secrets
	}
	return gc, nil
}

// GoogleChatConnector is the connector with its logins' cookies kept in the secret store.
type GoogleChatConnector struct {
	*gchat.GChatConnector
	secrets secrets.Store

	// stored holds, by login ID, the cookies JSON last read from or written to the secret store.
	// The connector saves its login on every event (its revision watermark), so the secret store is
	// written only when the cookies change.
	mu     sync.Mutex
	stored map[string]string
}

var (
	_ bridgev2.NetworkConnector = (*GoogleChatConnector)(nil)
	_ loginseal.Sealer          = (*GoogleChatConnector)(nil)
)

// GoogleChatCookieKey is the secret-store entry of one login's cookies.
func GoogleChatCookieKey(loginID string) string { return "googlechat/" + loginID + "/cookies" }

var errNoSecretStore = errors.New("the secret store is not open, so Google Chat can't keep its session safely")

// GetLoginFlows adds most's paste flow after the connector's own.
func (g *GoogleChatConnector) GetLoginFlows() []bridgev2.LoginFlow {
	return append(g.GChatConnector.GetLoginFlows(), bridgev2.LoginFlow{
		Name: "Paste cookies", Description: "Paste cookies copied from a desktop browser", ID: GoogleChatPasteFlowID,
	})
}

// CreateLogin starts the connector's cookie login, or most's paste flow in front of it, both wrapped
// for the desktop user agent and the diagnosis of a refused check (googlechat_diag.go). Without a
// secret store there is no login: the cookies would have nowhere safe to go.
func (g *GoogleChatConnector) CreateLogin(ctx context.Context, user *bridgev2.User, flowID string) (bridgev2.LoginProcess, error) {
	if g.secrets == nil {
		return nil, errNoSecretStore
	}
	if flowID != GoogleChatPasteFlowID && flowID != GoogleChatBrowserFlowID {
		return g.GChatConnector.CreateLogin(ctx, user, flowID)
	}
	inner, err := g.GChatConnector.CreateLogin(ctx, user, GoogleChatBrowserFlowID)
	if err != nil {
		return nil, err
	}
	cookies, ok := inner.(bridgev2.LoginProcessCookies)
	if !ok {
		return nil, fmt.Errorf("the Google Chat connector's login is a %T, not a cookie login", inner)
	}
	if flowID != GoogleChatPasteFlowID {
		return &googleChatCookieLogin{inner: cookies, desktopAgent: true}, nil
	}
	return &googleChatPasteLogin{inner: &googleChatCookieLogin{inner: cookies}}, nil
}

// LoadUserLogin puts the login's cookies back from the secret store before the connector reads them.
func (g *GoogleChatConnector) LoadUserLogin(ctx context.Context, login *bridgev2.UserLogin) error {
	if meta, ok := login.Metadata.(*gchat.UserLoginMetadata); ok && meta != nil && len(meta.Cookies) == 0 && g.secrets != nil {
		raw, err := g.secrets.Get(GoogleChatCookieKey(string(login.ID)))
		switch {
		case err == nil:
			var cookies map[string]string
			if err = json.Unmarshal([]byte(raw), &cookies); err != nil {
				login.Log.Warn().Msg("Google Chat cookies in the secret store are damaged; log in again")
			} else {
				meta.Cookies = cookies
				g.remember(string(login.ID), raw)
			}
		case !errors.Is(err, secrets.ErrNotFound):
			login.Log.Warn().Err(err).Msg("Failed to read Google Chat cookies from the secret store")
		}
	}
	return g.GChatConnector.LoadUserLogin(ctx, login)
}

// Seal keeps the cookies of a login's metadata in the secret store and returns the metadata without
// them (loginseal). Cookies cleared by a logout leave the secret alone: deleting the login forgets it.
func (g *GoogleChatConnector) Seal(loginID string, metadata []byte) ([]byte, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(metadata, &m); err != nil {
		return nil, fmt.Errorf("unreadable login metadata: %w", err)
	}
	raw, ok := m["cookies"]
	if !ok {
		return metadata, nil
	}
	delete(m, "cookies")
	var cookies map[string]string
	if err := json.Unmarshal(raw, &cookies); err != nil {
		return nil, fmt.Errorf("unreadable cookies: %w", err)
	}
	if len(cookies) > 0 {
		if err := g.store(loginID, cookies); err != nil {
			return nil, err
		}
	}
	return json.Marshal(m)
}

func (g *GoogleChatConnector) remember(loginID, raw string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stored == nil {
		g.stored = map[string]string{}
	}
	g.stored[loginID] = raw
}

// store writes the cookies to the secret store unless they are what it already holds.
func (g *GoogleChatConnector) store(loginID string, cookies map[string]string) error {
	if g.secrets == nil {
		return errNoSecretStore
	}
	raw, err := json.Marshal(cookies) // sorted keys, so equal cookies give equal text
	if err != nil {
		return err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stored == nil {
		g.stored = map[string]string{}
	}
	if g.stored[loginID] == string(raw) {
		return nil
	}
	if err = g.secrets.Put(GoogleChatCookieKey(loginID), string(raw)); err != nil {
		return err
	}
	g.stored[loginID] = string(raw)
	return nil
}

// Forget deletes a removed login's cookies.
func (g *GoogleChatConnector) Forget(loginID string) error {
	if g.secrets == nil {
		return nil
	}
	g.mu.Lock()
	delete(g.stored, loginID)
	g.mu.Unlock()
	if err := g.secrets.Delete(GoogleChatCookieKey(loginID)); err != nil && !errors.Is(err, secrets.ErrNotFound) {
		return err
	}
	return nil
}

// googleChatPasteLogin asks for cookies copied from a desktop browser and hands them to the
// connector's cookie login.
type googleChatPasteLogin struct {
	inner bridgev2.LoginProcessCookies
}

var _ bridgev2.LoginProcessUserInput = (*googleChatPasteLogin)(nil)

// GoogleChatPasteStep is the paste flow's only step.
func GoogleChatPasteStep() *bridgev2.LoginStep {
	return &bridgev2.LoginStep{
		Type:         bridgev2.LoginStepTypeUserInput,
		StepID:       googleChatPasteStep,
		Instructions: GoogleChatPasteInstructions,
		UserInputParams: &bridgev2.LoginUserInputParams{Fields: []bridgev2.LoginInputDataField{
			{Type: bridgev2.LoginInputFieldTypePassword, ID: "cookies", Name: "Copied request or cookies",
				Description: "A cURL command, a Cookie header, or a JSON object of the cookies"},
			{Type: bridgev2.LoginInputFieldTypeUsername, ID: googleChatUserAgentField, Name: "Browser user agent", Optional: true,
				Description: "Read from a cURL command. Otherwise, the same browser's navigator.userAgent"},
		}},
	}
}

func (p *googleChatPasteLogin) Start(context.Context) (*bridgev2.LoginStep, error) {
	return GoogleChatPasteStep(), nil
}

func (p *googleChatPasteLogin) Cancel() { p.inner.Cancel() }

func (p *googleChatPasteLogin) SubmitUserInput(ctx context.Context, input map[string]string) (*bridgev2.LoginStep, error) {
	cookies, ua, err := ParseGoogleCookies(input["cookies"])
	if err != nil {
		return nil, bridgev2.WrapRespErrManual(err, "IO.MOST.GOOGLECHAT.PASTE", 400)
	}
	if v := strings.TrimSpace(input[googleChatUserAgentField]); v != "" {
		ua = v
	}
	if ua != "" {
		cookies[googleChatUserAgentField] = ua
	}
	return p.inner.SubmitCookies(ctx, cookies)
}

// ParseGoogleCookies reads cookies pasted from a desktop browser: a cURL command (Copy as cURL,
// bash), a Cookie header, or a JSON object of names and values (or a cookie editor's array of
// {name, value}). It returns the cookies and the user agent a cURL command carries.
func ParseGoogleCookies(text string) (map[string]string, string, error) {
	t := strings.TrimSpace(text)
	if t == "" {
		return nil, "", errors.New("paste the copied request or cookies first")
	}
	cookies := map[string]string{}
	ua := ""
	switch {
	case strings.HasPrefix(t, "{"):
		var obj map[string]any
		if err := json.Unmarshal([]byte(t), &obj); err != nil {
			return nil, "", errors.New("that looks like JSON but can't be read")
		}
		for k, v := range obj {
			if s, ok := v.(string); ok {
				cookies[k] = s
			}
		}
	case strings.HasPrefix(t, "["):
		var arr []struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		}
		if err := json.Unmarshal([]byte(t), &arr); err != nil {
			return nil, "", errors.New("that looks like JSON but can't be read")
		}
		for _, c := range arr {
			if c.Name != "" {
				cookies[c.Name] = c.Value
			}
		}
	case strings.HasPrefix(strings.ToLower(t), "curl "):
		args := shellWords(t)
		for i := 1; i < len(args); i++ {
			next := func() string {
				if i+1 < len(args) {
					i++
					return args[i]
				}
				return ""
			}
			switch a := args[i]; a {
			case "-H", "--header":
				name, value, ok := strings.Cut(next(), ":")
				if !ok {
					continue
				}
				switch strings.ToLower(strings.TrimSpace(name)) {
				case "cookie":
					parseCookieHeader(value, cookies)
				case "user-agent":
					ua = strings.TrimSpace(value)
				}
			case "-b", "--cookie":
				parseCookieHeader(next(), cookies)
			case "-A", "--user-agent":
				ua = strings.TrimSpace(next())
			}
		}
	default:
		if name, value, ok := strings.Cut(t, ":"); ok && strings.EqualFold(strings.TrimSpace(name), "cookie") {
			t = value
		}
		parseCookieHeader(t, cookies)
	}
	if len(cookies) == 0 {
		return nil, "", errors.New("no cookies found in what you pasted")
	}
	return cookies, ua, nil
}

func parseCookieHeader(h string, into map[string]string) {
	for _, part := range strings.Split(h, ";") {
		name, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		name = strings.TrimSpace(name)
		if ok && name != "" {
			into[name] = strings.TrimSpace(value)
		}
	}
}

// shellWords splits a bash command line the way Copy as cURL (bash) quotes it: single quotes,
// double quotes with backslash escapes, $'...' strings, and backslash-newline continuations.
func shellWords(s string) []string {
	var out []string
	var cur strings.Builder
	in := false
	flush := func() {
		if in {
			out = append(out, cur.String())
			cur.Reset()
			in = false
		}
	}
	r := []rune(s)
	for i := 0; i < len(r); i++ {
		c := r[i]
		switch {
		case c == '\\' && i+1 < len(r) && (r[i+1] == '\n' || r[i+1] == '\r'):
			i++
			if r[i] == '\r' && i+1 < len(r) && r[i+1] == '\n' {
				i++
			}
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			flush()
		case c == '\'':
			in = true
			for i++; i < len(r) && r[i] != '\''; i++ {
				cur.WriteRune(r[i])
			}
		case c == '$' && i+1 < len(r) && r[i+1] == '\'':
			in = true
			for i += 2; i < len(r) && r[i] != '\''; i++ {
				if r[i] == '\\' && i+1 < len(r) {
					i++
					switch r[i] {
					case 'n':
						cur.WriteRune('\n')
					case 't':
						cur.WriteRune('\t')
					default:
						cur.WriteRune(r[i])
					}
					continue
				}
				cur.WriteRune(r[i])
			}
		case c == '"':
			in = true
			for i++; i < len(r) && r[i] != '"'; i++ {
				if r[i] == '\\' && i+1 < len(r) {
					i++
				}
				cur.WriteRune(r[i])
			}
		case c == '\\' && i+1 < len(r):
			in = true
			i++
			cur.WriteRune(r[i])
		default:
			in = true
			cur.WriteRune(c)
		}
	}
	flush()
	return out
}
