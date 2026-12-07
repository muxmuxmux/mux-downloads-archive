package gmail

import (
	"bytes"
	"strings"

	"golang.org/x/net/publicsuffix"
)

// Authentication-Results (RFC 8601): the one shared helper for every feature that needs the
// receiving server's verdict on a message (email.md "Authentication", tracking.md "The
// authentication gate", sender-logos.md "Authenticated senders"). Only the topmost
// Authentication-Results header counts: it is the receiving server's own; headers further down were
// added before the message reached it, possibly by the sender, and are never trusted.

// GmailAuthServID is the authserv-id of the Authentication-Results header Gmail adds on receipt.
const GmailAuthServID = "mx.google.com"

// AuthResult is what the topmost Authentication-Results header says about a message's From domain.
type AuthResult struct {
	// DMARC is the header's dmarc result ("pass", "fail", "none", …), or "" without a header.
	DMARC string `json:"dmarc,omitempty"`
	// Domain is the From domain the result is for (header.from).
	Domain string `json:"domain,omitempty"`
	// Server is the authserv-id ("mx.google.com"), empty for Microsoft's header.
	Server string `json:"server,omitempty"`
	// DKIM lists the signing domains (header.d, or the domain of header.i) of passing DKIM results.
	DKIM []string `json:"dkim,omitempty"`
}

// OutcomeDKIMPass is the kept verdict of a message whose From domain publishes no DMARC result but
// carries a passing DKIM signature aligned with it. It counts for website icons only
// (sender-logos.md "Authenticated senders").
const OutcomeDKIMPass = "dkim_pass"

// ParseAuthResults reads one Authentication-Results header value. Comments are dropped and each
// method's result is read on its own, so a comment or another method's property never counts.
func ParseAuthResults(v string) AuthResult {
	parts := splitOutsideQuotes(stripComments(v), ';')
	if len(parts) == 0 || strings.TrimSpace(strings.Join(parts, "")) == "" {
		return AuthResult{}
	}
	var a AuthResult
	first := 0
	if head := strings.Fields(parts[0]); len(head) > 0 && !strings.Contains(parts[0], "=") {
		// The authserv-id, optionally with a version: "mx.google.com" or "mx.example.com 1".
		// Microsoft's header has none and starts with a result.
		a.Server = strings.ToLower(head[0])
		first = 1
	}
	for _, p := range parts[first:] {
		toks := fieldsOutsideQuotes(p)
		if len(toks) == 0 {
			continue
		}
		method, result, ok := strings.Cut(toks[0], "=")
		if !ok {
			continue // "none", or junk
		}
		method, _, _ = strings.Cut(strings.ToLower(strings.TrimSpace(method)), "/")
		if method == "dkim" && strings.EqualFold(unquote(result), "pass") {
			if d := dkimDomain(toks[1:]); d != "" {
				a.DKIM = append(a.DKIM, d)
			}
			continue
		}
		if method != "dmarc" || a.DMARC != "" {
			continue
		}
		a.DMARC = strings.ToLower(unquote(result))
		for _, t := range toks[1:] {
			if k, val, ok := strings.Cut(t, "="); ok && strings.EqualFold(strings.TrimSpace(k), "header.from") {
				a.Domain = strings.ToLower(strings.TrimSuffix(unquote(val), "."))
				break
			}
		}
	}
	return a
}

// dkimDomain reads a DKIM result's signing domain: header.d, else the domain of header.i.
func dkimDomain(props []string) string {
	var identity string
	for _, t := range props {
		k, val, ok := strings.Cut(t, "=")
		if !ok {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "header.d":
			return strings.ToLower(strings.TrimSuffix(unquote(val), "."))
		case "header.i":
			if _, d, ok := strings.Cut(unquote(val), "@"); ok {
				identity = strings.ToLower(strings.TrimSuffix(d, "."))
			}
		}
	}
	return identity
}

// TopAuthResult reads the topmost Authentication-Results header of a raw message; a lower header
// is never used in its place.
func TopAuthResult(raw []byte) AuthResult {
	for _, f := range headerFields(raw) {
		if strings.EqualFold(f.name, "Authentication-Results") {
			return ParseAuthResults(f.value)
		}
	}
	return AuthResult{}
}

// trustedServer reports whether the header was written by the receiving server of the account's
// provider: mx.google.com for Gmail; for Outlook none (Microsoft's header carries no authserv-id)
// or a Microsoft host.
func (a AuthResult) trustedServer(network string) bool {
	switch network {
	case "gmail":
		return a.Server == GmailAuthServID
	case "outlook":
		s := a.Server
		return s == "" || s == "outlook.com" || strings.HasSuffix(s, ".outlook.com") || s == "hotmail.com" || strings.HasSuffix(s, ".hotmail.com")
	}
	return false
}

// Aligned reports whether the result is about the From address's own domain: header.from is that
// domain, or a parent of it that is still a registrable domain. Gmail names the organisational
// domain for mail from a subdomain ("header.from=example.com" for "news.example.com"), which
// DMARC's relaxed alignment accepts; a public suffix never counts.
func (a AuthResult) Aligned(fromAddr string) bool {
	_, domain, ok := strings.Cut(strings.ToLower(strings.TrimSpace(fromAddr)), "@")
	domain = strings.TrimSuffix(domain, ".")
	if !ok || a.Domain == "" || !strings.Contains(a.Domain, ".") {
		return false
	}
	if domain == a.Domain {
		return true
	}
	if !strings.HasSuffix(domain, "."+a.Domain) {
		return false
	}
	_, err := publicsuffix.EffectiveTLDPlusOne(a.Domain)
	return err == nil
}

