//go:build !no_x

package networks

import (
	"strings"

	twitter "go.mau.fi/mautrix-twitter/pkg/connector"
	"go.mau.fi/mautrix-twitter/pkg/twittermeow"
	"maunium.net/go/mautrix/bridgev2"
)

// XCookieUserAgent is the desktop Chrome user agent of X's Browser step. The connector's own
// requests after a cookie login present the same browser, so the sign-in and the session look like
// one client (chat-networks.md "X", safety.md).
const XCookieUserAgent = twittermeow.UserAgent

// XSignedInPattern matches the pages x.com opens once the user is signed in. The step waits for one
// of them, so the ct0 cookie it submits is the one X set at sign-in, not the signed-out page's.
const XSignedInPattern = `^https://(x|twitter)\.com/(home|messages|i/chat)([/?#]|$)`

// XCookieInstructions replaces the connector's own text, which is written for copying cookies out of
// a desktop browser's developer tools.
const XCookieInstructions = "Sign in to X below. mux reads only the ct0 and auth_token cookies, once your timeline or messages open."

// XPINHint is added once to the X Chat passcode step (chat-networks.md "X").
const XPINHint = "X allows only a few wrong passcodes before X Chat locks."

// XPINSetupHint is added once when the account has no X Chat passcode yet: creating one turns on X
// Chat's encryption keys for the account, as opening Chat on x.com would (safety.md).
const XPINSetupHint = "Creating a passcode turns on X Chat encryption for your account, as opening Chat on x.com would. Use the same passcode in the X app."

func init() {
	register(&Network{
		ID:          "x",
		DisplayName: "X",
		New:         newX,
		// The username-and-password flow drives X's own sign-in API from the core and needs Beeper's
		// client to run hidden x.com pages for X's Castle token and browser fingerprint; most has
		// neither, so only the browser flow is offered (login-and-health.md).
		LoginFlows: []string{twitter.LoginFlowIDCookies},
		FlowLabels: map[string]bridgev2.LoginFlow{
			twitter.LoginFlowIDCookies: {Name: "Browser", Description: "Sign in on x.com in a web view."},
		},
		Recommended:     twitter.LoginFlowIDCookies,
		RecommendReason: "Signs in on x.com itself; nothing to copy",
		AdjustLoginStep: adjustXStep,
		AccountName:     xAccountName,
	})
}

func adjustXStep(step *bridgev2.LoginStep) {
	switch {
	case step.StepID == twitter.LoginStepIDCookies && step.CookiesParams != nil:
		step.Instructions = XCookieInstructions
		if step.CookiesParams.UserAgent == "" {
			step.CookiesParams.UserAgent = XCookieUserAgent
		}
		if step.CookiesParams.WaitForURLPattern == "" {
			step.CookiesParams.WaitForURLPattern = XSignedInPattern
		}
	case step.StepID == twitter.LoginStepJuiceboxPIN:
		hint := XPINHint
		if step.UserInputParams != nil && len(step.UserInputParams.Fields) > 0 &&
			strings.HasPrefix(step.UserInputParams.Fields[0].Name, "Create") {
			hint = XPINSetupHint
		}
		if !strings.Contains(step.Instructions, hint) {
			if step.Instructions == "" {
				step.Instructions = hint
			} else {
				step.Instructions += "\n\n" + hint
			}
		}
	}
}

// xAccountName shows an X login by its handle.
func xAccountName(remoteName string) string {
	if strings.HasPrefix(remoteName, "@") {
		return remoteName
	}
	return "@" + remoteName
}

// xDisplaynameTemplate names X users (chat-networks.md "X") plainly, without the connector's
// " (Twitter)" suffix, so name suggestions can match them (people.md), else by their @handle.
const xDisplaynameTemplate = `{{ if .DisplayName }}{{ .DisplayName }}{{ else }}@{{ .Username }}{{ end }}`

func newX(s *Settings) (bridgev2.NetworkConnector, error) {
	connector := &twitter.TwitterConnector{}
	cfg, err := loadDefaults[twitter.Config](connector)
	if err != nil {
		return nil, err
	}
	cfg.DisplaynameTemplate = xDisplaynameTemplate
	cfg.X = true
	cfg.LogRedactedLoginResponses = false
	if err = cfg.PostProcess(); err != nil {
		return nil, err
	}
	return connector, nil
}
