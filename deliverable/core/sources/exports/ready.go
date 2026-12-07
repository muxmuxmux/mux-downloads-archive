package exports

import (
	"strings"

	"most/core/sources/gmail"
)

// ReadyMail is the existing inbound account and authentication evidence for a provider notice.
// Provider templates still have to recognize the exact sender, ready status and archive links.
type ReadyMail struct {
	MailboxNetwork string
	MailboxAddress string
	From           string
	To             []gmail.Address
	Auth           *gmail.AuthResult
}

func (m ReadyMail) Authenticated() bool {
	return m.Auth != nil && m.Auth.Authenticated(m.MailboxNetwork, m.From)
}

// BoundTo checks the provider account the member confirmed against the notice's recipient. The
// receiving mailbox supplies the recipient when the provider omitted the explicit To header.
func (m ReadyMail) BoundTo(account string) bool {
	same := func(address string) bool {
		return account != "" && strings.EqualFold(strings.TrimSpace(account), strings.TrimSpace(address))
	}
	if len(m.To) == 0 {
		return same(m.MailboxAddress)
	}
	for _, to := range m.To {
		if same(to.Addr) {
			return true
		}
	}
	return false
}
