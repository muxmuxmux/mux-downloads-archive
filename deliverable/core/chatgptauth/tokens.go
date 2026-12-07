package chatgptauth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type tokenResponse struct {
	AccessToken      string `json:"access_token"`
	RefreshToken     string `json:"refresh_token"`
	IDToken          string `json:"id_token"`
	TokenType        string `json:"token_type"`
	ExpiresIn        int64  `json:"expires_in"`
	Scope            string `json:"scope"`
	EarliestRefresh  any    `json:"earliest_refresh_at"`
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

// providerError reads an OAuth or API error body. kind is set by the caller.
func providerError(op string, status int, body []byte) *ProviderError {
	var env struct {
		Error            json.RawMessage `json:"error"`
		ErrorDescription string          `json:"error_description"`
		Detail           any             `json:"detail"`
	}
	_ = json.Unmarshal(body, &env)
	pe := &ProviderError{Op: op, Status: status}
	var s string
	var obj struct {
		Code    any    `json:"code"`
		Type    string `json:"type"`
		Message string `json:"message"`
	}
	switch {
	case json.Unmarshal(env.Error, &s) == nil:
		pe.Code, pe.Message = s, env.ErrorDescription
	case json.Unmarshal(env.Error, &obj) == nil:
		if c, ok := obj.Code.(string); ok {
			pe.Code = c
		}
		if pe.Code == "" {
			pe.Code = obj.Type
		}
		pe.Message = obj.Message
	}
	if pe.Message == "" && env.Detail != nil {
		if d, ok := env.Detail.(string); ok {
			pe.Message = d
		}
	}
	pe.Code, pe.Message = trim(pe.Code), trim(pe.Message)
	return pe
}

// tokenRequest posts a form to the token endpoint. Network failures and 5xx come back as
// ProviderErrors wrapping ErrUnavailable.
func (a *Account) tokenRequest(ctx context.Context, op string, form url.Values) (*tokenResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.cfg.Issuer+tokenPath,
		strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := a.cfg.HTTPClient.Do(req)
	if err != nil {
		return nil, &ProviderError{Op: op, Message: "OpenAI could not be reached", kind: ErrUnavailable}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		pe := providerError(op, resp.StatusCode, body)
		if resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests {
			pe.kind = ErrUnavailable
		}
		return nil, pe
	}
	var tr tokenResponse
	if err := json.Unmarshal(body, &tr); err != nil {
		return nil, &ProviderError{Op: op, Status: resp.StatusCode, Message: "the response was not JSON"}
	}
	return &tr, nil
}

// setTokens keeps a fresh access token in memory. Caller holds a.mu.
func (a *Account) setTokens(tr *tokenResponse) {
	now := a.cfg.Now()
	a.access = tr.AccessToken
	exp := tr.ExpiresIn
	if exp <= 0 {
		exp = 3600
	}
	a.expiry = now.Add(time.Duration(exp) * time.Second)
	a.earliest = time.Time{}
	switch v := tr.EarliestRefresh.(type) {
	case float64:
		a.earliest = time.Unix(int64(v), 0)
	case string:
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			a.earliest = t
		}
	}
	a.backoff, a.retryAt, a.lastErr = 0, time.Time{}, nil
}

// Token returns a current access token, refreshing when under five minutes remain.
func (a *Account) Token(ctx context.Context) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.cfg.Now()
	if a.access != "" && now.Before(a.expiry) {
		left := a.expiry.Sub(now)
		if left > refreshMargin || now.Before(a.earliest) {
			return a.access, nil
		}
	}
	if err := a.refreshLocked(ctx); err != nil {
		// A transient failure inside the margin still leaves a usable token.
		if errors.Is(err, ErrUnavailable) && a.access != "" && now.Before(a.expiry) {
			return a.access, nil
		}
		return "", err
	}
	return a.access, nil
}

// Refresh forces a refresh now.
func (a *Account) Refresh(ctx context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.refreshLocked(ctx)
}

// invalidate drops a token the API rejected so the next Token refreshes, unless a concurrent
// request already replaced it.
func (a *Account) invalidate(token string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.access == token {
		a.access = ""
	}
}

// Refresh errors that end the grant (developers.openai.com/siwc, Errors and recovery).
var permanentRefresh = map[string]bool{
	"invalid_grant": true, "invalid_refresh_token": true, "token_expired": true,
	"refresh_token_expired": true, "refresh_token_invalidated": true, "refresh_token_reused": true,
	"invalid_client": true, "unauthorized_client": true,
}

