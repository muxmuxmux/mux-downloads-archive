package links

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/publicsuffix"
)

// SafeBrowsingEndpoint is the Safe Browsing v5 hashes.search method.
const SafeBrowsingEndpoint = "https://safebrowsing.googleapis.com/v5/hashes:search"

// Threat is one Safe Browsing match.
type Threat struct {
	Type string `json:"type"`
}

// ThreatText is the plain sentence for a threat type.
func ThreatText(t string) string {
	switch t {
	case "SOCIAL_ENGINEERING":
		return "Google Safe Browsing lists this site as dangerous: it tricks people into giving away passwords or money (phishing)."
	case "MALWARE":
		return "Google Safe Browsing lists this site as dangerous: it spreads harmful software."
	case "UNWANTED_SOFTWARE":
		return "Google Safe Browsing lists this site as dangerous: it pushes unwanted software."
	case "POTENTIALLY_HARMFUL_APPLICATION":
		return "Google Safe Browsing lists this site as dangerous: it offers harmful apps."
	}
	return "Google Safe Browsing lists this site as dangerous."
}

// SafeBrowsing checks addresses with Safe Browsing v5 hashes.search (links.md "Safe Browsing"):
// only 4-byte prefixes of SHA-256 hashes leave the device, and answers are cached for as long as
// Google allows.
type SafeBrowsing struct {
	Client   *http.Client
	Endpoint string
	Now      func() time.Time

	mu       sync.Mutex
	prefixes map[string]time.Time // prefix (raw 4 bytes) → answer valid until
	full     map[string]sbFull    // full hash (raw 32 bytes) → threats, valid until
}

type sbFull struct {
	threats []string
	until   time.Time
}

func (s *SafeBrowsing) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Lookup checks one address with the user's key; it returns the threat types it is listed for.
func (s *SafeBrowsing) Lookup(ctx context.Context, key, rawURL string) ([]string, error) {
	if key == "" {
		return nil, errors.New("no Safe Browsing key")
	}
	exprs, err := Expressions(rawURL)
	if err != nil {
		return nil, err
	}
	hashes := make([][32]byte, len(exprs))
	for i, e := range exprs {
		hashes[i] = sha256.Sum256([]byte(e))
	}
	s.mu.Lock()
	if s.prefixes == nil {
		s.prefixes = map[string]time.Time{}
		s.full = map[string]sbFull{}
	}
	now := s.now()
	var ask []string
	seen := map[string]bool{}
	for _, h := range hashes {
		p := string(h[:4])
		if until, ok := s.prefixes[p]; (ok && now.Before(until)) || seen[p] {
			continue
		}
		seen[p] = true
		ask = append(ask, p)
	}
	s.mu.Unlock()

	if len(ask) > 0 {
		if err := s.search(ctx, key, ask); err != nil {
			return nil, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now = s.now()
	var out []string
	have := map[string]bool{}
	for _, h := range hashes {
		if f, ok := s.full[string(h[:])]; ok && now.Before(f.until) {
			for _, t := range f.threats {
				if !have[t] {
					have[t] = true
					out = append(out, t)
				}
			}
		}
	}
	return out, nil
}

type sbResponse struct {
	FullHashes []struct {
		FullHash        string `json:"fullHash"`
		FullHashDetails []struct {
			ThreatType string   `json:"threatType"`
			Attributes []string `json:"attributes"`
		} `json:"fullHashDetails"`
	} `json:"fullHashes"`
	CacheDuration string `json:"cacheDuration"`
}

func (s *SafeBrowsing) search(ctx context.Context, key string, prefixes []string) error {
	q := url.Values{}
	q.Set("key", key)
	q.Set("alt", "json")
	for _, p := range prefixes {
		q.Add("hashPrefixes", base64.StdEncoding.EncodeToString([]byte(p)))
	}
	endpoint := s.Endpoint
	if endpoint == "" {
		endpoint = SafeBrowsingEndpoint
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	client := s.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("safe browsing: HTTP %d", resp.StatusCode)
	}
	var r sbResponse
	if err := json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 1<<20)).Decode(&r); err != nil {
		return err
	}
	ttl := parseDuration(r.CacheDuration)
	s.mu.Lock()
	defer s.mu.Unlock()
	until := s.now().Add(ttl)
	for _, p := range prefixes {
		s.prefixes[p] = until
	}
	for _, fh := range r.FullHashes {
		raw, err := base64.StdEncoding.DecodeString(fh.FullHash)
		if err != nil || len(raw) != 32 {
			continue
		}
		var threats []string
		for _, d := range fh.FullHashDetails {
			skip := false
			for _, a := range d.Attributes {
				// FRAME_ONLY is about sites shown inside frames; CANARY is a test entry.
				if a == "FRAME_ONLY" || a == "CANARY" {
					skip = true
				} else if a != "THREAT_ATTRIBUTE_UNSPECIFIED" {
					skip = true // an attribute this client does not know: disregard the detail
				}
			}
			if !skip && d.ThreatType != "" {
				threats = append(threats, d.ThreatType)
			}
		}
		if len(threats) > 0 {
			s.full[string(raw)] = sbFull{threats: threats, until: until}
		}
	}
	return nil
}

