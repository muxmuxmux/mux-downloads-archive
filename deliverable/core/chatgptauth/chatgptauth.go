// Package chatgptauth is the mux assistant's "Sign in with ChatGPT" provider account (mux-ai.md, "ChatGPT
// sign-in"). It implements OpenAI's published flow for open-source and locally hosted apps:
// dynamic client registration, PKCE S256, a single-use 127.0.0.1 loopback callback, rotating
// refresh tokens, revocation on sign-out, and a bearer-authorized client for api.openai.com.
//
// The refresh token, issued client ID and ID token live only in the secret store; access tokens
// live only in memory. No error message or log line carries a token.
package chatgptauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"most/core/netguard"
	"most/core/secrets"
)

// Defaults from developers.openai.com/siwc.
const (
	DefaultIssuer   = "https://auth.openai.com"
	DefaultAPIBase  = "https://api.openai.com/v1"
	DefaultResource = "https://api.openai.com/v1"
	DefaultAgent    = "mux"
	DefaultPort     = 1455

	authorizePath = "/api/accounts/authorize"
	tokenPath     = "/api/accounts/oauth/token"
	discoveryPath = "/.well-known/openid-configuration"
	callbackPath  = "/auth/callback"

	dynamicClientID = "dynamic_agent_client"
	scopes          = "openid profile email offline_access resource.invoke chatgpt.tokens.use.direct"

	refreshMargin = 5 * time.Minute
	minBackoff    = 5 * time.Second
	maxBackoff    = 5 * time.Minute
	issuerTimeout = 30 * time.Second
)

// Errors a caller can branch on with errors.Is.
var (
	// ErrNotSignedIn: the account has no saved sign-in.
	ErrNotSignedIn = errors.New("not signed in with ChatGPT")
	// ErrSignInAgain: the refresh failed permanently; the account shows Sign in again.
	ErrSignInAgain = errors.New("ChatGPT sign-in expired; sign in again")
	// ErrUnavailable: a transient issuer or network failure; the refresh is backing off.
	ErrUnavailable = errors.New("ChatGPT sign-in is temporarily unavailable")
	// ErrPortInUse: no loopback port could be bound for the callback.
	ErrPortInUse = errors.New("another app is using the sign-in port; close it and try again")
	// ErrCancelled: the user or caller cancelled the sign-in.
	ErrCancelled = errors.New("sign-in cancelled")
	// ErrTimeout: no valid callback arrived in time.
	ErrTimeout = errors.New("sign-in timed out")
	// ErrClientID: the callback's client ID was missing on registration or differs from the saved one.
	ErrClientID = errors.New("the sign-in returned an unexpected client ID")
	// ErrIDToken: the ID token failed its iss, aud, nonce or exp check.
	ErrIDToken = errors.New("the sign-in returned an invalid ID token")
	// ErrRevokeUnconfirmed: sign-out deleted local tokens but could not confirm revocation.
	ErrRevokeUnconfirmed = errors.New("signed out on this device; OpenAI did not confirm the revocation")
)

// ProviderError is an error OpenAI returned: an OAuth error (`error`, `error_description`), an
// API error (`error.code`, `error.message`) or a pre-stream `detail`. Message is the provider's
// own text, safe to show; it never contains a token.
type ProviderError struct {
	Op      string // "authorize", "token", "refresh", "revoke", "models"
	Status  int
	Code    string
	Message string
	kind    error // ErrSignInAgain, ErrUnavailable or nil
}

func (e *ProviderError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = http.StatusText(e.Status)
	}
	if e.Code != "" {
		return fmt.Sprintf("ChatGPT %s failed (%s): %s", e.Op, e.Code, msg)
	}
	return fmt.Sprintf("ChatGPT %s failed (%d): %s", e.Op, e.Status, msg)
}

func (e *ProviderError) Unwrap() error { return e.kind }

// Config points the account at OpenAI. The zero value uses the production endpoints.
type Config struct {
	Issuer    string // default DefaultIssuer
	APIBase   string // default DefaultAPIBase
	Resource  string // default DefaultResource
	AgentName string // default DefaultAgent
	// Ports are the loopback ports tried in order; 0 asks the OS for a free one.
	// Default: 1455, then any free port.
	Ports []int
	// Timeout bounds a sign-in attempt. Default 10 minutes.
	Timeout time.Duration
	// HTTPClient reaches the issuer and the API. Default: a client that dials only public addresses.
	HTTPClient *http.Client
	Now        func() time.Time

	sleep func(context.Context, time.Duration) error // revocation backoff; tests replace it
}

