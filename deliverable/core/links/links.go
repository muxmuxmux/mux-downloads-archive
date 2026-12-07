// Package links checks a link before it is opened (links.md): what its text claims, where it really
// goes, redirect wrappers unwrapped on the device, and the reasons it may be a trick. Nothing here
// makes a request; the optional Safe Browsing check is in safebrowsing.go.
package links

import (
	"fmt"
	"net"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"golang.org/x/net/idna"
	"golang.org/x/net/publicsuffix"

	"most/core/logos"
)

// Kinds of link.
const (
	KindWeb     = "web"     // http and https
	KindMail    = "mail"    // mailto:
	KindPhone   = "phone"   // tel:, sms:, smsto:
	KindMap     = "map"     // geo:
	KindApp     = "app"     // any other scheme: an app's own
	KindBlocked = "blocked" // never opened
)

// Reason is one plain-language reason a link may not be safe.
type Reason struct {
	Code string `json:"code"`
	Text string `json:"text"`
	// Danger marks a known trick; the others are unusual but may be fine.
	Danger bool `json:"danger"`
}

// Verdict is what the check found about one link.
type Verdict struct {
	URL    string `json:"url"`
	Scheme string `json:"scheme"`
	Kind   string `json:"kind"`
	// Host is the ASCII (punycode) host, DisplayHost its readable Unicode form.
	Host        string `json:"host,omitempty"`
	DisplayHost string `json:"display_host,omitempty"`
	// Domain is the host's registrable domain (ASCII), DisplayDomain its readable form.
	Domain        string `json:"domain,omitempty"`
	DisplayDomain string `json:"display_domain,omitempty"`
	// TextDomain is the domain the link's text claims, in readable form ("" when it claims none).
	TextDomain string `json:"text_domain,omitempty"`
	// Final is the target of a redirect wrapper, unwrapped from the address; "" when none.
	Final              string   `json:"final,omitempty"`
	FinalHost          string   `json:"final_host,omitempty"`
	FinalDisplayHost   string   `json:"final_display_host,omitempty"`
	FinalDomain        string   `json:"final_domain,omitempty"`
	FinalDisplayDomain string   `json:"final_display_domain,omitempty"`
	Blocked            bool     `json:"blocked"`
	Reasons            []Reason `json:"reasons"`
}

// Suspicious reports whether the warning sheet shows before opening.
func (v Verdict) Suspicious() bool { return v.Blocked || len(v.Reasons) > 0 }

// Options is the context of a link.
type Options struct {
	// SenderFailed is set for a link in an email that failed DMARC; SenderDomain is its From domain.
	SenderFailed bool
	SenderDomain string
}

var blockedSchemes = map[string]bool{
	"javascript": true, "vbscript": true, "data": true, "file": true, "content": true, "blob": true,
	"intent": true, "about": true, "chrome": true, "view-source": true, "jar": true,
}

var safeSchemes = map[string]string{
	"mailto": KindMail, "tel": KindPhone, "sms": KindPhone, "smsto": KindPhone, "geo": KindMap,
}

// clean removes what browsers ignore in an address (tabs and line breaks anywhere, controls and
// spaces at the ends), so "java\nscript:" is read as the browser reads it.
func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' || r == '\r' {
			return -1
		}
		return r
	}, s)
	return strings.TrimFunc(s, func(r rune) bool { return r <= ' ' || unicode.IsSpace(r) })
}

var schemeRe = regexp.MustCompile(`^([a-zA-Z][a-zA-Z0-9+.\-]*):`)

