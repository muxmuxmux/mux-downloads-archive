package logos

import (
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// Lookups (sender-logos.md "BIMI", "Website icons", "Lookups and caching").

// Resolver looks up TXT records. The default is the system resolver (dns_android.go, dns_other.go).
type Resolver interface {
	LookupTXT(ctx context.Context, name string) ([]string, error)
}

// Result is one domain's lookup: a PNG when Status is "ok".
type Result struct {
	Status   string // "ok", "none" or "invalid"
	PNG      []byte
	Verified bool
	Detail   string
	// Unavailable is an inconclusive website-icon lookup due to blocked or failed transport.
	Unavailable bool
}

const (
	statusOK      = "ok"
	statusNone    = "none"
	statusInvalid = "invalid"
)

// Fetch limits.
const (
	maxEvidenceBytes = 64 << 10
	maxPageBytes     = 256 << 10
	maxIconBytes     = 512 << 10
	bimiTimeout      = 10 * time.Second
	iconTimeout      = 5 * time.Second
	maxRedirects     = 3
)

// Fetcher looks logos up. Zero fields take the defaults: the system resolver, a plain HTTPS client,
// the bundled roots and the clock.
type Fetcher struct {
	DNS   Resolver
	HTTP  *http.Client
	Roots *x509.CertPool
	Now   func() time.Time
	// SiteURL is a domain's home page URL; "https://<domain>/" by default (tests point it elsewhere).
	SiteURL func(domain string) string
}

func (f *Fetcher) dns() Resolver {
	if f.DNS != nil {
		return f.DNS
	}
	return SystemResolver()
}

func (f *Fetcher) now() time.Time {
	if f.Now != nil {
		return f.Now()
	}
	return time.Now()
}

func (f *Fetcher) roots() *x509.CertPool {
	if f.Roots != nil {
		return f.Roots
	}
	return Roots()
}

// client returns an HTTP client that sends no cookies and follows at most maxRedirects redirects,
// each to https. A redirect may go to another host: the domain's own server chose it, as a home
// page that moved to the brand's main domain or an icon served from the site's CDN.
func (f *Fetcher) client(timeout time.Duration) *http.Client {
	base := f.HTTP
	if base == nil {
		base = &http.Client{}
	}
	c := *base
	c.Timeout = timeout
	c.Jar = nil
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return errors.New("too many redirects")
		}
		if req.URL.Scheme != "https" {
			return errors.New("redirect away from https")
		}
		return nil
	}
	return &c
}

// get fetches an https URL's body, up to limit bytes; a longer body is an error.
func get(ctx context.Context, c *http.Client, u string, limit int64) ([]byte, string, error) {
	b, ctype, _, err := fetch(ctx, c, u, limit, false)
	return b, ctype, err
}

type fetchStatusError int

func (e fetchStatusError) Error() string { return fmt.Sprintf("HTTP %d", int(e)) }

func unavailableIconResponse(err error) bool {
	var status fetchStatusError
	if errors.As(err, &status) {
		return status == http.StatusUnauthorized || status == http.StatusForbidden ||
			status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || status >= 500
	}
	var transport *url.Error
	return errors.As(err, &transport)
}

// fetch is get that also returns the final response URL after redirects. With truncate, a
// longer body is cut at limit instead (a home page, whose head comes first).
func fetch(ctx context.Context, c *http.Client, u string, limit int64, truncate bool) ([]byte, string, *url.URL, error) {
	pu, err := url.Parse(u)
	if err != nil || pu.Scheme != "https" {
		return nil, "", nil, fmt.Errorf("not an https URL")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, "", nil, err
	}
	// A neutral client name and no cookies: the request says nothing about the user.
	req.Header.Set("User-Agent", "most-logos/1")
	resp, err := c.Do(req)
	if err != nil {
		return nil, "", nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", resp.Request.URL, fetchStatusError(resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, "", nil, err
	}
	if int64(len(b)) > limit {
		if !truncate {
			return nil, "", nil, fmt.Errorf("larger than %d bytes", limit)
		}
		b = b[:limit]
	}
	return b, resp.Header.Get("Content-Type"), resp.Request.URL, nil
}

// BIMI looks up an organisational domain's BIMI logo: its record, its enforced DMARC policy, the
// SVG and the mark certificate, all of which must pass (sender-logos.md "BIMI").
func (f *Fetcher) BIMI(ctx context.Context, domain string) Result {
	ctx, cancel := context.WithTimeout(ctx, 3*bimiTimeout)
	defer cancel()
	txts, err := f.dns().LookupTXT(ctx, "default._bimi."+domain)
	if err != nil {
		if IsNotFound(err) {
			return Result{Status: statusNone, Detail: "no BIMI record"}
		}
		return Result{Status: statusInvalid, Detail: "DNS: " + err.Error()}
	}
	rec, err := ParseBIMI(txts)
	if errors.Is(err, ErrNoRecord) {
		return Result{Status: statusNone, Detail: err.Error()}
	} else if err != nil {
		return Result{Status: statusInvalid, Detail: err.Error()}
	}
	dtxt, err := f.dns().LookupTXT(ctx, "_dmarc."+domain)
	if err != nil && !IsNotFound(err) {
		return Result{Status: statusInvalid, Detail: "DNS: " + err.Error()}
	}
	if !ParseDMARC(dtxt).Enforced() {
		return Result{Status: statusInvalid, Detail: "DMARC policy is not at enforcement"}
	}
	c := f.client(bimiTimeout)
	svg, _, err := get(ctx, c, rec.Logo, MaxSVGBytes)
	if err != nil {
		return Result{Status: statusInvalid, Detail: "logo: " + err.Error()}
	}
	pemData, _, err := get(ctx, c, rec.Evidence, maxEvidenceBytes)
	if err != nil {
		return Result{Status: statusInvalid, Detail: "certificate: " + err.Error()}
	}
	ev, err := ValidateEvidence(pemData, svg, domain, f.roots(), f.now())
	if err != nil {
		return Result{Status: statusInvalid, Detail: err.Error()}
	}
	pngData, err := RasterizeSVG(svg)
	if err != nil {
		return Result{Status: statusInvalid, Detail: err.Error()}
	}
	return Result{Status: statusOK, PNG: pngData, Verified: ev.Verified, Detail: ev.MarkType}
}

