package chatgptauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"
)

// Pending is a sign-in waiting for its browser callback.
type Pending struct {
	// URL is the authorize URL to open in the system browser (Custom Tab on Android).
	URL string
	// RedirectURI is the loopback callback, http://127.0.0.1:<port>/auth/callback.
	RedirectURI string

	a        *Account
	srv      *http.Server
	host     string
	state    string
	nonce    string
	verifier string
	prior    *record // the saved record on a sign-in again, nil on a first registration

	once   sync.Once
	done   chan struct{}
	status Status
	err    error
	taken  sync.Mutex // held while one matching callback is being redeemed
}

func randomB64(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func listen(ports []int) (net.Listener, error) {
	var last error
	for _, p := range ports {
		// tcp4 on 127.0.0.1 only: never a wildcard or LAN address.
		ln, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(p)))
		if err == nil {
			return ln, nil
		}
		last = err
	}
	return nil, fmt.Errorf("%w (%v)", ErrPortInUse, last)
}

// Begin binds the loopback listener and builds the authorize URL. The caller opens URL, then
// calls Wait. Only one sign-in per account runs at a time: Begin cancels an unfinished attempt.
func (a *Account) Begin(ctx context.Context) (*Pending, error) {
	a.signing.Lock()
	defer a.signing.Unlock()
	if prev := a.current; prev != nil {
		prev.Cancel()
		<-prev.done
		a.current = nil
	}
	p, err := a.begin(ctx)
	if err != nil {
		return nil, err
	}
	a.current = p
	return p, nil
}

func (a *Account) begin(ctx context.Context) (*Pending, error) {
	if err := ctx.Err(); err != nil {
		return nil, ErrCancelled
	}
	hostID, err := HostID(a.store)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	prior, err := a.load()
	a.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if prior != nil && prior.ClientID == "" {
		prior = nil
	}
	p := &Pending{a: a, prior: prior, done: make(chan struct{})}
	if p.verifier, err = randomB64(64); err != nil {
		return nil, err
	}
	if p.state, err = randomB64(32); err != nil {
		return nil, err
	}
	if p.nonce, err = randomB64(32); err != nil {
		return nil, err
	}
	ln, err := listen(a.cfg.Ports)
	if err != nil {
		return nil, err
	}
	p.host = ln.Addr().String()
	p.RedirectURI = "http://" + p.host + callbackPath

	sum := sha256.Sum256([]byte(p.verifier))
	q := url.Values{
		"response_type":         {"code"},
		"redirect_uri":          {p.RedirectURI},
		"scope":                 {scopes},
		"resource":              {a.cfg.Resource},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(sum[:])},
		"code_challenge_method": {"S256"},
		"state":                 {p.state},
		"nonce":                 {p.nonce},
		"ext_agent_host_id":     {hostID},
	}
	if prior != nil {
		q.Set("client_id", prior.ClientID)
		if prior.IDToken != "" {
			q.Set("id_token_hint", prior.IDToken)
		}
		if prior.Email != "" {
			q.Set("login_hint", prior.Email)
		}
	} else {
		q.Set("client_id", dynamicClientID)
		q.Set("agent_name_hint", a.cfg.AgentName)
	}
	p.URL = a.cfg.Issuer + authorizePath + "?" + q.Encode()

	p.srv = &http.Server{Handler: http.HandlerFunc(p.serve), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = p.srv.Serve(ln) }()
	go func() {
		t := time.NewTimer(a.cfg.Timeout)
		defer t.Stop()
		select {
		case <-t.C:
			p.finish(Status{}, ErrTimeout)
		case <-p.done:
		}
	}()
	return p, nil
}

// Wait returns when the sign-in succeeds, fails, times out or ctx is cancelled.
func (p *Pending) Wait(ctx context.Context) (Status, error) {
	select {
	case <-p.done:
	case <-ctx.Done():
		p.finish(Status{}, ErrCancelled)
		<-p.done
	}
	return p.status, p.err
}

