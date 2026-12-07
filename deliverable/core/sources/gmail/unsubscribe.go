package gmail

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"most/core/people"
)

// Unsubscribing from list mail (email.md "Unsubscribe"): List-Unsubscribe (RFC 2369) and
// List-Unsubscribe-Post (RFC 8058). The URIs carry tokens that identify the user: nothing here
// logs them, and errors never contain them.

// Unsubscribe methods, in order of preference (email.md "The ways, in order").
const (
	UnsubOneClick = "one_click"
	UnsubMailto   = "mailto"
	UnsubBrowser  = "browser"
)

// Unsubscribe is what one email's headers offer.
type Unsubscribe struct {
	// HTTPS is the first https: URI, or "".
	HTTPS string
	// Mailto is the first mailto: URI with an address, or "".
	Mailto string
	// OneClick is set when List-Unsubscribe-Post asks for a one-click POST to HTTPS.
	OneClick bool
}

// Method is the preferred way to unsubscribe, or "" when the email offers none.
func (u Unsubscribe) Method() string {
	switch {
	case u.HTTPS != "" && u.OneClick:
		return UnsubOneClick
	case u.Mailto != "":
		return UnsubMailto
	case u.HTTPS != "":
		return UnsubBrowser
	}
	return ""
}

// ParseListUnsubscribe reads the two header values. Only bracketed https: and mailto: URIs count;
// http: and other schemes, text outside brackets and an unclosed bracket are ignored.
func ParseListUnsubscribe(list, post string) Unsubscribe {
	var u Unsubscribe
	rest := list
	for {
		open := strings.IndexByte(rest, '<')
		if open < 0 {
			break
		}
		end := strings.IndexByte(rest[open+1:], '>')
		if end < 0 {
			break
		}
		uri := strings.Join(strings.Fields(rest[open+1:open+1+end]), "") // folding may split a long URI
		rest = rest[open+1+end+1:]
		pu, err := url.Parse(uri)
		if err != nil {
			continue
		}
		switch strings.ToLower(pu.Scheme) {
		case "https":
			if u.HTTPS == "" && pu.Host != "" && pu.User == nil {
				u.HTTPS = uri
			}
		case "mailto":
			if u.Mailto == "" {
				if _, ok := ParseMailto(uri); ok {
					u.Mailto = uri
				}
			}
		}
	}
	for _, p := range strings.Split(post, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(p), "=")
		if ok && strings.EqualFold(strings.TrimSpace(k), "List-Unsubscribe") && strings.EqualFold(strings.TrimSpace(v), "One-Click") {
			u.OneClick = true
		}
	}
	if u.HTTPS == "" {
		u.OneClick = false
	}
	return u
}

// UnsubscribeOf reads a raw message's unsubscribe headers (the first of each).
func UnsubscribeOf(raw []byte) Unsubscribe {
	list, post := "", ""
	haveList, havePost := false, false
	for _, f := range headerFields(raw) {
		switch {
		case !haveList && strings.EqualFold(f.name, "List-Unsubscribe"):
			list, haveList = f.value, true
		case !havePost && strings.EqualFold(f.name, "List-Unsubscribe-Post"):
			post, havePost = f.value, true
		}
	}
	if !haveList {
		return Unsubscribe{}
	}
	return ParseListUnsubscribe(list, post)
}

// MailtoMessage is the email a mailto: URI asks for.
type MailtoMessage struct {
	To, Subject, Body string
}

// ParseMailto reads a mailto: URI (RFC 6068): its one address, and its subject and body, each
// "unsubscribe" when absent.
func ParseMailto(uri string) (MailtoMessage, bool) {
	pu, err := url.Parse(uri)
	if err != nil || !strings.EqualFold(pu.Scheme, "mailto") {
		return MailtoMessage{}, false
	}
	to := pu.Opaque
	if to == "" {
		to = pu.Path
	}
	if dec, err := url.PathUnescape(to); err == nil {
		to = dec
	}
	q := pu.Query()
	if to == "" {
		to = q.Get("to")
	}
	if strings.Contains(to, ",") {
		to, _, _ = strings.Cut(to, ",")
	}
	to = strings.TrimSpace(to)
	if people.NormalizeEmail(to) == "" || !strings.Contains(to, "@") {
		return MailtoMessage{}, false
	}
	m := MailtoMessage{To: to, Subject: strings.TrimSpace(q.Get("subject")), Body: strings.TrimSpace(q.Get("body"))}
	if m.Subject == "" {
		m.Subject = "unsubscribe"
	}
	if m.Body == "" {
		m.Body = "unsubscribe"
	}
	return m, true
}

// UnsubscribeUserAgent is the neutral User-Agent of the one-click request.
const UnsubscribeUserAgent = "Mozilla/5.0 (compatible)"

// UnsubscribeTimeout bounds the one-click request.
const UnsubscribeTimeout = 15 * time.Second

// NewUnsubscribeClient is the HTTP client of one-click requests: no cookie jar, a timeout, and at
// most 3 redirects that keep the POST, each to https.
func NewUnsubscribeClient() *http.Client {
	return &http.Client{
		Timeout: UnsubscribeTimeout,
		Jar:     nil,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > 3 {
				return errors.New("too many redirects")
			}
			if req.URL.Scheme != "https" {
				return errors.New("redirected to an address that is not https")
			}
			// Only a redirect that keeps the POST (307, 308) is followed: a 301, 302 or 303 would
			// turn it into a GET, which may confirm the address instead.
			if req.Method != http.MethodPost {
				return errors.New("redirected to a page instead of unsubscribing")
			}
			// No credentials or cookies travel with a redirect either.
			req.Header.Del("Cookie")
			req.Header.Del("Authorization")
			return nil
		},
	}
}

// OneClickUnsubscribe sends the RFC 8058 POST to an https URI. The error never contains the URI.
func OneClickUnsubscribe(ctx context.Context, client *http.Client, uri string) error {
	pu, err := url.Parse(uri)
	if err != nil || pu.Scheme != "https" || pu.Host == "" {
		return errors.New("the unsubscribe address is not https")
	}
	if client == nil {
		client = NewUnsubscribeClient()
	}
	ctx, cancel := context.WithTimeout(ctx, UnsubscribeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, uri, strings.NewReader("List-Unsubscribe=One-Click"))
	if err != nil {
		return errors.New("the unsubscribe address is not valid")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", UnsubscribeUserAgent)
	resp, err := client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // drops the URI
		}
		return fmt.Errorf("%s did not answer: %v", pu.Hostname(), redactErr(err))
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("%s answered %d", pu.Hostname(), resp.StatusCode)
	}
	return nil
}

// redactErr keeps an error's message without anything that looks like a URI's path or query.
func redactErr(err error) string {
	s := err.Error()
	for _, scheme := range []string{"https://", "http://"} {
		for {
			i := strings.Index(s, scheme)
			if i < 0 {
				break
			}
			j := i + len(scheme)
			for j < len(s) && s[j] != ' ' && s[j] != '"' {
				j++
			}
			s = s[:i] + "<address>" + s[j:]
		}
	}
	return s
}
