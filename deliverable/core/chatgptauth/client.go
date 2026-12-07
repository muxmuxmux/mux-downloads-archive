package chatgptauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// HTTPClient returns a client for api.openai.com that adds the bearer token, refreshes once
// after a 401 and retries the request once. It refuses to send a request to any other host, so
// the token never leaves the API origin.
func (a *Account) HTTPClient() *http.Client {
	base := a.cfg.HTTPClient.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	u, _ := url.Parse(a.cfg.APIBase)
	return &http.Client{
		Transport: &bearer{a: a, base: base, scheme: u.Scheme, host: u.Host},
		// A redirect would re-send the request to wherever it points; the API never redirects.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

type bearer struct {
	a      *Account
	base   http.RoundTripper
	scheme string
	host   string
}

func (b *bearer) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != b.scheme || req.URL.Host != b.host {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, fmt.Errorf("refusing to send ChatGPT credentials to %s", req.URL.Host)
	}
	tok, err := b.a.Token(req.Context())
	if err != nil {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, err
	}
	first := req.Clone(req.Context())
	first.Header.Set("Authorization", "Bearer "+tok)
	resp, err := b.base.RoundTrip(first)
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		return resp, err
	}
	// Retry once only when the body can be replayed.
	if req.Body != nil && req.GetBody == nil {
		return resp, nil
	}
	b.a.invalidate(tok)
	tok2, terr := b.a.Token(req.Context())
	if terr != nil {
		return resp, nil // the caller sees the 401; Status shows Sign in again when permanent
	}
	retry := req.Clone(req.Context())
	if req.GetBody != nil {
		body, berr := req.GetBody()
		if berr != nil {
			return resp, nil
		}
		retry.Body = body
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	_ = resp.Body.Close()
	retry.Header.Set("Authorization", "Bearer "+tok2)
	return b.base.RoundTrip(retry)
}

// Models lists the models the account may use: GET /models, entries with visibility "list".
func (a *Account) Models(ctx context.Context) ([]Model, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.cfg.APIBase+"/models", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := a.HTTPClient().Do(req)
	if err != nil {
		var pe *ProviderError
		if errors.As(err, &pe) || errors.Is(err, ErrNotSignedIn) || errors.Is(err, ErrSignInAgain) {
			return nil, err
		}
		return nil, &ProviderError{Op: "models", Message: "OpenAI could not be reached", kind: ErrUnavailable}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode/100 != 2 {
		pe := providerError("models", resp.StatusCode, body)
		if resp.StatusCode >= 500 {
			pe.kind = ErrUnavailable
		}
		return nil, pe
	}
	var list struct {
		Models []struct {
			Slug        string `json:"slug"`
			DisplayName string `json:"display_name"`
			Visibility  string `json:"visibility"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, &ProviderError{Op: "models", Status: resp.StatusCode, Message: "the model list was not JSON"}
	}
	var out []Model
	for _, m := range list.Models {
		if m.Visibility != "list" || m.Slug == "" {
			continue
		}
		name := m.DisplayName
		if name == "" {
			name = m.Slug
		}
		out = append(out, Model{Slug: m.Slug, DisplayName: name})
	}
	return out, nil
}

// SignOut revokes the refresh token at the issuer, retrying network and 5xx failures a few
// times, then deletes the account's record whatever the revocation's outcome. A revocation that
// could not be confirmed returns an error wrapping ErrRevokeUnconfirmed after the delete.
func (a *Account) SignOut(ctx context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	rec, err := a.load()
	if err != nil {
		return err
	}
	a.access, a.expiry, a.retryAt, a.backoff, a.lastErr = "", time.Time{}, time.Time{}, 0, nil
	if rec == nil {
		return nil
	}
	var revokeErr error
	if rec.RefreshToken != "" && rec.ClientID != "" {
		revokeErr = a.revoke(ctx, rec)
	}
	if err := a.store.Delete(a.key()); err != nil {
		return err
	}
	if revokeErr != nil {
		return fmt.Errorf("%w: %v", ErrRevokeUnconfirmed, revokeErr)
	}
	return nil
}

func (a *Account) revocationEndpoint(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.cfg.Issuer+discoveryPath, nil)
	if err != nil {
		return "", err
	}
	resp, err := a.cfg.HTTPClient.Do(req)
	if err != nil {
		return "", &ProviderError{Op: "revoke", Message: "OpenAI could not be reached", kind: ErrUnavailable}
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		pe := &ProviderError{Op: "revoke", Status: resp.StatusCode, Message: "discovery failed"}
		if resp.StatusCode >= 500 {
			pe.kind = ErrUnavailable
		}
		return "", pe
	}
	var doc struct {
		Revocation string `json:"revocation_endpoint"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&doc); err != nil || doc.Revocation == "" {
		return "", &ProviderError{Op: "revoke", Message: "the issuer names no revocation endpoint"}
	}
	// The refresh token goes only to the issuer's own origin.
	ru, err := url.Parse(doc.Revocation)
	iu, _ := url.Parse(a.cfg.Issuer)
	if err != nil || ru.Scheme != iu.Scheme || ru.Host != iu.Host {
		return "", &ProviderError{Op: "revoke", Message: "the revocation endpoint is not on the issuer's host"}
	}
	return doc.Revocation, nil
}

func (a *Account) revoke(ctx context.Context, rec *record) error {
	const attempts = 3
	var last error
	delay := time.Second
	for i := 0; i < attempts; i++ {
		if i > 0 {
			if err := a.cfg.sleep(ctx, delay); err != nil {
				return last
			}
			delay *= 2
		}
		last = a.revokeOnce(ctx, rec)
		if last == nil || !errors.Is(last, ErrUnavailable) {
			return last
		}
	}
	return last
}

func (a *Account) revokeOnce(ctx context.Context, rec *record) error {
	ctx, cancel := context.WithTimeout(ctx, issuerTimeout)
	defer cancel()
	endpoint, err := a.revocationEndpoint(ctx)
	if err != nil {
		return err
	}
	form := url.Values{"token": {rec.RefreshToken}, "token_type_hint": {"refresh_token"}, "client_id": {rec.ClientID}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := a.cfg.HTTPClient.Do(req)
	if err != nil {
		return &ProviderError{Op: "revoke", Message: "OpenAI could not be reached", kind: ErrUnavailable}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	pe := providerError("revoke", resp.StatusCode, body)
	if resp.StatusCode >= 500 {
		pe.kind = ErrUnavailable
	}
	return pe
}
