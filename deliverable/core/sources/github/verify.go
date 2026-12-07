package github

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Token checks for the sign-in (github.md "Accounts and login"). Every failure says why, in words
// the login step shows, and carries what the log records: the status, the scopes header and a kind.

// Token kinds by prefix.
const (
	TokenClassic     = "classic"      // ghp_
	TokenOAuth       = "oauth"        // gho_
	TokenFineGrained = "fine_grained" // github_pat_
	TokenUnknown     = "unknown"
)

// CleanToken trims what pasting adds: whitespace and newlines anywhere, quotes, and a leading
// "Bearer " or "token ".
func CleanToken(raw string) string {
	t := strings.TrimSpace(raw)
	for _, p := range []string{"Bearer ", "bearer ", "token ", "Token "} {
		t = strings.TrimPrefix(t, p)
	}
	t = strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\t', '\n', '\r', '"', '\'', '`', 0x00a0, 0x200b, 0xfeff, 0x201c, 0x201d, 0x2018, 0x2019:
			return -1
		}
		return r
	}, t)
	return t
}

// TokenKindOf names a token by its prefix.
func TokenKindOf(tok string) string {
	switch {
	case strings.HasPrefix(tok, "ghp_"):
		return TokenClassic
	case strings.HasPrefix(tok, "gho_"):
		return TokenOAuth
	case strings.HasPrefix(tok, "github_pat_"):
		return TokenFineGrained
	}
	return TokenUnknown
}

// VerifyResult is what the token check learned, for the log; never the token.
type VerifyResult struct {
	Login     string
	Name      string
	TokenKind string
	// Status is the last HTTP status (0 when GitHub was not reached).
	Status int
	// Scopes is the X-OAuth-Scopes header ("" for fine-grained tokens).
	Scopes string
	// Kind is "ok" or the error kind: bad_token, missing_scopes, fine_grained, sso, rate_limited,
	// network or http.
	Kind string
}

// VerifyError is a failed token check with a message for the user.
type VerifyError struct {
	Kind    string
	Status  int
	Missing []string
	Message string
}

func (e *VerifyError) Error() string { return e.Message }

const fineGrainedHelp = "This is a fine-grained token (github_pat_…). GitHub's notifications API refuses fine-grained tokens, " +
	"so mux cannot read your inbox with it. Create a classic token instead: Settings → Developer settings → " +
	"Personal access tokens → Tokens (classic) → Generate new token (classic), with the notifications, repo, read:org and read:user scopes."