// maxIconTries bounds the icons fetched for one domain.
const maxIconTries = 6

func (f *Fetcher) siteURL(host string) string {
	if f.SiteURL != nil {
		return f.SiteURL(host)
	}
	return "https://" + host + "/"
}

// Favicon fetches an organisational domain's website icon (sender-logos.md "Website icons"). It
// reads the home page at https://<domain>/, or at https://www.<domain>/ when that gives no icon
// links, and tries the linked icons and /apple-touch-icon.png and /favicon.ico, largest declared
// first. It keeps the largest square icon of at least MinIconSide pixels, preferring an
// apple-touch-icon, then an SVG or PNG, at equal size; with none, the largest icon it could decode.
// An og:image counts only when it is square.
func (f *Fetcher) Favicon(ctx context.Context, domain string) Result {
	first, err := url.Parse(f.siteURL(domain))
	if err != nil {
		return Result{Status: statusInvalid, Detail: err.Error()}
	}
	var cands []IconCandidate
	unavailable := false
	// Keep the reached site's conventional paths even if that home page was blocked.
	roots := []*url.URL{first}
	for i, site := range []string{first.String(), f.siteURL("www." + domain)} {
		if i > 0 && (len(cands) > 0 || site == first.String()) {
			break
		}
		base, err := url.Parse(site)
		if err != nil {
			continue
		}
		page, ctype, final, err := fetch(ctx, f.client(iconTimeout), base.String(), maxPageBytes, true)
		unavailable = unavailable || unavailableIconResponse(err)
		if final != nil {
			roots = append([]*url.URL{final}, roots...)
		}
		if err == nil && (ctype == "" || strings.Contains(strings.ToLower(ctype), "html")) {
			cands = IconCandidates(page, final)
		}
	}

	type found struct {
		DecodedIcon
		url  string
		rank int
	}
	var sharp, fallback *found
	for _, cand := range boundedIconCandidates(cands, roots) {
		// An icon may come from, or redirect to, another https host: the site's CDN.
		data, _, err := get(ctx, f.client(iconTimeout), cand.URL, maxIconBytes)
		if err != nil {
			unavailable = unavailable || unavailableIconResponse(err)
			continue
		}
		d, err := DecodeAnyIcon(data)
		if err != nil || (cand.Kind == IconOG && !d.Square()) {
			continue
		}
		rank := iconRank(cand.Kind, d.SVG)
		if cand.Kind != IconMask && !d.SVG && !bytes.HasPrefix(data, []byte("\x89PNG")) {
			rank += 5 // a JPEG, GIF or ICO after an SVG or PNG of the same size
		}
		got := &found{d, cand.URL, rank}
		if d.Square() && d.Side() >= MinIconSide {
			if sharp == nil || d.Side() > sharp.Side() || (d.Side() == sharp.Side() && rank < sharp.rank) {
				sharp = got
			}
			if sharp.Side() >= LogoPixels && sharp.rank == 0 {
				break // nothing can be sharper or preferred
			}
		} else if fallback == nil || d.Side() > fallback.Side() {
			fallback = got
		}
	}
	if sharp != nil {
		return Result{Status: statusOK, PNG: sharp.PNG, Detail: sharp.url}
	}
	if fallback != nil {
		return Result{Status: statusOK, PNG: fallback.PNG, Detail: fallback.url}
	}
	if unavailable {
		return Result{Status: statusInvalid, Detail: "website icon lookup unavailable", Unavailable: true}
	}
	return Result{Status: statusNone, Detail: ErrNoIcon.Error()}
}

func boundedIconCandidates(linked []IconCandidate, roots []*url.URL) []IconCandidate {
	defaultPaths := func(root *url.URL) []IconCandidate {
		return []IconCandidate{
			{URL: root.ResolveReference(&url.URL{Path: "/apple-touch-icon.png"}).String(), Kind: IconApple, Size: 180},
			{URL: root.ResolveReference(&url.URL{Path: "/favicon.ico"}).String(), Kind: IconLink},
		}
	}
	selected := make([]IconCandidate, 0, maxIconTries)
	seen := make(map[string]bool, maxIconTries)
	add := func(candidates []IconCandidate) {
		for _, candidate := range candidates {
			if len(selected) == maxIconTries {
				break
			}
			if !seen[candidate.URL] {
				selected = append(selected, candidate)
				seen[candidate.URL] = true
			}
		}
	}
	// Reserve the two conventional paths on the reached site before considering declared art.
	add(defaultPaths(roots[0]))
	add(linked)
	for _, root := range roots[1:] {
		add(defaultPaths(root))
	}
	sort.SliceStable(selected, func(i, j int) bool {
		a, b := selected[i], selected[j]
		if a.Size != b.Size {
			return a.Size > b.Size
		}
		return iconRank(a.Kind, a.SVG) < iconRank(b.Kind, b.SVG)
	})
	return selected
}
