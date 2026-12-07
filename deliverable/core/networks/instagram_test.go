//go:build !no_instagram

package networks

import (
	"strings"
	"testing"

	"go.mau.fi/mautrix-meta/pkg/igconnector"
	"maunium.net/go/mautrix/bridgev2"
)

// TestInstagramRegistered checks the Instagram network (chat-networks.md "Instagram"): its own
// network beside Messenger, only the browser cookie flow is offered and recommended, and the
// connector's password flows are hidden.
func TestInstagramRegistered(t *testing.T) {
	n, err := Get("instagram")
	if err != nil {
		t.Fatal(err)
	}
	if n.DisplayName != "Instagram" || n.NeedsConfig(&Settings{}) != "" || n.Wake != nil || n.Reset != nil {
		t.Errorf("unexpected network: %+v", n)
	}
	if _, err := Get("messenger"); err != nil {
		t.Errorf("messenger is no longer registered beside instagram: %v", err)
	}
	connector, err := n.New(&Settings{})
	if err != nil {
		t.Fatal(err)
	}
	ic, ok := connector.(*instagramConnector)
	if !ok {
		t.Fatalf("connector is %T", connector)
	}
	if got := ic.GetName().NetworkID; got != "instagram" {
		t.Errorf("connector network ID = %q", got)
	}
	if ic.Config.ThreadBackfill.Enabled() {
		t.Error("thread backfill of older conversations is on")
	}
	if got := ic.Config.FormatDisplayname(igconnector.DisplaynameParams{Username: "ana.k"}); got != "ana.k" {
		t.Errorf("display name without a name = %q", got)
	}

	flows := n.Flows(connector)
	if len(flows) != 1 || flows[0].ID != igconnector.FlowIDCookies || flows[0].Name != "Browser" ||
		n.Recommended != igconnector.FlowIDCookies || n.RecommendReason == "" {
		t.Errorf("offered flows = %+v, recommended %q", flows, n.Recommended)
	}
	for _, id := range []string{igconnector.FlowIDAndroidNative, igconnector.FlowIDWebNative} {
		if n.OffersFlow(id) {
			t.Errorf("password flow %q is offered", id)
		}
	}
	for _, f := range connector.GetLoginFlows() {
		if f.ID != igconnector.FlowIDCookies && n.OffersFlow(f.ID) {
			t.Errorf("connector flow %q is offered", f.ID)
		}
	}

	cookie := &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeCookies, StepID: igconnector.LoginStepIDCookies,
		CookiesParams: &bridgev2.LoginCookiesParams{URL: "https://www.instagram.com/accounts/login/"}}
	n.AdjustLoginStep(cookie)
	ua := cookie.CookiesParams.UserAgent
	if ua != InstagramUserAgent || !strings.Contains(ua, "Chrome/") || strings.Contains(ua, "Mobile") {
		t.Errorf("cookie step user agent = %q", ua)
	}
	set := &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeCookies, CookiesParams: &bridgev2.LoginCookiesParams{UserAgent: "x"}}
	n.AdjustLoginStep(set)
	if set.CookiesParams.UserAgent != "x" {
		t.Errorf("a connector's own user agent was replaced: %q", set.CookiesParams.UserAgent)
	}
	done := &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeComplete, Instructions: "Done"}
	n.AdjustLoginStep(done)
	if done.Instructions != "Done" {
		t.Errorf("complete step changed: %q", done.Instructions)
	}
}