// Check looks at a link's address and the text it is shown with.
func Check(href, text string, opt Options) Verdict {
	raw := clean(href)
	v := Verdict{URL: raw, Reasons: []Reason{}}
	if strings.HasPrefix(strings.ToLower(raw), "www.") {
		raw = "https://" + raw
		v.URL = raw
	}
	m := schemeRe.FindStringSubmatch(raw)
	if m == nil {
		v.Kind, v.Blocked = KindBlocked, true
		v.add("no_address", "This link has no full address, so it can't be opened.", true)
		return v
	}
	v.Scheme = strings.ToLower(m[1])
	switch {
	case blockedSchemes[v.Scheme]:
		v.Kind, v.Blocked = KindBlocked, true
		v.add("blocked_scheme", "This link runs code or opens a file instead of a website, so it is blocked.", true)
		return v
	case safeSchemes[v.Scheme] != "":
		v.Kind = safeSchemes[v.Scheme]
		v.senderCheck(opt)
		return v
	case v.Scheme != "http" && v.Scheme != "https":
		v.Kind = KindApp
		v.add("app_scheme", fmt.Sprintf("This link opens another app (%s:), not a website.", v.Scheme), false)
		v.senderCheck(opt)
		return v
	}
	v.Kind = KindWeb
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		v.Kind, v.Blocked = KindBlocked, true
		v.add("unreadable", "This link's address can't be read, so it can't be opened safely.", true)
		return v
	}
	h := describeHost(u)
	v.Host, v.DisplayHost, v.Domain, v.DisplayDomain = h.ascii, h.display, h.domain, h.displayDomain
	v.hostReasons(u, h)

	// Redirect wrappers: unwrap on the device and check the target too.
	chain := unwrapChain(u)
	var final *url.URL
	var fh hostInfo
	if len(chain) > 0 {
		final = chain[len(chain)-1]
		fh = describeHost(final)
		v.Final = final.String()
		v.FinalHost, v.FinalDisplayHost, v.FinalDomain, v.FinalDisplayDomain = fh.ascii, fh.display, fh.domain, fh.displayDomain
		v.hostReasons(final, fh)
	}

	// The text: does it claim another site?
	if th := textHost(text); th != "" {
		td := siteOf(th)
		v.TextDomain = displayOf(td)
		matches := td == h.site()
		for _, w := range chain {
			if siteOf(hostASCII(w.Hostname())) == td {
				matches = true
			}
		}
		if !matches {
			targetDisplay := h.displaySite()
			if final != nil {
				targetDisplay = fh.displaySite()
			}
			if skeleton(displayOf(td)) == skeleton(targetDisplay) {
				v.add("lookalike_text", fmt.Sprintf("The link only looks like %s: it opens %s, which uses lookalike letters.", v.TextDomain, targetDisplay), true)
			} else {
				v.add("text_mismatch", fmt.Sprintf("The link text says %s, but the link opens %s.", v.TextDomain, targetDisplay), true)
			}
		}
	}
	v.senderCheck(opt)
	return v
}

func (v *Verdict) add(code, text string, danger bool) {
	for _, r := range v.Reasons {
		if r.Code == code && r.Text == text {
			return
		}
	}
	v.Reasons = append(v.Reasons, Reason{Code: code, Text: text, Danger: danger})
}

// senderCheck adds the failed-sender reason and makes every other reason dangerous.
func (v *Verdict) senderCheck(opt Options) {
	if !opt.SenderFailed {
		sortReasons(v.Reasons)
		return
	}
	d := opt.SenderDomain
	if d == "" {
		d = "its sender"
	}
	for i := range v.Reasons {
		v.Reasons[i].Danger = true
	}
	v.add("sender_failed", fmt.Sprintf("This email failed the check that it really comes from %s. It may be fake.", d), true)
	sortReasons(v.Reasons)
}

// sortReasons puts dangerous reasons first, keeping their order otherwise.
func sortReasons(rs []Reason) {
	sort.SliceStable(rs, func(i, j int) bool { return rs[i].Danger && !rs[j].Danger })
}

type hostInfo struct {
	ascii, display, domain, displayDomain string
	ip                                    bool
}

// site is the registrable domain, or the whole host when it has none (an IP address, localhost).
func (h hostInfo) site() string {
	if h.domain != "" {
		return h.domain
	}
	return h.ascii
}

func (h hostInfo) displaySite() string {
	if h.displayDomain != "" {
		return h.displayDomain
	}
	return h.display
}

func describeHost(u *url.URL) hostInfo {
	h := hostInfo{ascii: hostASCII(u.Hostname())}
	h.display = displayOf(h.ascii)
	h.ip = isIPHost(h.ascii)
	if !h.ip {
		h.domain = logos.OrgDomain(h.ascii)
		h.displayDomain = displayOf(h.domain)
	}
	return h
}

// hostASCII is a host lowercased, its trailing dot trimmed and international letters in punycode.
func hostASCII(host string) string {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if a, err := idna.Lookup.ToASCII(host); err == nil && a != "" {
		return a
	}
	if a, err := idna.Punycode.ToASCII(host); err == nil && a != "" {
		return a
	}
	return host
}

// displayOf is the readable Unicode form of an ASCII host.
func displayOf(ascii string) string {
	if !strings.Contains(ascii, "xn--") {
		return ascii
	}
	if d, err := idna.Display.ToUnicode(ascii); err == nil {
		return d
	}
	if d, err := idna.Punycode.ToUnicode(ascii); err == nil {
		return d
	}
	return ascii
}

// siteOf is a host's registrable domain, or the host itself when it has none.
func siteOf(ascii string) string {
	if isIPHost(ascii) {
		return ascii
	}
	if d := logos.OrgDomain(ascii); d != "" {
		return d
	}
	return ascii
}

var numLabel = regexp.MustCompile(`^(0x[0-9a-f]*|[0-9]+)$`)

// isIPHost reports whether a host is an IP address in any form a browser accepts: IPv6, dotted
// IPv4, or IPv4 as one to four decimal, octal or hex numbers.
func isIPHost(h string) bool {
	h = strings.Trim(h, "[]")
	if h == "" {
		return false
	}
	if net.ParseIP(h) != nil {
		return true
	}
	labels := strings.Split(strings.TrimSuffix(h, "."), ".")
	if len(labels) > 4 {
		return false
	}
	for _, l := range labels {
		if !numLabel.MatchString(l) {
			return false
		}
	}
	return true
}

