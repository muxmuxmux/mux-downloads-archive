//go:build !no_instagram

package networks

import (
	"go.mau.fi/mautrix-meta/pkg/igconnector"
	"go.mau.fi/mautrix-meta/pkg/messagix/useragent"
	"maunium.net/go/mautrix/bridgev2"
)

// InstagramUserAgent is the desktop Chrome user agent of Instagram's Browser step, the one
// mautrix-meta's web requests use, so Instagram sees one browser (chat-networks.md "Instagram").
// The connector's cookie step sets none.
const InstagramUserAgent = useragent.UserAgent

func init() {
	register(&Network{
		ID:          "instagram",
		DisplayName: "Instagram",
		New:         newInstagram,
		// Only the browser cookie step; the connector's password flows (an emulated Android app and
		// a non-browser web sign-in) are likelier to meet a checkpoint (safety.md).
		LoginFlows:      []string{igconnector.FlowIDCookies},
		Recommended:     igconnector.FlowIDCookies,
		RecommendReason: "Least likely to be flagged; Instagram's own checks run on its page",
		FlowLabels: map[string]bridgev2.LoginFlow{igconnector.FlowIDCookies: {
			Name:        "Browser",
			Description: "Sign in on instagram.com",
		}},
		AdjustLoginStep: adjustInstagramStep,
	})
}

func adjustInstagramStep(step *bridgev2.LoginStep) {
	if step.Type != bridgev2.LoginStepTypeCookies || step.CookiesParams == nil {
		return
	}
	if step.CookiesParams.UserAgent == "" {
		step.CookiesParams.UserAgent = InstagramUserAgent
	}
}

func newInstagram(s *Settings) (bridgev2.NetworkConnector, error) {
	connector := &igconnector.IGConnector{}
	cfg, err := loadDefaults[igconnector.Config](connector)
	if err != nil {
		return nil, err
	}
	if err = cfg.PostProcess(); err != nil {
		return nil, err
	}
	connector.CustomizationObserver = newMetaCustomization("instagram", s)
	return &instagramConnector{IGConnector: connector}, nil
}

type instagramConnector struct{ *igconnector.IGConnector }

func (c *instagramConnector) GetCapabilities() *bridgev2.NetworkGeneralCapabilities {
	return explicitReadCapabilities(c.IGConnector.GetCapabilities())
}
