// Package exports supplies the verified transport, ready-mail and archive primitives for provider
// export templates. Providers own the data they extract and the state their product displays.
package exports

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

var ErrUntrustedURL = errors.New("The export link did not use an approved HTTPS destination")
var ErrSignIn = errors.New("The export requires a new sign-in")

// Endpoints is the exact origin allowlist of one provider. Sign-in redirects are reported to the
// application before a credential-bearing request is sent to the sign-in page.
type Endpoints struct {
	Downloads []string
	SignIn    []string
}

func HTTPS(raw string) (*url.URL, bool) {
	u, err := url.Parse(raw)
	return u, err == nil && u.Scheme == "https" && u.User == nil && u.Opaque == "" &&
		u.Hostname() != "" && (u.Port() == "" || u.Port() == "443")
}

func (p Endpoints) Allows(raw string) bool {
	u, ok := HTTPS(raw)
	return ok && slices.Contains(p.Downloads, strings.ToLower(u.Hostname()))
}

func (p Endpoints) Client(jar http.CookieJar, transport http.RoundTripper, timeout time.Duration, signIn error) *http.Client {
	if transport == nil {
		transport = http.DefaultTransport
	}
	return &http.Client{Jar: jar, Transport: allowedTransport{destinations: p, base: transport}, Timeout: timeout, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return ErrUntrustedURL
		}
		if u, ok := HTTPS(req.URL.String()); ok && slices.Contains(p.SignIn, strings.ToLower(u.Hostname())) {
			return signIn
		}
		if !p.Allows(req.URL.String()) {
			return ErrUntrustedURL
		}
		// Export URLs can contain private tokens; do not disclose the previous URL as a referrer.
		req.Header.Del("Referer")
		return nil
	}}
}

// allowedTransport also checks the initial request, before any credential can leave the app.
type allowedTransport struct {
	destinations Endpoints
	base         http.RoundTripper
}

func (t allowedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if !t.destinations.Allows(req.URL.String()) {
		return nil, ErrUntrustedURL
	}
	return t.base.RoundTrip(req)
}