// Authenticated reports whether the result passes DMARC for the From address's own domain, written
// by the receiving server of the account's provider.
func (a AuthResult) Authenticated(network, fromAddr string) bool {
	return a.DMARC == "pass" && a.Aligned(fromAddr) && a.trustedServer(network)
}

// DKIMAligned reports whether a passing DKIM signature's domain has the From address's
// organisational domain (relaxed alignment). A public suffix never aligns.
func (a AuthResult) DKIMAligned(fromAddr string) bool {
	_, domain, ok := strings.Cut(strings.ToLower(strings.TrimSpace(fromAddr)), "@")
	if !ok {
		return false
	}
	from, err := publicsuffix.EffectiveTLDPlusOne(strings.TrimSuffix(domain, "."))
	if err != nil {
		return false
	}
	for _, d := range a.DKIM {
		if org, err := publicsuffix.EffectiveTLDPlusOne(d); err == nil && org == from {
			return true
		}
	}
	return false
}

// Outcome is the verdict as kept per sender (sender-logos.md): "pass" when Authenticated,
// "unaligned" for a pass about another domain, the dmarc result itself ("fail", "none", …),
// OutcomeDKIMPass when there is no DMARC result or "none" but a passing DKIM signature aligned with
// the From domain, or "" when the provider's server gave no verdict.
func (a AuthResult) Outcome(network, fromAddr string) string {
	switch {
	case !a.trustedServer(network):
		return ""
	case (a.DMARC == "" || a.DMARC == "none") && a.DKIMAligned(fromAddr):
		return OutcomeDKIMPass
	case a.DMARC == "":
		return ""
	case a.DMARC == "pass" && !a.Aligned(fromAddr):
		return "unaligned"
	}
	return a.DMARC
}

type headerField struct{ name, value string }

// maxHeaderBytes bounds how much of a message is read as its header.
const maxHeaderBytes = 256 << 10

// headerFields returns the message's header fields in order, unfolded.
func headerFields(raw []byte) []headerField {
	if len(raw) > maxHeaderBytes {
		raw = raw[:maxHeaderBytes]
	}
	var out []headerField
	for len(raw) > 0 {
		line := raw
		if i := bytes.IndexByte(raw, '\n'); i >= 0 {
			line, raw = raw[:i], raw[i+1:]
		} else {
			raw = nil
		}
		line = bytes.TrimRight(line, "\r")
		if len(line) == 0 {
			break // end of the header
		}
		if line[0] == ' ' || line[0] == '\t' {
			if len(out) > 0 {
				out[len(out)-1].value += " " + strings.TrimSpace(string(line))
			}
			continue
		}
		name, value, ok := bytes.Cut(line, []byte{':'})
		if !ok {
			continue
		}
		out = append(out, headerField{strings.TrimSpace(string(name)), strings.TrimSpace(string(value))})
	}
	return out
}

// stripComments removes RFC 5322 comments (nested parentheses), keeping quoted strings intact.
func stripComments(s string) string {
	var b strings.Builder
	depth, quoted, escaped := 0, false, false
	for _, r := range s {
		switch {
		case escaped:
			escaped = false
			if depth == 0 {
				b.WriteRune(r)
			}
			continue
		case r == '\\':
			escaped = true
			if depth == 0 {
				b.WriteRune(r)
			}
			continue
		case quoted:
			if r == '"' {
				quoted = false
			}
			b.WriteRune(r)
			continue
		case r == '"' && depth == 0:
			quoted = true
			b.WriteRune(r)
			continue
		case r == '(':
			depth++
			continue
		case r == ')' && depth > 0:
			depth--
			if depth == 0 {
				b.WriteRune(' ')
			}
			continue
		}
		if depth == 0 {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func splitOutsideQuotes(s string, sep rune) []string {
	var out []string
	var b strings.Builder
	quoted := false
	for _, r := range s {
		if r == '"' {
			quoted = !quoted
		}
		if r == sep && !quoted {
			out = append(out, b.String())
			b.Reset()
			continue
		}
		b.WriteRune(r)
	}
	return append(out, b.String())
}

func fieldsOutsideQuotes(s string) []string {
	var out []string
	var b strings.Builder
	quoted := false
	flush := func() {
		if b.Len() > 0 {
			out = append(out, b.String())
			b.Reset()
		}
	}
	for _, r := range s {
		if r == '"' {
			quoted = !quoted
		}
		if !quoted && (r == ' ' || r == '\t' || r == '\r' || r == '\n') {
			flush()
			continue
		}
		b.WriteRune(r)
	}
	flush()
	// "a = b" written with spaces around "=" joins back into one token.
	var joined []string
	for i := 0; i < len(out); i++ {
		t := out[i]
		for i+1 < len(out) && (strings.HasSuffix(t, "=") || strings.HasPrefix(out[i+1], "=")) {
			t += out[i+1]
			i++
		}
		joined = append(joined, t)
	}
	return joined
}

func unquote(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		s = strings.ReplaceAll(s[1:len(s)-1], `\"`, `"`)
	}
	return s
}
