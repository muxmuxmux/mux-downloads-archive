package reddit

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/id"
)

// ErrSessionRejected means Reddit no longer accepts the stored cookies: the user must log in again
// (chat-networks.md "Session renewal and health").
var ErrSessionRejected = errors.New("Reddit no longer accepts this session; log in again")

// chatToken is a Reddit chat JWT and when it expires.
type chatToken struct {
	Token   string
	Expires time.Time
}

// usable reports whether the token has more than the renewal margin left.
func (t chatToken) usable(now time.Time) bool {
	return t.Token != "" && t.Expires.After(now.Add(renewBefore))
}

// renewBefore is how long before expiry the chat token is renewed.
const renewBefore = time.Hour

// rsAppToken finds the <rs-app token="{json}"> attribute Reddit renders on its chat page.
var rsAppToken = regexp.MustCompile(`<rs-app[^>]*\stoken="([^"]*)"`)

// parseChatPage reads the chat token from the chat page's HTML.
func parseChatPage(body []byte) (chatToken, error) {
	m := rsAppToken.FindSubmatch(body)
	if m == nil {
		return chatToken{}, errors.New("the chat page has no chat token")
	}
	var blob struct {
		Token   string  `json:"token"`
		Expires float64 `json:"expires"`
	}
	if err := json.Unmarshal([]byte(html.UnescapeString(string(m[1]))), &blob); err != nil {
		return chatToken{}, fmt.Errorf("the chat page's token is not JSON: %w", err)
	}
	if blob.Token == "" {
		return chatToken{}, errors.New("the chat page's token is empty")
	}
	t := chatToken{Token: blob.Token}
	if blob.Expires > 0 {
		t.Expires = time.UnixMilli(int64(blob.Expires))
	} else {
		t.Expires = jwtExpiry(blob.Token)
	}
	return t, nil
}

// tokenFromPage accepts what the login page's script read: the bare JWT, or the rs-app JSON.
func tokenFromPage(raw string) chatToken {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return chatToken{}
	}
	if strings.HasPrefix(raw, "{") {
		var blob struct {
			Token   string  `json:"token"`
			Expires float64 `json:"expires"`
		}
		if json.Unmarshal([]byte(raw), &blob) != nil || blob.Token == "" {
			return chatToken{}
		}
		if blob.Expires > 0 {
			return chatToken{Token: blob.Token, Expires: time.UnixMilli(int64(blob.Expires))}
		}
		raw = blob.Token
	}
	return chatToken{Token: raw, Expires: jwtExpiry(raw)}
}

type jwtClaims struct {
	Exp float64 `json:"exp"`
	Sub string  `json:"sub"`
}

// readClaims reads a JWT's claims without verifying it.
func readClaims(token string) (c jwtClaims) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return c
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return c
	}
	_ = json.Unmarshal(payload, &c)
	return c
}

// jwtExpiry reads a JWT's exp claim, or returns the zero time.
func jwtExpiry(token string) time.Time {
	if c := readClaims(token); c.Exp > 0 {
		return time.Unix(int64(c.Exp), 0)
	}
	return time.Time{}
}

// jwtSubject reads a JWT's sub claim.
func jwtSubject(token string) string {
	return readClaims(token).Sub
}

// cookieHeader joins the stored cookies into a Cookie header, without token_v2: leaving it out
// makes Reddit mint a fresh chat token.
func cookieHeader(cookies map[string]string) string {
	names := make([]string, 0, len(cookies))
	for name := range cookies {
		if name != "token_v2" && cookies[name] != "" {
			names = append(names, name)
		}
	}
	// A stable order keeps requests alike.
	sort.Strings(names)
	var b strings.Builder
	for i, name := range names {
		if i > 0 {
			b.WriteString("; ")
		}
		b.WriteString(name + "=" + cookies[name])
	}
	return b.String()
}

// mintToken requests the chat page with the account's cookies and reads a fresh chat token from it.
// Cookies Reddit sets on the way are merged into cookies. A sign-in page, or a page without a
// token, means the session is gone (ErrSessionRejected); anything else is transient.
func (rc *RedditConnector) mintToken(ctx context.Context, cookies map[string]string) (chatToken, error) {
	if cookies["reddit_session"] == "" {
		return chatToken{}, ErrSessionRejected
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rc.WebURL+"/chat/", nil)
	if err != nil {
		return chatToken{}, err
	}
	req.Header.Set("Cookie", cookieHeader(cookies))
	req.Header.Set("User-Agent", rc.UserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	client := &http.Client{
		Timeout: 30 * time.Second,
		// Each hop's cookies are kept, and the hops stay on Reddit.
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			for _, c := range r.Response.Cookies() {
				if c.Value != "" {
					cookies[c.Name] = c.Value
				}
			}
			r.Header.Set("Cookie", cookieHeader(cookies))
			return nil
		},
		Transport: rc.transport(),
	}
	resp, err := client.Do(req)
	if err != nil {
		return chatToken{}, fmt.Errorf("couldn't reach Reddit's chat page: %w", err)
	}
	defer resp.Body.Close()
	for _, c := range resp.Cookies() {
		if c.Value != "" {
			cookies[c.Name] = c.Value
		}
	}
	if isLoginPage(resp.Request.URL.Path) {
		return chatToken{}, ErrSessionRejected
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return chatToken{}, ErrSessionRejected
	case resp.StatusCode != http.StatusOK:
		return chatToken{}, fmt.Errorf("Reddit's chat page answered HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return chatToken{}, fmt.Errorf("couldn't read Reddit's chat page: %w", err)
	}
	t, err := parseChatPage(body)
	if err != nil {
		// Signed out, Reddit renders the page without a chat token.
		return chatToken{}, fmt.Errorf("%w (%v)", ErrSessionRejected, err)
	}
	return t, nil
}

func isLoginPage(path string) bool {
	path = strings.ToLower(path)
	return strings.HasPrefix(path, "/login") || strings.HasPrefix(path, "/account/login") || strings.HasPrefix(path, "/register")
}

// loginTypeRedditToken is the only login flow Reddit's homeserver offers.
const loginTypeRedditToken mautrix.AuthType = "com.reddit.token"

// deviceName labels the linked device on Reddit's chat server.
const deviceName = "mux"

// matrixLogin turns a chat token into a Matrix session on Reddit's homeserver, reusing deviceID when
// set so renewals do not add devices.
func (rc *RedditConnector) matrixLogin(ctx context.Context, t chatToken, deviceID id.DeviceID) (*mautrix.RespLogin, error) {
	cli, err := rc.newMatrixClient("", "")
	if err != nil {
		return nil, err
	}
	// The request carries only what Reddit's web client sends: no identifier.
	body := map[string]any{"type": loginTypeRedditToken, "token": t.Token, "initial_device_display_name": deviceName}
	if deviceID != "" {
		body["device_id"] = deviceID
	}
	var resp *mautrix.RespLogin
	_, err = cli.MakeRequest(ctx, http.MethodPost, cli.BuildClientURL("v3", "login"), body, &resp)
	if err == nil && resp == nil {
		err = errors.New("empty login response")
	}
	if err != nil {
		if errors.Is(err, mautrix.MForbidden) || errors.Is(err, mautrix.MUnknownToken) {
			return nil, fmt.Errorf("%w (the chat server refused the token: %v)", ErrSessionRejected, err)
		}
		return nil, fmt.Errorf("couldn't log in to Reddit's chat server: %w", err)
	}
	if resp.AccessToken == "" {
		// Reddit's server returns the JWT itself; keep it if a version leaves it out.
		resp.AccessToken = t.Token
	}
	return resp, nil
}
