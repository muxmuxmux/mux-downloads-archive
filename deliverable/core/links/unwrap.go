package links

import (
	"net/url"
	"strings"

	"most/core/logos"
)

// maxUnwrap is how many redirect layers are unwrapped.
const maxUnwrap = 5

// unwrapChain unwraps redirect wrappers whose target is in the address itself (links.md "Redirect
// wrappers"), on the device and without a request: each layer's target, outermost first, or nil.
func unwrapChain(u *url.URL) []*url.URL {
	var out []*url.URL
	cur := u
	for i := 0; i < maxUnwrap; i++ {
		next := unwrapOnce(cur)
		if next == nil {
			break
		}
		out = append(out, next)
		cur = next
	}
	return out
}

// Unwrap is the final target of a redirect wrapper, or "" when the address is not one.
func Unwrap(href string) string {
	u, err := url.Parse(clean(href))
	if err != nil {
		return ""
	}
	chain := unwrapChain(u)
	if len(chain) == 0 {
		return ""
	}
	return chain[len(chain)-1].String()
}

// webURL parses a target that must be a full http or https address.
func webURL(s string) *url.URL {
	s = clean(s)
	l := strings.ToLower(s)
	if !strings.HasPrefix(l, "http://") && !strings.HasPrefix(l, "https://") {
		return nil
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return nil
	}
	return u
}

func param(u *url.URL, keys ...string) *url.URL {
	q := u.Query()
	for _, k := range keys {
		if t := webURL(q.Get(k)); t != nil {
			return t
		}
	}
	return nil
}

var genericKeys = []string{"url", "u", "q", "target", "dest", "destination", "redirect", "link", "goto", "to"}
var genericPath = []string{"redirect", "redir", "click", "track", "out", "away", "goto"}

func unwrapOnce(u *url.URL) *url.URL {
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil
	}
	host := hostASCII(u.Hostname())
	org := logos.OrgDomain(host)
	path := strings.ToLower(u.EscapedPath())
	switch {
	case strings.HasPrefix(org, "google.") && path == "/url":
		return param(u, "q", "url")
	case strings.HasSuffix(host, ".safelinks.protection.outlook.com"):
		return param(u, "url")
	case host == "urldefense.proofpoint.com" && strings.HasPrefix(path, "/v2/url"):
		// Proofpoint v2 writes "%" as "-" and "/" as "_".
		enc := u.Query().Get("u")
		dec, err := url.PathUnescape(strings.NewReplacer("-", "%", "_", "/").Replace(enc))
		if err != nil {
			return nil
		}
		return webURL(dec)
	case host == "urldefense.com" && strings.HasPrefix(u.EscapedPath(), "/v3/__"):
		rest := u.String()
		i := strings.Index(rest, "/v3/__")
		rest = rest[i+len("/v3/__"):]
		if j := strings.Index(rest, "__;"); j >= 0 {
			rest = rest[:j]
		} else if j := strings.LastIndex(rest, "__"); j >= 0 {
			rest = rest[:j]
		}
		return webURL(rest)
	case (host == "l.facebook.com" || host == "lm.facebook.com" || host == "l.messenger.com") && path == "/l.php":
		return param(u, "u")
	case host == "l.instagram.com":
		return param(u, "u")
	case org == "youtube.com" && path == "/redirect":
		return param(u, "q")
	case org == "linkedin.com" && strings.HasPrefix(path, "/redir/redirect"):
		return param(u, "url")
	case host == "slack-redir.net" && path == "/link":
		return param(u, "url")
	case org == "steamcommunity.com" && strings.HasPrefix(path, "/linkfilter"):
		return param(u, "url", "u")
	}
	for _, seg := range strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == '.' || r == '-' || r == '_' }) {
		for _, g := range genericPath {
			if seg == g {
				return param(u, genericKeys...)
			}
		}
	}
	return nil
}
