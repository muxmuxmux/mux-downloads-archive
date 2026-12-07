//go:build !no_x

package networks

import (
	"regexp"
	"strings"
	"testing"

	twitter "go.mau.fi/mautrix-twitter/pkg/connector"
	"maunium.net/go/mautrix/bridgev2"
)

// TestXRegistered checks the connector, its config and the one flow most offers (chat-networks.md
// "X"). Nothing here talks to X.
func TestXRegistered(t *testing.T) {
	n, err := Get("x")
	if err != nil {
		t.Fatal(err)
	}
	if n.DisplayName != "X" || n.NeedsConfig(&Settings{}) != "" {
		t.Errorf("unexpected network: %+v", n)
	}
	connector, err := n.New(&Settings{})
	if err != nil {
		t.Fatal(err)
	}
	tc, ok := connector.(*twitter.TwitterConnector)
	if !ok {
		t.Fatalf("connector is %T", connector)
	}
	cfg := &tc.Config
	if !cfg.X || cfg.LogRedactedLoginResponses {
		t.Errorf("config = %+v", cfg)
	}
	if got := cfg.FormatDisplayname("nadja", "Nadja Ford"); got != "Nadja Ford" {
		t.Errorf("display name = %q, want the plain name", got)
	}
	if got := cfg.FormatDisplayname("nadja", ""); got != "@nadja" {
		t.Errorf("display name without a name = %q, want the handle", got)
	}

	// Only the browser cookie flow, recommended; username and password is hidden.
	flows := n.Flows(connector)
	if len(flows) != 1 || flows[0].ID != twitter.LoginFlowIDCookies || flows[0].Name != "Browser" || flows[0].Description == "" {
		t.Fatalf("flows = %+v", flows)
	}
	if n.Recommended != twitter.LoginFlowIDCookies || n.RecommendReason == "" {
		t.Errorf("recommended = %q %q", n.Recommended, n.RecommendReason)
	}
	if n.OffersFlow(twitter.LoginFlowIDPassword) {
		t.Error("the username-and-password flow is offered")
	}
	if got := n.AccountNameOf("nadja"); got != "@nadja" {
		t.Errorf("account name = %q", got)
	}
	if pos := indexOf(IDs(), "x"); pos < 0 {
		t.Errorf("x not in IDs %v", IDs())
	}
}

// TestXSteps checks most's changes to the cookie step and the X Chat passcode step.
func TestXSteps(t *testing.T) {
	n, _ := Get("x")
	cookie := &bridgev2.LoginStep{
		Type:         bridgev2.LoginStepTypeCookies,
		StepID:       twitter.LoginStepIDCookies,
		Instructions: "Open the Login URL in an Incognito/Private browsing mode.",
		CookiesParams: &bridgev2.LoginCookiesParams{URL: "https://x.com/i/flow/login", Fields: []bridgev2.LoginCookieField{
			{ID: "ct0", Required: true, Sources: []bridgev2.LoginCookieFieldSource{{Type: bridgev2.LoginCookieTypeCookie, Name: "ct0"}}},
			{ID: "auth_token", Required: true, Sources: []bridgev2.LoginCookieFieldSource{{Type: bridgev2.LoginCookieTypeCookie, Name: "auth_token"}}},
		}},
	}
	n.AdjustLoginStep(cookie)
	if cookie.Instructions != XCookieInstructions || cookie.CookiesParams.UserAgent != XCookieUserAgent ||
		cookie.CookiesParams.WaitForURLPattern != XSignedInPattern || len(cookie.CookiesParams.Fields) != 2 {
		t.Errorf("cookie step = %+v %+v", cookie, cookie.CookiesParams)
	}

	pin := func(name, instructions string) *bridgev2.LoginStep {
		return &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeUserInput, StepID: twitter.LoginStepJuiceboxPIN, Instructions: instructions,
			UserInputParams: &bridgev2.LoginUserInputParams{Fields: []bridgev2.LoginInputDataField{
				{Type: bridgev2.LoginInputFieldType2FACode, ID: "pin", Name: name, Pattern: "^[0-9]{4}$"},
			}}}
	}
	recover := pin("Passcode", "To retrieve your encrypted messages, please enter your passcode below.")
	n.AdjustLoginStep(recover)
	n.AdjustLoginStep(recover)
	if strings.Count(recover.Instructions, XPINHint) != 1 || !strings.HasPrefix(recover.Instructions, "To retrieve") ||
		recover.UserInputParams.Fields[0].ID != "pin" {
		t.Errorf("passcode step = %q", recover.Instructions)
	}
	setup := pin("Create your PIN code", "No PIN code is registered yet.")
	n.AdjustLoginStep(setup)
	if !strings.Contains(setup.Instructions, XPINSetupHint) || strings.Contains(setup.Instructions, XPINHint) {
		t.Errorf("passcode setup step = %q", setup.Instructions)
	}
}

func TestXSignedInPattern(t *testing.T) {
	for url, want := range map[string]bool{
		"https://x.com/home":               true,
		"https://x.com/messages":           true,
		"https://x.com/messages/123-456":   true,
		"https://x.com/i/chat":             true,
		"https://twitter.com/home?lang=en": true,
		"https://x.com/i/flow/login":       false,
		"https://x.com/homeless":           false,
		"https://evil.example/x.com/home":  false,
		"https://x.com.evil.example/home":  false,
	} {
		if got, _ := regexp.MatchString(XSignedInPattern, url); got != want {
			t.Errorf("%s: matched %v, want %v", url, got, want)
		}
	}
}

func indexOf(s []string, v string) int {
	for i := range s {
		if s[i] == v {
			return i
		}
	}
	return -1
}