// Cancel ends the attempt: the listener closes and the verifier is discarded.
func (p *Pending) Cancel() { p.finish(Status{}, ErrCancelled) }

// Done is closed when the attempt has ended.
func (p *Pending) Done() <-chan struct{} { return p.done }

func (p *Pending) finish(s Status, err error) {
	p.once.Do(func() {
		p.status, p.err = s, err
		close(p.done)
		// Shutdown waits for the in-flight callback response to be written.
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = p.srv.Shutdown(ctx)
		}()
	})
}

// SignIn runs Begin, open and Wait.
func (a *Account) SignIn(ctx context.Context, open func(authorizeURL string) error) (Status, error) {
	p, err := a.Begin(ctx)
	if err != nil {
		return Status{}, err
	}
	if err := open(p.URL); err != nil {
		p.Cancel()
		<-p.done
		return Status{}, fmt.Errorf("could not open the browser: %w", err)
	}
	return p.Wait(ctx)
}

const (
	pageOK     = `<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>mux</title><p>Signed in with ChatGPT. You can return to mux.</p>`
	pageFailed = `<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>mux</title><p>Sign-in did not finish. Return to mux to see why.</p>`
)

func (p *Pending) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if r.URL.Path != callbackPath {
		http.NotFound(w, r)
		return
	}
	// A DNS-rebinding page arrives under another Host; the browser's own redirect uses ours.
	if r.Method != http.MethodGet || r.Host != p.host {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	select {
	case <-p.done:
		http.Error(w, "this sign-in has ended", http.StatusBadRequest)
		return
	default:
	}
	q := r.URL.Query()
	if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(p.state)) != 1 {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if code := q.Get("error"); code != "" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(pageFailed))
		p.finish(Status{}, &ProviderError{Op: "authorize", Code: trim(code), Message: trim(q.Get("error_description"))})
		return
	}
	code := q.Get("code")
	if code == "" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	// Accept only the first matching callback; a concurrent duplicate is refused.
	if !p.taken.TryLock() {
		http.Error(w, "this sign-in is already being completed", http.StatusBadRequest)
		return
	}
	s, err := p.redeem(r.Context(), code, q.Get("client_id"))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err != nil {
		_, _ = w.Write([]byte(pageFailed))
	} else {
		_, _ = w.Write([]byte(pageOK))
	}
	p.finish(s, err)
}

func (p *Pending) redeem(ctx context.Context, code, cbClientID string) (Status, error) {
	clientID := cbClientID
	if p.prior != nil {
		if cbClientID != "" && cbClientID != p.prior.ClientID {
			return Status{}, ErrClientID
		}
		clientID = p.prior.ClientID
	} else if cbClientID == "" || cbClientID == dynamicClientID {
		return Status{}, ErrClientID
	}
	a := p.a
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), issuerTimeout)
	defer cancel()
	tr, err := a.tokenRequest(ctx, "token", url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {clientID},
		"code":          {code},
		"code_verifier": {p.verifier},
		"redirect_uri":  {p.RedirectURI},
		"resource":      {a.cfg.Resource},
	})
	if err != nil {
		return Status{}, err
	}
	if tr.AccessToken == "" || tr.RefreshToken == "" {
		return Status{}, &ProviderError{Op: "token", Message: "the response had no tokens"}
	}
	claims, err := checkIDToken(tr.IDToken, a.cfg.Issuer, clientID, p.nonce, a.cfg.Now())
	if err != nil {
		return Status{}, err
	}
	rec := &record{ClientID: clientID, RefreshToken: tr.RefreshToken, IDToken: tr.IDToken,
		Email: claims.Email, Plan: claims.plan(), Scope: tr.Scope}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.save(rec); err != nil {
		return Status{}, err
	}
	a.setTokens(tr)
	return Status{SignedIn: true, Email: rec.Email, Plan: rec.Plan}, nil
}
