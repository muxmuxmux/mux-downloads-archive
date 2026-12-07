package exports

import (
	"strings"
	"testing"

	"most/core/sources/gmail"
)

func TestProviderReadyNetwork(t *testing.T) {
	const mailbox = "alice@example.com"
	const linkedin = "linkedin@e.linkedin.com"
	const facebook = "notification@facebookmail.com"
	const instagram = "notice@mail.instagram.com"
	const metaAccount = "export-notice@account.meta.com"
	const metaSubject = "Your Meta information is ready to download"
	const facebookBody = "The information you requested for Facebook is now available to download to your device."
	const instagramBody = "The information you requested for Instagram is now available to download to your device."
	for _, tt := range []struct {
		name, from, domain, subject, body, want string
	}{
		{"LinkedIn", linkedin, "linkedin.com", "Your LinkedIn data archive is ready!", "", "linkedin"},
		{"LinkedIn alternate wording", linkedin, "e.linkedin.com", "Your archive is ready to download", "", "linkedin"},
		{"LinkedIn pending", linkedin, "linkedin.com", "Your LinkedIn data request was received", "Your LinkedIn data archive is ready", ""},
		{"LinkedIn forwarded", linkedin, "linkedin.com", "Fwd: Your LinkedIn data archive is ready", "", ""},
		{"LinkedIn lookalike", "notice@notlinkedin.com", "notlinkedin.com", "Your LinkedIn data archive is ready", "", ""},
		{"Facebook", facebook, "facebookmail.com", "Your Facebook download is ready", "", "messenger"},
		{"Instagram", instagram, "instagram.com", "Your Instagram information is ready to download", "", "instagram"},
		{"Shared Meta sender", facebook, "facebookmail.com", "A copy of your information is ready to download", "Hi Alice,\nYour Instagram information is ready to download.\n", "instagram"},
		{"Generic Meta notice", facebook, "facebookmail.com", "Your Meta information is ready to download", "Choose Facebook or Instagram from Accounts Center", ""},
		{"Meta account service Facebook", metaAccount, "meta.com", metaSubject, facebookBody, "messenger"},
		{"Meta account service Instagram", metaAccount, "account.meta.com", metaSubject, instagramBody, "instagram"},
		{"Meta account service normalized", metaAccount, "meta.com", "Your information is ready", "  THE information you requested for Instagram is now available to download! ", "instagram"},
		{"Meta account service explicit subject conflict", metaAccount, "meta.com", "Your Facebook information is ready", instagramBody, ""},
		{"Meta account service ambiguity beyond boilerplate", metaAccount, "meta.com", metaSubject, facebookBody + "\n" + strings.Repeat("Additional text.\n", 200) + instagramBody, ""},
		{"Meta account service boundary", metaAccount, "meta.com", metaSubject, strings.TrimSuffix(instagramBody, " to your device.") + "/guide", ""},
		{"Meta account service quoted mention", metaAccount, "meta.com", metaSubject, "Reference: " + instagramBody, ""},
		{"Meta account service link mention", metaAccount, "meta.com", metaSubject, "https://example.com/instagram/export", ""},
		{"Meta account service unaligned", metaAccount, "example.com", metaSubject, instagramBody, ""},
		{"Meta account service ambiguous", metaAccount, "meta.com", metaSubject, facebookBody + "\nYour Instagram information is ready", ""},
		{"Meta account service generic wording", metaAccount, "meta.com", metaSubject, "Information for Facebook or Instagram is available", ""},
		{"Meta account service unrelated sender", "export-notice@other.meta.com", "meta.com", metaSubject, instagramBody, ""},
		{"Meta account service not ready", metaAccount, "meta.com", "Your request is processing", instagramBody, ""},
		{"Multiple Meta services", facebook, "facebookmail.com", "Your information is ready to download", "Your Facebook information is ready\nYour Instagram information is ready", ""},
		{"Meta pending", facebook, "facebookmail.com", "Your Facebook export was requested", "Your Facebook export is ready to download", ""},
		{"Unaligned DMARC", linkedin, "wrong.example.com", "Your LinkedIn data archive is ready", "", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			mail := ReadyMail{MailboxNetwork: "gmail", MailboxAddress: mailbox, From: tt.from,
				To: []gmail.Address{{Addr: mailbox}}, Auth: &gmail.AuthResult{DMARC: "pass", Domain: tt.domain, Server: "mx.google.com"}}
			if got := ProviderReadyNetwork(mail, tt.subject, tt.body); got != tt.want {
				t.Errorf("network = %q, want %q", got, tt.want)
			}
		})
	}

	const subject = "Your LinkedIn data archive is ready"
	for name, change := range map[string]func(*ReadyMail){
		"wrong recipient":  func(m *ReadyMail) { m.To[0].Addr = "bob@example.com" },
		"missing mailbox":  func(m *ReadyMail) { m.MailboxAddress = "" },
		"untrusted server": func(m *ReadyMail) { m.Auth.Server = "mx.example.com" },
		"missing result":   func(m *ReadyMail) { m.Auth = nil },
		"DMARC failure":    func(m *ReadyMail) { m.Auth.DMARC = "fail" },
		"generic IMAP":     func(m *ReadyMail) { m.MailboxNetwork = "imap" },
	} {
		t.Run(name, func(t *testing.T) {
			mail := ReadyMail{MailboxNetwork: "gmail", MailboxAddress: mailbox, From: linkedin,
				To: []gmail.Address{{Addr: mailbox}}, Auth: &gmail.AuthResult{DMARC: "pass", Domain: "linkedin.com", Server: "mx.google.com"}}
			change(&mail)
			if got := ProviderReadyNetwork(mail, subject, strings.Repeat(" ", 8192)); got != "" {
				t.Errorf("unverified notice got a route %q", got)
			}
		})
	}
}
