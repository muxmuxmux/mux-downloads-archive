package gphotos

import (
	"context"
	"errors"
	"html"
	"io"
	"mime"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// The Google session kept for the export schedule (google-photos.md "The stored Google session"):
// the Takeout browser's cookies, the account's index and the user agent, kept in the secret store
// under SessionKey from the first sign-in until the schedule ends, so each new export downloads by
// itself. It is deleted when the schedule ends, on Sign out and on Forget. Never logged.

// SessionKey is the secret store key of the stored session.
const SessionKey = "gphotos/takeout/session"

// ScheduleLength is how long a scheduled export repeats: the session is kept that long after Setup.
const ScheduleLength = 365 * 24 * time.Hour

// Session is the stored Google session.
type Session struct {
	Cookies   map[string]string `json:"cookies"`
	AuthUser  int               `json:"authuser"`
	UserAgent string            `json:"user_agent"`
	// Account is the account's address as the page showed it, for Settings and to prefill a
	// sign-in; never logged.
	Account string `json:"account,omitempty"`
	// SavedTS is when the session was last stored; EndsTS when the export schedule ends and the
	// session is deleted.
	SavedTS int64 `json:"saved_ts"`
	EndsTS  int64 `json:"ends_ts"`
}

// SessionEnds is when a session stored at now ends: kept from an earlier one when that one is still
// running, else a year from now (Setup, or a first sign-in without Setup).
func SessionEnds(old *Session, now time.Time, setup bool) int64 {
	if !setup && old != nil && old.EndsTS > now.UnixMilli() {
		return old.EndsTS
	}
	return now.Add(ScheduleLength).UnixMilli()
}

// Ended reports whether the session's schedule is over at now.
func (s *Session) Ended(now time.Time) bool { return s.EndsTS > 0 && s.EndsTS <= now.UnixMilli() }

// SessionClient is an HTTP client carrying a session's cookies, for the Manage page.
func SessionClient(s *Session, transport http.RoundTripper) *http.Client {
	if transport == nil {
		transport = &http.Transport{Proxy: http.ProxyFromEnvironment, ResponseHeaderTimeout: time.Minute, TLSHandshakeTimeout: 30 * time.Second}
	}
	return TakeoutEndpoints.Client(newJar(s.Cookies), transport, 2*time.Minute, ErrSignIn)
}

// partLinkRe finds part download links in a Manage page's HTML.
var partLinkRe = regexp.MustCompile(`https://takeout\.google\.com/[^\s"'<>\\]*download[^\s"'<>\\]*`)

// ErrNoPartLinks is a Manage page that lists no part links in its HTML: the parts are opened in
// the Takeout browser instead.
var ErrNoPartLinks = errors.New("The export's page lists no part links")

// ManageParts fetches an export's Manage page with the stored session and reads its part links,
// by part index. A sign-in page, a re-authentication prompt, 401 or 403 give ErrSignIn: the user
// signs in again in the browser; nothing tries to get around it. That the page's HTML carries the
// links, rather than drawing them with script, is [unverified].
func ManageParts(ctx context.Context, client *http.Client, manage, userAgent string) (map[int]string, error) {
	if _, kind, _, _, ok := TakeoutLink(manage); !ok || kind != "manage" {
		return nil, ErrExpired
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, manage, nil)
	if err != nil {
		return nil, ErrExpired
	}
	if userAgent != "" {
		req.Header.Set("User-Agent", userAgent)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, ErrSignIn
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		return nil, ErrExpired
	case resp.StatusCode != http.StatusOK:
		return nil, errors.New("the export's page answered " + resp.Status)
	}
	// Google's sign-in, its account chooser and its re-authentication ("rapt") all live on
	// accounts.google.com: a redirect there is a sign-in to do in the browser.
	if h := resp.Request.URL.Hostname(); h != "takeout.google.com" {
		return nil, ErrSignIn
	}
	if ct, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); ct != "" && ct != "text/html" {
		return nil, ErrNoPartLinks
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	out := map[int]string{}
	for _, raw := range partLinkRe.FindAllString(string(body), -1) {
		raw = strings.ReplaceAll(html.UnescapeString(raw), `&`, "&")
		link, kind, _, index, ok := TakeoutLink(raw)
		if !ok || kind != "download" {
			continue
		}
		if _, seen := out[index]; !seen {
			out[index] = link
		}
	}
	if len(out) == 0 {
		return nil, ErrNoPartLinks
	}
	return out, nil
}
