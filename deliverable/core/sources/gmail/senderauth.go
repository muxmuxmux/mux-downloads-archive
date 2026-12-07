package gmail

import (
	"context"
	"strings"

	"most/core/logos"
	"most/core/people"
	"most/core/store"
)

// RecordSenderAuth keeps Gmail's DMARC verdict on one received message for its sender address and
// organisational domain (sender-logos.md "Authenticated senders"). A message without a Gmail
// verdict records nothing. A successfully recorded pass returns its domain for the arrival poll.
func RecordSenderAuth(ctx context.Context, st *store.Store, raw []byte, fromAddr string, tsMS int64) (string, error) {
	addr := people.NormalizeEmail(fromAddr)
	if addr == "" {
		return "", nil
	}
	outcome := TopAuthResult(raw).Outcome(Network, addr)
	if outcome == "" {
		return "", nil
	}
	domain := logos.DomainOf(addr)
	orgDomain := logos.OrgDomain(domain)
	if err := st.RecordSenderAuth(ctx, addr, domain, orgDomain, outcome, tsMS); err != nil {
		return "", err
	}
	if err := st.RecordSenderBulk(ctx, addr, IsBulk(raw), tsMS); err != nil {
		return "", err
	}
	if outcome == "pass" || outcome == OutcomeDKIMPass {
		return orgDomain, nil
	}
	return "", nil
}

// IsBulk reports whether a raw message is bulk mail (sender-logos.md "Automated senders"): it
// carries List-Unsubscribe without List-Post, or Precedence bulk or junk. A discussion-list post,
// which a person writes, carries List-Post and is not bulk mail.
func IsBulk(raw []byte) bool {
	unsub, post := false, false
	for _, f := range headerFields(raw) {
		switch strings.ToLower(f.name) {
		case "list-unsubscribe":
			unsub = true
		case "list-post":
			post = true
		case "precedence":
			if v := strings.ToLower(strings.TrimSpace(f.value)); v == "bulk" || v == "junk" {
				return true
			}
		}
	}
	return unsub && !post
}

// SenderOf is the first From address of a raw message ("" when it has none).
func SenderOf(raw []byte) string {
	for _, f := range headerFields(raw) {
		if strings.EqualFold(f.name, "From") {
			p, err := Parse([]byte("From: " + f.value + "\r\n\r\n"))
			if err == nil && len(p.From) > 0 {
				return p.From[0].Addr
			}
			return ""
		}
	}
	return ""
}