// hostReasons adds the reasons that come from an address alone.
func (v *Verdict) hostReasons(u *url.URL, h hostInfo) {
	if u.User != nil {
		v.add("userinfo", fmt.Sprintf("The address starts with %q before an @ sign, which hides where it really goes: %s.", u.User.Username(), h.displaySite()), true)
	}
	if h.ip {
		v.add("ip_host", fmt.Sprintf("The link goes to a bare number (%s) instead of a website name.", h.ascii), false)
	}
	if p := u.Port(); p != "" && p != "80" && p != "443" {
		v.add("port", fmt.Sprintf("The link uses an unusual port (%s) on %s.", p, h.displaySite()), false)
	}
	if strings.Contains(h.ascii, "xn--") {
		switch {
		case mixedScript(h.display) != "":
			v.add("mixed_script", fmt.Sprintf("The address %s mixes %s letters, a common trick to imitate another site.", h.display, mixedScript(h.display)), true)
		case h.displayDomain != "" && isASCII(skeleton(h.displayDomain)) && !isASCII(h.displayDomain):
			v.add("lookalike", fmt.Sprintf("The address %s looks like %s but uses lookalike letters.", h.displayDomain, skeleton(h.displayDomain)), true)
		default:
			v.add("idn", fmt.Sprintf("The address uses international letters: shown as %s, written %s.", h.display, h.ascii), false)
		}
	}
}

func isASCII(s string) bool {
	for _, r := range s {
		if r > unicode.MaxASCII {
			return false
		}
	}
	return true
}

var textTrim = "<>\"'()[]{}«»“”‘’"

// textHost is the ASCII host a link's visible text claims, or "" when the text is not an address
// or a domain.
func textHost(text string) string {
	t := strings.TrimSpace(text)
	t = strings.Trim(t, textTrim)
	t = strings.TrimRight(t, ".,;:!?")
	t = strings.Trim(t, textTrim)
	if t == "" || strings.IndexFunc(t, unicode.IsSpace) >= 0 {
		return ""
	}
	hasScheme := false
	if m := schemeRe.FindStringSubmatch(t); m != nil && strings.HasPrefix(t[len(m[0]):], "//") {
		s := strings.ToLower(m[1])
		if s != "http" && s != "https" && s != "ftp" {
			return ""
		}
		hasScheme = true
	}
	if !hasScheme {
		if strings.Contains(t, "@") || strings.Contains(t, ":") && !strings.Contains(t, "/") {
			return "" // an email address, or "word:word"
		}
		t = "http://" + t
	}
	u, err := url.Parse(t)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	host := hostASCII(u.Hostname())
	if isIPHost(host) {
		return host
	}
	if !strings.Contains(host, ".") {
		return ""
	}
	tld := host[strings.LastIndexByte(host, '.')+1:]
	if !hasScheme {
		// A bare "file.txt" or "v2.1" is not a domain: the last label must be a real top-level domain.
		if _, icann := publicsuffix.PublicSuffix(tld); !icann {
			return ""
		}
	}
	return host
}

// mixedScript names the scripts of a label that mixes them ("Latin and Cyrillic"), or "".
func mixedScript(host string) string {
	for _, label := range strings.Split(host, ".") {
		set := map[string]bool{}
		cjk := false
		for _, r := range label {
			if !unicode.IsLetter(r) {
				continue
			}
			switch {
			case unicode.Is(unicode.Han, r), unicode.Is(unicode.Hiragana, r), unicode.Is(unicode.Katakana, r), unicode.Is(unicode.Hangul, r):
				cjk = true
			default:
				if s := scriptOf(r); s != "" {
					set[s] = true
				}
			}
		}
		names := make([]string, 0, len(set))
		for s := range set {
			names = append(names, s)
		}
		sort.Strings(names)
		if len(names) > 1 {
			return strings.Join(names, " and ")
		}
		if len(names) == 1 && cjk && names[0] != "Latin" {
			return names[0] + " and Chinese, Japanese or Korean"
		}
	}
	return ""
}

var scripts = []struct {
	name  string
	table *unicode.RangeTable
}{
	{"Latin", unicode.Latin}, {"Cyrillic", unicode.Cyrillic}, {"Greek", unicode.Greek},
	{"Armenian", unicode.Armenian}, {"Arabic", unicode.Arabic}, {"Hebrew", unicode.Hebrew},
	{"Thai", unicode.Thai}, {"Devanagari", unicode.Devanagari}, {"Georgian", unicode.Georgian},
	{"Cherokee", unicode.Cherokee},
}

func scriptOf(r rune) string {
	for _, s := range scripts {
		if unicode.Is(s.table, r) {
			return s.name
		}
	}
	return "Other"
}