// parseDuration reads a protobuf duration ("300s", "3.5s"); a missing or bad one caches 5 minutes.
func parseDuration(d string) time.Duration {
	f, err := strconv.ParseFloat(strings.TrimSuffix(d, "s"), 64)
	if err != nil || f < 0 {
		return 5 * time.Minute
	}
	return time.Duration(f * float64(time.Second))
}

// Canonicalize is an address in Safe Browsing's canonical form: host and path, without the scheme,
// user name, port and fragment ("URLs and Hashing", Canonicalization).
func Canonicalize(rawURL string) (host, path, query string, err error) {
	s := clean(rawURL)
	if i := strings.IndexByte(s, '#'); i >= 0 {
		s = s[:i]
	}
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", "", "", err
	}
	host = fullyUnescape(u.Hostname())
	host = strings.ToLower(strings.Trim(host, "."))
	for strings.Contains(host, "..") {
		host = strings.ReplaceAll(host, "..", ".")
	}
	if ip := parseIPv4Loose(host); ip != "" {
		host = ip
	} else if a := hostASCII(host); a != "" {
		host = a
	}
	if host == "" {
		return "", "", "", errors.New("no host")
	}
	p := fullyUnescape(u.EscapedPath())
	if p == "" {
		p = "/"
	}
	p = cleanPath(p)
	query = ""
	if u.RawQuery != "" || u.ForceQuery {
		query = "?" + fullyUnescape(u.RawQuery)
	}
	return escapeSB(host), escapeSB(p), escapeSB(query), nil
}

func fullyUnescape(s string) string {
	for i := 0; i < 16; i++ {
		d, err := url.PathUnescape(s)
		if err != nil || d == s {
			return s
		}
		s = d
	}
	return s
}

// cleanPath resolves "/./" and "/../" and collapses runs of slashes, keeping a trailing slash.
func cleanPath(p string) string {
	trailing := strings.HasSuffix(p, "/")
	var out []string
	for _, seg := range strings.Split(p, "/") {
		switch seg {
		case "", ".":
		case "..":
			if len(out) > 0 {
				out = out[:len(out)-1]
			}
		default:
			out = append(out, seg)
		}
	}
	r := "/" + strings.Join(out, "/")
	if trailing && r != "/" {
		r += "/"
	}
	return r
}

func escapeSB(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= 32 || c >= 127 || c == '#' || c == '%' {
			fmt.Fprintf(&b, "%%%02X", c)
		} else {
			b.WriteByte(c)
		}
	}
	return b.String()
}

// parseIPv4Loose reads an IPv4 address in the forms browsers accept (dotted, octal, hex, fewer
// than four parts) and writes it as four decimal parts; "" when it is not one.
func parseIPv4Loose(h string) string {
	if ip := net.ParseIP(h); ip != nil {
		if v4 := ip.To4(); v4 != nil {
			return v4.String()
		}
		return ""
	}
	parts := strings.Split(h, ".")
	if len(parts) == 0 || len(parts) > 4 {
		return ""
	}
	nums := make([]uint64, len(parts))
	for i, p := range parts {
		if !numLabel.MatchString(p) {
			return ""
		}
		n, err := strconv.ParseUint(p, 0, 64)
		if err != nil {
			return ""
		}
		nums[i] = n
	}
	var v uint64
	for i := 0; i < len(nums)-1; i++ {
		if nums[i] > 255 {
			return ""
		}
		v = v<<8 | nums[i]
	}
	rest := 4 - (len(nums) - 1)
	last := nums[len(nums)-1]
	if last >= 1<<(8*uint(rest)) {
		return ""
	}
	v = v<<(8*uint(rest)) | last
	return fmt.Sprintf("%d.%d.%d.%d", v>>24&255, v>>16&255, v>>8&255, v&255)
}

// Expressions are the host-suffix path-prefix expressions of an address, at most 30: up to five
// hosts (the exact host and up to four suffixes from the registrable domain up) by up to six paths
// (with and without the query, then up to four prefixes from the root).
func Expressions(rawURL string) ([]string, error) {
	host, path, query, err := Canonicalize(rawURL)
	if err != nil {
		return nil, err
	}
	hosts := []string{host}
	if parseIPv4Loose(host) == "" && !strings.HasPrefix(host, "[") {
		if etld1, err := publicsuffix.EffectiveTLDPlusOne(host); err == nil && etld1 != host {
			labels := strings.Split(strings.TrimSuffix(host, "."+etld1), ".")
			suffixes := []string{etld1}
			for i := len(labels) - 1; i >= 1 && len(suffixes) < 4; i-- {
				suffixes = append(suffixes, strings.Join(labels[i:], ".")+"."+etld1)
			}
			hosts = append(hosts, suffixes...)
		}
	}
	var paths []string
	if query != "" {
		paths = append(paths, path+query)
	}
	paths = append(paths, path)
	segs := strings.Split(strings.Trim(path, "/"), "/")
	prefix := "/"
	prefixes := []string{"/"}
	for i := 0; i < len(segs)-1 && len(prefixes) < 4; i++ {
		prefix += segs[i] + "/"
		prefixes = append(prefixes, prefix)
	}
	for _, p := range prefixes {
		if p != path {
			paths = append(paths, p)
		}
	}
	seen := map[string]bool{}
	var out []string
	for _, h := range hosts {
		for _, p := range paths {
			e := h + p
			if !seen[e] {
				seen[e] = true
				out = append(out, e)
			}
		}
	}
	return out, nil
}
