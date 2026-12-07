// Package calendarfeed reads explicitly subscribed public-host iCalendar feeds.
package calendarfeed

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"most/core/netguard"
)

const MaxBytes = 5 << 20

var errLink = errors.New("use an HTTPS or webcal link to a public calendar host")

func Normalize(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(strings.ToLower(raw), "webcal://") {
		raw = "https://" + raw[len("webcal://"):]
	}
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 8192 || !validURL(u) {
		return nil, errLink
	}
	return u, nil
}

func validURL(u *url.URL) bool {
	if u.Scheme != "https" || u.User != nil || u.Fragment != "" || (u.Port() != "" && u.Port() != "443") {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if ip, err := netip.ParseAddr(host); err == nil {
		return publicIP(ip)
	}
	return strings.Contains(host, ".") && !strings.Contains(host, "%") &&
		!strings.HasSuffix(host, ".localhost") && !strings.HasSuffix(host, ".local") && !strings.HasSuffix(host, ".internal")
}

func publicIP(ip netip.Addr) bool { return netguard.PublicIP(ip) }

func redirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 4 || !validURL(req.URL) || !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
		return errors.New("the calendar host redirected outside the supported origin")
	}
	req.Header.Del("Referer")
	return nil
}

func Fetch(ctx context.Context, u *url.URL) ([]byte, error) {
	transport := &http.Transport{DialContext: netguard.DialPublic, TLSHandshakeTimeout: 5 * time.Second,
		MaxResponseHeaderBytes: 64 << 10, DisableKeepAlives: true}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 15 * time.Second, CheckRedirect: redirect}
	return fetch(ctx, client, u)
}

func fetch(ctx context.Context, client *http.Client, u *url.URL) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, errLink
	}
	req.Header.Set("Accept", "text/calendar")
	resp, err := client.Do(req)
	if err != nil {
		// net/http errors contain the full URL, including private link tokens.
		return nil, errors.New("the calendar could not be downloaded")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("the calendar host did not return a feed")
	}
	if resp.ContentLength > MaxBytes {
		return nil, errors.New("the calendar feed is too large")
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxBytes+1))
	if err != nil || len(raw) > MaxBytes {
		return nil, errors.New("the calendar response is incomplete or too large")
	}
	return raw, nil
}
