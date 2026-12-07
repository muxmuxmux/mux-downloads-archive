// Package outlook is Outlook's sign-in (email.md, Outlook): the OAuth 2.0 authorization code flow
// with PKCE against the Microsoft identity platform, through an app registration the user created
// (outlook-setup.md), and the access tokens the gmail source's XOAUTH2 login uses. Mail itself runs
// through the gmail source with its Outlook provider.
package outlook

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"most/core/people"
	"most/core/sources/gmail"
)

const (
	Network = "outlook"

	// LoginBase is the Microsoft identity platform; tests replace it with a local fake.
	LoginBase = "https://login.microsoftonline.com"
	// Tenant is the endpoint for both personal and work accounts (outlook-setup.md, step 2).
	Tenant = "common"
	// RedirectURI is the native-client redirect the registration lists (outlook-setup.md).
	RedirectURI = "https://login.microsoftonline.com/common/oauth2/nativeclient"
	// Scopes are IMAP, SMTP, a refresh token and the ID token that tells personal from work.
	Scopes = "https://outlook.office.com/IMAP.AccessAsUser.All https://outlook.office.com/SMTP.Send offline_access openid"

	// PersonalTenant is the tenant ID of every personal Microsoft account.
	PersonalTenant = "9188040d-6c67-4c5b-b112-36a304b66dad"

	IMAPAddr         = "outlook.office365.com:993"
	PersonalSMTPAddr = "smtp-mail.outlook.com:587"
	WorkSMTPAddr     = "smtp.office365.com:587"

	// renewBefore is how long before expiry an access token is renewed.
	renewBefore = 5 * time.Minute
)

// AccountID is the most account ID of an Outlook address.
func AccountID(address string) string { return Network + ":" + people.NormalizeEmail(address) }

// SMTPAddr is the SMTP server of an account's tenant (email.md, Outlook, Personal or work).
func SMTPAddr(tenantID string) string {
	if tenantID == "" || tenantID == PersonalTenant {
		return PersonalSMTPAddr
	}
	return WorkSMTPAddr
}

var guidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// ValidClientID reports whether s looks like an Entra application (client) ID, a GUID.
func ValidClientID(s string) bool { return guidRe.MatchString(s) }

// PKCE is one sign-in's verifier, challenge and state.
type PKCE struct {
	Verifier, Challenge, State string
}

func randomString(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// NewPKCE makes a fresh verifier (43 characters), its S256 challenge and a state.
func NewPKCE() PKCE {
	v := randomString(32)
	sum := sha256.Sum256([]byte(v))
	return PKCE{Verifier: v, Challenge: base64.RawURLEncoding.EncodeToString(sum[:]), State: randomString(16)}
}

// AuthorizeURL is Microsoft's sign-in page for one sign-in.
func AuthorizeURL(base, clientID, loginHint string, p PKCE) string {
	q := url.Values{
		"client_id": {clientID}, "response_type": {"code"}, "redirect_uri": {RedirectURI},
		"response_mode": {"query"}, "scope": {Scopes}, "state": {p.State},
		"code_challenge": {p.Challenge}, "code_challenge_method": {"S256"}, "prompt": {"select_account"},
	}
	if loginHint != "" {
		q.Set("login_hint", loginHint)
	}
	return base + "/" + Tenant + "/oauth2/v2.0/authorize?" + q.Encode()
}

// RedirectPattern matches the redirect's address, where the webview reads the result.
var RedirectPattern = "^" + regexp.QuoteMeta(RedirectURI) + `\?`

// ExtractJS reads the code, state and error from the redirect's address in the login webview
// (login-and-health.md, extract_js). On any other page it never settles.
const ExtractJS = `new Promise(function (resolve) {
  try {
    var u = new URL(location.href);
    if (u.origin + u.pathname !== "` + RedirectURI + `") return;
    var p = u.searchParams, out = {};
    ["code", "state", "error", "error_description"].forEach(function (k) { if (p.get(k)) out[k] = p.get(k); });
    if (!out.code && out.error) out.code = "error";
    if (out.code) resolve(out);
  } catch (e) {}
})`

// Token is what a code or refresh token redeems for.
type Token struct {
	Access   string
	Refresh  string
	Expiry   time.Time
	TenantID string
	// Username is the ID token's preferred_username (the sign-in address), when present.
	Username string
}

// ErrRejected marks a code or refresh token Microsoft refused; signing in again is the remedy.
var ErrRejected = errors.New("Microsoft refused the sign-in")

type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
	IDToken      string `json:"id_token"`
	Error        string `json:"error"`
	Description  string `json:"error_description"`
}

