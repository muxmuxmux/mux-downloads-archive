package gmail

import (
	"context"
	"testing"

	"most/core/sources/gmail/gmailtest"
)

// TestGitHubNotificationAddressesAreNotPeople (github.md "GitHub addresses are not people"): a
// GitHub notification email keeps its headers, but notifications@github.com, the repository's
// api@noreply.github.com and the reason addresses never become identities; a real person on the
// same email still does.
func TestGitHubNotificationAddressesAreNotPeople(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, "")
	h.f.Add(&gmailtest.Msg{ThrID: 9, Labels: []string{`\Inbox`}, Raw: mkMail(`"Alice Example" <notifications@github.com>`,
		`"example-org/api" <api@noreply.github.com>`, `Mention <mention@noreply.github.com>, Bob <bob@example.com>`,
		"[example-org/api] Fix the cache (PR #12)", "n12@github.com", "", "@me please review")})
	h.run()
	h.waitSync()
	c := h.conv(9)
	items := h.items(c.ID)
	if len(items) != 1 || items[0].SenderIdentityID != nil {
		t.Fatalf("the notification's sender is an identity: %+v", items)
	}
	p, _ := DecodePayload(items[0].Payload)
	if p.From.Addr != "notifications@github.com" || len(p.To) != 1 || p.To[0].Addr != "api@noreply.github.com" {
		t.Fatalf("headers not kept: %+v", p)
	}
	for _, addr := range []string{"notifications@github.com", "api@noreply.github.com", "mention@noreply.github.com"} {
		var n int
		if err := h.st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_identity WHERE native_id = ?`, addr).Scan(&n); err != nil || n != 0 {
			t.Fatalf("%s became an identity (%d, %v)", addr, n, err)
		}
	}
	var n int
	if err := h.st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_identity WHERE native_id = 'bob@example.com'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("a real Cc lost its identity: %d %v", n, err)
	}
}
