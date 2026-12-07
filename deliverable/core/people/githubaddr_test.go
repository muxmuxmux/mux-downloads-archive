package people

import "testing"

func TestGitHubAddresses(t *testing.T) {
	for addr, want := range map[string]bool{
		"api@noreply.github.com":               true,
		"Mention@NoReply.GitHub.com":           true,
		"reply+ABC123@reply.github.com":        true,
		"notifications@github.com":             true,
		"noreply@github.com":                   true,
		"12345+alice@users.noreply.github.com": false,
		"support@github.com":                   false,
		"alice@example.com":                    false,
		"api@noreply.github.com.example.com":   false,
	} {
		if got := IsGitHubSystemAddress(addr); got != want {
			t.Errorf("IsGitHubSystemAddress(%q) = %v", addr, got)
		}
	}
	if !IsGitHubNoreply("12345+alice@users.noreply.github.com") || !IsGitHubNoreply("alice@users.noreply.github.com") || IsGitHubNoreply("alice@example.com") {
		t.Error("commit noreply addresses")
	}
	if !IsGitHubBot("dependabot[bot]", "") || !IsGitHubBot("ci-helper", "Bot") || IsGitHubBot("alice", "User") {
		t.Error("bots")
	}
}