// Verify checks a token the way the source will use it: GET /user, then one page of the
// notifications inbox. It reports the token's user or a VerifyError saying what to fix.
func Verify(ctx context.Context, api, token string) (*VerifyResult, error) {
	if api == "" {
		api = DefaultAPI
	}
	api = strings.TrimRight(api, "/")
	res := &VerifyResult{TokenKind: TokenKindOf(token)}
	fail := func(kind, msg string, missing ...string) (*VerifyResult, error) {
		res.Kind = kind
		return res, &VerifyError{Kind: kind, Status: res.Status, Missing: missing, Message: msg}
	}
	if token == "" {
		return fail("bad_token", "Paste the token GitHub showed.")
	}
	get := func(path string) (*http.Response, []byte, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, api+path, nil)
		if err != nil {
			return nil, nil, err
		}
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		// GitHub refuses requests without a User-Agent.
		req.Header.Set("User-Agent", userAgent)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
		if err != nil {
			return nil, nil, err
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return resp, body, err
	}
	// classify turns a non-success answer into the reason the user sees.
	classify := func(resp *http.Response, body []byte, what string) (*VerifyResult, error) {
		res.Status = resp.StatusCode
		msg := apiMessage(body)
		switch {
		case resp.StatusCode == http.StatusUnauthorized:
			if res.TokenKind == TokenUnknown {
				return fail("bad_token", "GitHub rejected this token (401 Bad credentials). It does not look like a GitHub token: "+
					"classic tokens start with ghp_. Copy it again from GitHub.")
			}
			return fail("bad_token", "GitHub rejected this token (401 Bad credentials). Check that you copied all of it and that it "+
				"has not expired or been revoked; if in doubt, generate a new one.")
		case resp.Header.Get("X-GitHub-SSO") != "":
			url := ssoURL(resp.Header.Get("X-GitHub-SSO"))
			text := "Your organisation uses SAML single sign-on, and this token is not authorised for it yet. On GitHub, open " +
				"Settings → Developer settings → Tokens (classic), choose Configure SSO next to the token and authorise it"
			if url != "" {
				text += " (or open " + url + ")"
			}
			return fail("sso", text+". Then tap Continue again.")
		case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusForbidden &&
			(resp.Header.Get("Retry-After") != "" || resp.Header.Get("X-RateLimit-Remaining") == "0" || strings.Contains(strings.ToLower(msg), "rate limit")):
			until := time.Now().Add(time.Minute)
			if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil {
				until = time.Now().Add(time.Duration(s) * time.Second)
			} else if r, err := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
				until = time.Unix(r, 0)
			}
			return fail("rate_limited", "GitHub is limiting requests from this device until "+until.Local().Format("15:04")+". Try again then.")
		case (resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusNotFound) && what == "notifications":
			if res.TokenKind == TokenFineGrained {
				return fail("fine_grained", fineGrainedHelp)
			}
			return fail("missing_scopes", "GitHub refused to show this token the notifications inbox ("+strconv.Itoa(resp.StatusCode)+
				"). Edit the token on GitHub and tick the notifications, repo, read:org and read:user scopes.", "notifications")
		}
		text := fmt.Sprintf("GitHub answered %d while checking the token", resp.StatusCode)
		if msg != "" {
			text += ": " + msg
		}
		return fail("http", text+". Try again in a moment.")
	}

	resp, body, err := get("/user")
	if err != nil {
		if ctx.Err() != nil {
			return fail("network", "The check was cancelled; tap Continue again.")
		}
		return fail("network", "Could not reach api.github.com ("+err.Error()+"). Check the connection and try again.")
	}
	res.Status = resp.StatusCode
	res.Scopes = resp.Header.Get("X-OAuth-Scopes")
	if resp.StatusCode/100 != 2 {
		return classify(resp, body, "user")
	}
	var u ghUser
	if json.Unmarshal(body, &u) != nil || u.Login == "" {
		return fail("http", "GitHub did not say who this token belongs to. Try again in a moment.")
	}
	res.Login, res.Name = u.Login, u.Name
	// Classic and OAuth tokens list their scopes: say exactly which are missing.
	if _, listed := resp.Header["X-Oauth-Scopes"]; listed || res.TokenKind == TokenClassic || res.TokenKind == TokenOAuth {
		missing := MissingScopes(res.Scopes)
		if len(missing) > 0 {
			has := res.Scopes
			if strings.TrimSpace(has) == "" {
				has = "none"
			}
			return fail("missing_scopes", "The token is missing the scope"+plural(len(missing))+" "+joinAnd(missing)+
				" (it has: "+has+"). On GitHub open Settings → Developer settings → Tokens (classic), open this token, tick "+
				joinAnd(missing)+", and choose Update token; the token itself stays the same. Then tap Continue again.", missing...)
		}
	}
	// The inbox itself: the call the source makes, so a token that cannot read it is caught now.
	resp, body, err = get("/notifications?per_page=1")
	if err != nil {
		return fail("network", "Could not reach api.github.com ("+err.Error()+"). Check the connection and try again.")
	}
	res.Status = resp.StatusCode
	if resp.StatusCode/100 != 2 && resp.StatusCode != http.StatusNotModified {
		return classify(resp, body, "notifications")
	}
	res.Kind = "ok"
	return res, nil
}

// joinAnd lists words as "a, b and c".
func joinAnd(words []string) string {
	if len(words) <= 1 {
		return strings.Join(words, "")
	}
	return strings.Join(words[:len(words)-1], ", ") + " and " + words[len(words)-1]
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// ssoURL reads the authorisation URL from an X-GitHub-SSO header ("required; url=https://…").
func ssoURL(h string) string {
	for _, part := range strings.Split(h, ";") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(part), "url="); ok {
			return v
		}
	}
	return ""
}

// MissingScopes lists the scopes a token needs and lacks (github.md "Accounts and login"):
// notifications, repo (or public_repo), read:org and read:user, a broader scope counting for the
// narrower one.
func MissingScopes(scopes string) []string {
	var missing []string
	if !hasScope(scopes, "notifications") && !hasScope(scopes, "repo") {
		missing = append(missing, "notifications")
	}
	if !hasScope(scopes, "repo") && !hasScope(scopes, "public_repo") {
		missing = append(missing, "repo")
	}
	return append(missing, MissingPeopleScopes(scopes)...)
}

// MissingPeopleScopes lists the people pass's scopes a token lacks: read:org (or write:org,
// admin:org) and read:user (or user) (github.md "New permissions").
func MissingPeopleScopes(scopes string) []string {
	var missing []string
	if !hasScope(scopes, "read:org") && !hasScope(scopes, "write:org") && !hasScope(scopes, "admin:org") {
		missing = append(missing, "read:org")
	}
	if !hasScope(scopes, "read:user") && !hasScope(scopes, "user") {
		missing = append(missing, "read:user")
	}
	return missing
}

func hasScope(list, want string) bool {
	for _, s := range strings.Split(list, ",") {
		if strings.TrimSpace(s) == want {
			return true
		}
	}
	return false
}