// refreshLocked rotates the refresh token. Caller holds a.mu, which serializes refreshes.
func (a *Account) refreshLocked(ctx context.Context) error {
	now := a.cfg.Now()
	if now.Before(a.retryAt) {
		return a.lastErr
	}
	// Read the stored record each time, so a token another Account value rotated is used.
	rec, err := a.load()
	if err != nil {
		return err
	}
	if rec == nil || rec.ClientID == "" || rec.RefreshToken == "" {
		a.access = ""
		return ErrNotSignedIn
	}
	if rec.NeedsSignIn {
		a.access = ""
		return ErrSignInAgain
	}
	rctx, cancel := context.WithTimeout(ctx, issuerTimeout)
	defer cancel()
	tr, err := a.tokenRequest(rctx, "refresh", url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {rec.RefreshToken},
		"client_id":     {rec.ClientID},
		"resource":      {a.cfg.Resource},
	})
	if err == nil && tr.AccessToken == "" {
		err = &ProviderError{Op: "refresh", Message: "the response had no access token", kind: ErrUnavailable}
	}
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var pe *ProviderError
		if errors.As(err, &pe) && (permanentRefresh[pe.Code] || pe.Status == http.StatusUnauthorized) {
			pe.kind = ErrSignInAgain
			rec.NeedsSignIn = true
			a.access = ""
			if serr := a.save(rec); serr != nil {
				return serr
			}
			return pe
		}
		if pe != nil {
			pe.kind = ErrUnavailable
		}
		if a.backoff == 0 {
			a.backoff = minBackoff
		} else if a.backoff *= 2; a.backoff > maxBackoff {
			a.backoff = maxBackoff
		}
		a.retryAt, a.lastErr = now.Add(a.backoff), err
		return err
	}
	// The rotated refresh token is saved before the new access token is used.
	if tr.RefreshToken != "" {
		rec.RefreshToken = tr.RefreshToken
	}
	if tr.IDToken != "" {
		if c, cerr := parseIDToken(tr.IDToken); cerr == nil && strings.TrimRight(c.Iss, "/") == a.cfg.Issuer && c.hasAud(rec.ClientID) {
			rec.IDToken = tr.IDToken
			if c.Email != "" {
				rec.Email = c.Email
			}
			if pl := c.plan(); pl != "" {
				rec.Plan = pl
			}
		}
	}
	if tr.Scope != "" {
		rec.Scope = tr.Scope
	}
	if err := a.save(rec); err != nil {
		return fmt.Errorf("could not save the rotated ChatGPT sign-in: %w", err)
	}
	a.setTokens(tr)
	return nil
}

type idClaims struct {
	Iss   string          `json:"iss"`
	Aud   json.RawMessage `json:"aud"`
	Exp   float64         `json:"exp"`
	Nonce string          `json:"nonce"`
	Email string          `json:"email"`
	Auth  struct {
		Plan string `json:"chatgpt_plan_type"`
	} `json:"https://api.openai.com/auth"`
}

func (c idClaims) plan() string { return trim(c.Auth.Plan) }

func (c idClaims) hasAud(clientID string) bool {
	var one string
	if json.Unmarshal(c.Aud, &one) == nil {
		return one == clientID
	}
	var many []string
	if json.Unmarshal(c.Aud, &many) == nil {
		for _, s := range many {
			if s == clientID {
				return true
			}
		}
	}
	return false
}

func parseIDToken(tok string) (idClaims, error) {
	var c idClaims
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return c, ErrIDToken
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return c, ErrIDToken
	}
	if err := json.Unmarshal(payload, &c); err != nil {
		return c, ErrIDToken
	}
	return c, nil
}

// checkIDToken validates iss, aud, nonce and exp. The token arrives straight from the token
// endpoint over TLS, which OpenID Connect Core 3.1.3.7 accepts in place of a signature check.
func checkIDToken(tok, issuer, clientID, nonce string, now time.Time) (idClaims, error) {
	c, err := parseIDToken(tok)
	if err != nil {
		return c, err
	}
	if strings.TrimRight(c.Iss, "/") != issuer || !c.hasAud(clientID) || c.Nonce != nonce ||
		c.Exp == 0 || now.After(time.Unix(int64(c.Exp), 0).Add(time.Minute)) {
		return c, ErrIDToken
	}
	return c, nil
}