func (c Config) withDefaults() Config {
	if c.Issuer == "" {
		c.Issuer = DefaultIssuer
	}
	c.Issuer = strings.TrimRight(c.Issuer, "/")
	if c.APIBase == "" {
		c.APIBase = DefaultAPIBase
	}
	c.APIBase = strings.TrimRight(c.APIBase, "/")
	if c.Resource == "" {
		c.Resource = DefaultResource
	}
	if c.AgentName == "" {
		c.AgentName = DefaultAgent
	}
	if len(c.Ports) == 0 {
		c.Ports = []int{DefaultPort, 0}
	}
	if c.Timeout <= 0 {
		c.Timeout = 10 * time.Minute
	}
	if c.HTTPClient == nil {
		c.HTTPClient = &http.Client{Transport: &http.Transport{
			DialContext: netguard.DialPublic, TLSHandshakeTimeout: 10 * time.Second,
			ResponseHeaderTimeout: 60 * time.Second, ForceAttemptHTTP2: true,
		}}
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.sleep == nil {
		c.sleep = func(ctx context.Context, d time.Duration) error {
			t := time.NewTimer(d)
			defer t.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-t.C:
				return nil
			}
		}
	}
	return c
}

// record is the account's persisted state, one JSON value in the secret store.
type record struct {
	ClientID     string `json:"client_id"`
	RefreshToken string `json:"refresh_token,omitempty"`
	IDToken      string `json:"id_token,omitempty"`
	Email        string `json:"email,omitempty"`
	Plan         string `json:"plan,omitempty"`
	Scope        string `json:"scope,omitempty"`
	NeedsSignIn  bool   `json:"needs_sign_in,omitempty"`
}

// Status is what the Accounts page shows for the account.
type Status struct {
	SignedIn    bool   // a refresh token is saved and usable
	NeedsSignIn bool   // a permanent refresh failure; show Sign in again
	Email       string // display label from the ID token
	Plan        string // ChatGPT plan type, when the ID token carries it
}

// Model is one entry of the account's model list.
type Model struct {
	Slug        string // sent as the request's model
	DisplayName string
}

// Provider is the surface the mux assistant engine uses for a ChatGPT-plan account.
type Provider interface {
	// SignIn runs the browser sign-in: it binds the loopback listener, calls open with the
	// authorize URL and waits for the callback, a cancel (ctx) or the timeout.
	SignIn(ctx context.Context, open func(authorizeURL string) error) (Status, error)
	// SignOut revokes the refresh token at the issuer and deletes the account's secrets.
	SignOut(ctx context.Context) error
	// Refresh forces a token refresh now.
	Refresh(ctx context.Context) error
	// Token returns a current access token, refreshing when under five minutes remain.
	Token(ctx context.Context) (string, error)
	// HTTPClient sends the bearer token to the API host only, refreshing once after a 401.
	HTTPClient() *http.Client
	// Models lists the models the account may use.
	Models(ctx context.Context) ([]Model, error)
	// Status reports the saved sign-in.
	Status() (Status, error)
}

var _ Provider = (*Account)(nil)

// Account is one ChatGPT sign-in, stored under muxai/chatgpt/<id>.
type Account struct {
	cfg   Config
	store secrets.Store
	id    string

	mu       sync.Mutex // serializes refreshes and guards the fields below
	access   string
	expiry   time.Time
	earliest time.Time
	backoff  time.Duration
	retryAt  time.Time
	lastErr  error

	signing sync.Mutex // guards current
	current *Pending   // the running sign-in attempt, if any
}

// New returns the account with the given mux account ID. It does no I/O.
func New(store secrets.Store, accountID string, cfg Config) *Account {
	return &Account{cfg: cfg.withDefaults(), store: store, id: accountID}
}

// SecretKey is the secret-store key of an account's record.
func SecretKey(accountID string) string { return "muxai/chatgpt/" + accountID }

func (a *Account) key() string { return SecretKey(a.id) }

func (a *Account) load() (*record, error) {
	v, err := a.store.Get(a.key())
	if errors.Is(err, secrets.ErrNotFound) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var r record
	if err := json.Unmarshal([]byte(v), &r); err != nil {
		return nil, fmt.Errorf("the saved ChatGPT sign-in is unreadable: %w", err)
	}
	return &r, nil
}

func (a *Account) save(r *record) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return a.store.Put(a.key(), string(data))
}

// Status reports the saved sign-in without contacting OpenAI.
func (a *Account) Status() (Status, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	r, err := a.load()
	if err != nil || r == nil {
		return Status{}, err
	}
	return Status{SignedIn: r.RefreshToken != "" && !r.NeedsSignIn, NeedsSignIn: r.NeedsSignIn,
		Email: r.Email, Plan: r.Plan}, nil
}

// trim caps provider text so a hostile or verbose response cannot flood the UI or the log.
func trim(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	return s
}
