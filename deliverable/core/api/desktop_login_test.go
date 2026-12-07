package api

import (
	"strings"
	"testing"

	"maunium.net/go/mautrix/bridgev2"
)

func TestMacProviderLoginPolicy(t *testing.T) {
	for _, test := range []struct {
		network string
		flow    string
		want    string
	}{
		{"linkedin", "", "cookies"},
		{"linkedin", "cookies", "cookies"},
		{"linkedin", "password", "password"},
		{"googlechat", "", "paste"},
		{"googlechat", "paste", "paste"},
		{"slack", "", "token"},
		{"slack", "email", "email"},
	} {
		got, err := macLoginFlow(test.network, test.flow)
		if err != nil || got != test.want {
			t.Errorf("%s %q: got %q, %v, want %q", test.network, test.flow, got, err, test.want)
		}
	}
	if _, err := macLoginFlow("googlechat", "cookies"); err == nil {
		t.Fatal("Mac accepted Google's embedded cookie sign-in")
	}
}

func TestMacSlackEmailChallenge(t *testing.T) {
	captcha := &bridgev2.LoginStep{StepID: "fi.mau.slack.login.email_captcha", Type: bridgev2.LoginStepTypeCookies}
	if err := macLoginStepError("slack", captcha); err == nil || !strings.Contains(err.Error(), "Slack requires a CAPTCHA") {
		t.Fatalf("expected specific unsupported Slack challenge error, got %v", err)
	}
	for _, id := range []string{"fi.mau.slack.login.enter_email", "fi.mau.slack.login.enter_auth_token"} {
		if err := macLoginStepError("slack", &bridgev2.LoginStep{StepID: id}); err != nil {
			t.Errorf("supported Slack step %s: %v", id, err)
		}
	}
}
