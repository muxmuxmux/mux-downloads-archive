// Package logos finds company logos for authenticated email senders (sender-logos.md): BIMI
// records with their mark certificates, website icons, the domain heuristic and the picture order.
package logos

import (
	"errors"
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/net/publicsuffix"
)

// OrgDomain is the registrable domain of a host by the Public Suffix List ("" when there is none,
// such as for a bare suffix or an IP address).
func OrgDomain(host string) string {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if host == "" || !strings.Contains(host, ".") || strings.ContainsAny(host, ":/ []") {
		return ""
	}
	if _, err := strconv.Atoi(strings.ReplaceAll(host, ".", "")); err == nil {
		return "" // an IPv4 address
	}
	d, err := publicsuffix.EffectiveTLDPlusOne(host)
	if err != nil {
		return ""
	}
	return d
}

// DomainOf is the lowercased domain of an email address ("" when it has none).
func DomainOf(addr string) string {
	i := strings.LastIndexByte(addr, '@')
	if i < 0 || i == len(addr)-1 {
		return ""
	}
	return strings.TrimSuffix(strings.ToLower(addr[i+1:]), ".")
}

// BIMIRecord is a domain's BIMI assertion (default._bimi.<domain> TXT).
type BIMIRecord struct {
	// Logo is the l= URL of the SVG.
	Logo string
	// Evidence is the a= URL of the mark certificate (PEM).
	Evidence string
}

var (
	// ErrNoRecord means the domain publishes no BIMI record.
	ErrNoRecord = errors.New("no BIMI record")
	// ErrBadRecord means the record is not usable (several records, no logo, no evidence, not https).
	ErrBadRecord = errors.New("unusable BIMI record")
)

// tags parses a tag=value; list (DMARC and BIMI use the same syntax).
func tags(txt string) map[string]string {
	out := map[string]string{}
	for _, part := range strings.Split(txt, ";") {
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		k = strings.ToLower(strings.TrimSpace(k))
		if _, dup := out[k]; !dup {
			out[k] = strings.TrimSpace(v)
		}
	}
	return out
}

// ParseBIMI picks the BIMI record from a name's TXT strings: exactly one must start v=BIMI1, and
// it needs https l= and a= URLs (sender-logos.md "BIMI").
func ParseBIMI(txts []string) (*BIMIRecord, error) {
	var found []string
	for _, t := range txts {
		if strings.HasPrefix(strings.ToLower(strings.ReplaceAll(strings.TrimSpace(t), " ", "")), "v=bimi1") {
			found = append(found, t)
		}
	}
	switch len(found) {
	case 0:
		return nil, ErrNoRecord
	case 1:
	default:
		return nil, ErrBadRecord
	}
	tg := tags(found[0])
	if !strings.EqualFold(tg["v"], "BIMI1") {
		return nil, ErrBadRecord
	}
	r := &BIMIRecord{Logo: firstURL(tg["l"]), Evidence: firstURL(tg["a"])}
	if r.Logo == "" {
		return nil, ErrNoRecord // "l=" empty declines to publish a logo
	}
	if !httpsURL(r.Logo) || !httpsURL(r.Evidence) {
		return nil, ErrBadRecord
	}
	return r, nil
}

// firstURL is the first of a comma-separated list of URLs.
func firstURL(v string) string {
	v, _, _ = strings.Cut(v, ",")
	return strings.TrimSpace(v)
}

func httpsURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && u.Host != ""
}

// DMARCPolicy is a domain's published DMARC policy (_dmarc.<domain> TXT).
type DMARCPolicy struct {
	P   string
	Pct int
}

// Enforced reports a policy at enforcement: quarantine or reject, applied to all mail.
func (p *DMARCPolicy) Enforced() bool {
	return p != nil && (p.P == "quarantine" || p.P == "reject") && p.Pct == 100
}

// ParseDMARC picks the DMARC record from a name's TXT strings; nil when there is not exactly one.
func ParseDMARC(txts []string) *DMARCPolicy {
	var found []string
	for _, t := range txts {
		if strings.HasPrefix(strings.ToLower(strings.ReplaceAll(strings.TrimSpace(t), " ", "")), "v=dmarc1") {
			found = append(found, t)
		}
	}
	if len(found) != 1 {
		return nil
	}
	tg := tags(found[0])
	p := &DMARCPolicy{P: strings.ToLower(tg["p"]), Pct: 100}
	if v, ok := tg["pct"]; ok {
		n, err := strconv.Atoi(v)
		if err != nil {
			return nil
		}
		p.Pct = n
	}
	return p
}
