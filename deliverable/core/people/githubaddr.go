package people

import "strings"

// GitHub addresses (github.md "GitHub addresses are not people"): GitHub's notification mail comes
// from notifications@github.com, is addressed to the repository (api@noreply.github.com) and to
// reason addresses (mention@noreply.github.com), and replies go to reply+…@reply.github.com. They
// stand for a repository or a thread, never a person, so no source makes an identity or a key of
// them.

// IsGitHubSystemAddress reports whether an email address is one of GitHub's own: any address on
// noreply.github.com or reply.github.com, notifications@github.com or noreply@github.com. A user's
// commit address on users.noreply.github.com is not one: it belongs to a person.
func IsGitHubSystemAddress(addr string) bool {
	addr = NormalizeEmail(addr)
	at := strings.LastIndexByte(addr, '@')
	if at <= 0 {
		return false
	}
	local, domain := addr[:at], addr[at+1:]
	switch domain {
	case "noreply.github.com", "reply.github.com":
		return true
	case "github.com":
		return local == "notifications" || local == "noreply"
	}
	return false
}

// IsGitHubNoreply reports whether an address is any GitHub no-reply address: a system address or
// a commit address on users.noreply.github.com (both ID+login@ and login@ forms). Such an address
// is never an email key (github.md "Matching").
func IsGitHubNoreply(addr string) bool {
	if IsGitHubSystemAddress(addr) {
		return true
	}
	addr = NormalizeEmail(addr)
	return strings.HasSuffix(addr, "@users.noreply.github.com")
}

// IsGitHubBot reports whether a GitHub login is an app or bot ("[bot]" suffix, or GitHub's type
// Bot), which is never a person (github.md "Sync").
func IsGitHubBot(login, typ string) bool {
	return strings.HasSuffix(strings.ToLower(strings.TrimSpace(login)), "[bot]") || strings.EqualFold(typ, "Bot")
}
