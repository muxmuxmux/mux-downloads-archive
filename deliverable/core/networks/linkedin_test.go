//go:build !no_linkedin

package networks

import (
	"regexp"
	"strings"
	"testing"

	linkedin "go.mau.fi/mautrix-linkedin/pkg/connector"
	"maunium.net/go/mautrix/bridgev2"
)

func TestLinkedInRegistered(t *testing.T) {
	n, err := Get("linkedin")
	if err != nil {
		t.Fatal(err)
	}
	if n.DisplayName != "LinkedIn" || n.NeedsConfig(&Settings{}) != "" {
		t.Errorf("unexpected network: %+v", n)
	}
	connector, err := n.New(&Settings{})
	if err != nil {
		t.Fatal(err)
	}
	lc, ok := connector.(*linkedin.LinkedInConnector)
	if !ok {
		t.Fatalf("connector is %T", connector)
	}
	if got := lc.Config.FormatDisplayname(linkedin.DisplaynameParams{FirstName: "Nadja", LastName: "Ford"}); got != "Nadja Ford" {
		t.Errorf("display name = %q", got)
	}
	if got := lc.Config.FormatDisplayname(linkedin.DisplaynameParams{FirstName: "Nadja"}); got != "Nadja" {
		t.Errorf("display name without a last name = %q", got)
	}
	if got := lc.Config.FormatDisplayname(linkedin.DisplaynameParams{Organization: "Acme"}); got != "Acme" {
		t.Errorf("organization name = %q", got)
	}
	flows := n.Flows(connector)
	// Cookies first and recommended, then email and password (login-and-health.md "Sign-in methods").
	if len(flows) != 2 || flows[0].ID != linkedin.FlowIDCookies || flows[1].ID != linkedin.FlowIDPassword ||
		flows[1].Name != "Email and password (may not work)" || n.Recommended != linkedin.FlowIDCookies {
		t.Errorf("offered flows = %+v, recommended %q", flows, n.Recommended)
	}
	if !n.OffersFlow(linkedin.FlowIDPassword) || !n.OffersFlow(linkedin.FlowIDCookies) || n.OffersFlow("bogus") {
		t.Error("OffersFlow disagrees with LoginFlows")
	}

	// The password step gets the risk hint once; a cookie step gets the desktop user agent.
	pw := &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeUserInput, StepID: linkedin.PasswordLoginStepID, Instructions: "Enter your details."}
	n.AdjustLoginStep(pw)
	if pw.Instructions != "Enter your details. "+LinkedInPasswordHint || strings.Count(pw.Instructions, LinkedInPasswordHint) != 1 {
		t.Errorf("password step instructions = %q", pw.Instructions)
	}
	code := &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeUserInput, StepID: linkedin.PasswordLoginEmailCodeStepID, Instructions: "Enter the code."}
	n.AdjustLoginStep(code)
	if code.Instructions != "Enter the code." {
		t.Errorf("code step changed: %q", code.Instructions)
	}
	cookie := &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeCookies, CookiesParams: &bridgev2.LoginCookiesParams{URL: "https://linkedin.com/login",
		Fields: []bridgev2.LoginCookieField{{ID: linkedin.CookieLoginXLITrackField, Pattern: "clientVersion"}, {ID: "other", Pattern: "x"}}}}
	n.AdjustLoginStep(cookie)
	track := regexp.MustCompile(cookie.CookiesParams.Fields[0].Pattern)
	signIn := `{"clientVersion":"0.1.1","mpVersion":"0.1.1","osName":"web","mpName":"web"}`
	feed := `{"clientVersion":"1.13.1","mpVersion":"1.13.1","osName":"web","deviceFormFactor":"DESKTOP","mpName":"voyager-web"}`
	if track.MatchString(signIn) || !track.MatchString(feed) || cookie.CookiesParams.Fields[1].Pattern != "x" {
		t.Errorf("X-LI-Track pattern %q accepts the wrong header", track)
	}
	ua := cookie.CookiesParams.UserAgent
	if ua != LinkedInCookieUserAgent || !strings.Contains(ua, "Chrome/") || strings.Contains(ua, "Mobile") || strings.Contains(ua, "Android") {
		t.Errorf("cookie step user agent = %q", ua)
	}
	pos := map[string]int{}
	for i, id := range IDs() {
		pos[id] = i
	}
	if g, ok := pos["gmessages"]; ok && pos["linkedin"] < g {
		t.Errorf("linkedin listed before Google Messages: %v", IDs())
	}
}

// TestLinkedInSlug keeps only a public profile slug for the Connect code (views.md "Connect").
func TestLinkedInSlug(t *testing.T) {
	for in, want := range map[string]string{
		"alice-example":        "alice-example",
		" alice_example-2 ":    "alice_example-2",
		"ACoAAB1example":       "",
		"urn:li:fsd_profile:x": "",
		"":                     "",
		"has space":            "",
		"a/b":                  "",
	} {
		if got := linkedInSlug(in); got != want {
			t.Errorf("linkedInSlug(%q) = %q, want %q", in, got, want)
		}
	}
	if n, _ := Get("linkedin"); n.OwnHandle == nil {
		t.Error("LinkedIn reads its own handle")
	}
}

// A slug with non-ASCII letters can arrive percent-encoded, as in its profile URL.
func TestLinkedInSlugDecodesPercentEncoding(t *testing.T) {
	if got := linkedInSlug("erin%2Dexample"); got != "erin-example" {
		t.Errorf("decoded slug = %q", got)
	}
	if got := linkedInSlug("%C3%A9rin-example"); got != "érin-example" {
		t.Errorf("non-ASCII slug = %q", got)
	}
}