var httpClient = &http.Client{Timeout: 30 * time.Second}

// postToken calls the token endpoint. Refusals wrap ErrRejected; anything else is temporary and
// wraps gmail.ErrAuthUnavailable. Error text never carries a token or code.
func postToken(ctx context.Context, base string, form url.Values) (*Token, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/"+Tenant+"/oauth2/v2.0/token", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", gmail.ErrAuthUnavailable, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", gmail.ErrAuthUnavailable, err)
	}
	var tr tokenResponse
	_ = json.Unmarshal(body, &tr)
	if resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests {
		return nil, fmt.Errorf("%w: Microsoft answered %d", gmail.ErrAuthUnavailable, resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK || tr.AccessToken == "" {
		reason := tr.Error
		if reason == "" {
			reason = resp.Status
		}
		return nil, fmt.Errorf("%w: %s", ErrRejected, firstLine(reason+": "+tr.Description))
	}
	tok := &Token{Access: tr.AccessToken, Refresh: tr.RefreshToken, Expiry: time.Now().Add(time.Duration(tr.ExpiresIn) * time.Second)}
	if tr.ExpiresIn <= 0 {
		tok.Expiry = time.Now().Add(time.Hour)
	}
	tok.TenantID, tok.Username = idClaims(tr.IDToken)
	return tok, nil
}

func firstLine(s string) string {
	s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), ":"))
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

// idClaims reads the tenant and the sign-in name from an ID token. The token came straight from the
// token endpoint over TLS and only routes the account to its servers, so its signature is not
// checked here; IMAP verifies the login itself.
func idClaims(idToken string) (tenant, username string) {
	parts := strings.Split(idToken, ".")
	if len(parts) < 2 {
		return "", ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return "", ""
	}
	var c struct {
		TID               string `json:"tid"`
		PreferredUsername string `json:"preferred_username"`
		Email             string `json:"email"`
	}
	if json.Unmarshal(raw, &c) != nil {
		return "", ""
	}
	username = c.PreferredUsername
	if username == "" {
		username = c.Email
	}
	return c.TID, username
}

// Redeem exchanges an authorization code for tokens, with the sign-in's PKCE verifier.
func Redeem(ctx context.Context, base, clientID, code, verifier string) (*Token, error) {
	return postToken(ctx, base, url.Values{
		"client_id": {clientID}, "grant_type": {"authorization_code"}, "code": {code},
		"redirect_uri": {RedirectURI}, "code_verifier": {verifier}, "scope": {Scopes},
	})
}

// Renew redeems a refresh token for a new access token (and usually a new refresh token).
func Renew(ctx context.Context, base, clientID, refresh string) (*Token, error) {
	return postToken(ctx, base, url.Values{
		"client_id": {clientID}, "grant_type": {"refresh_token"}, "refresh_token": {refresh}, "scope": {Scopes},
	})
}

// Source keeps one account's access token current (email.md, Outlook, Tokens). It is a
// gmail.TokenSource.
type Source struct {
	Base     string
	ClientID string
	// Save stores a renewed refresh token in the secret store.
	Save func(refresh string) error

	mu      sync.Mutex
	refresh string
	access  string
	expiry  time.Time
}

// NewSource starts from a stored refresh token, and the access token of a sign-in just made if any.
func NewSource(base, clientID, refresh string, current *Token, save func(string) error) *Source {
	s := &Source{Base: base, ClientID: clientID, Save: save, refresh: refresh}
	if current != nil {
		s.access, s.expiry = current.Access, current.Expiry
	}
	return s
}

// Token returns a current access token, renewing it when it is close to expiry or fresh is set.
// A refused refresh token returns gmail.ErrBadCredentials, which turns the account red.
func (s *Source) Token(fresh bool) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !fresh && s.access != "" && time.Until(s.expiry) > renewBefore {
		return s.access, nil
	}
	if s.refresh == "" {
		return "", fmt.Errorf("%w: no refresh token; sign in again", gmail.ErrBadCredentials)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	tok, err := Renew(ctx, s.Base, s.ClientID, s.refresh)
	if err != nil {
		if errors.Is(err, ErrRejected) {
			return "", fmt.Errorf("%w: %v", gmail.ErrBadCredentials, err)
		}
		return "", err
	}
	s.access, s.expiry = tok.Access, tok.Expiry
	if tok.Refresh != "" && tok.Refresh != s.refresh {
		s.refresh = tok.Refresh
		if s.Save != nil {
			if err := s.Save(tok.Refresh); err != nil {
				return "", fmt.Errorf("save the renewed refresh token: %w", err)
			}
		}
	}
	return s.access, nil
}
