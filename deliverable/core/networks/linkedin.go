//go:build !no_linkedin

package networks

import (
	"context"
	"errors"
	"net/url"
	"strings"

	linkedin "go.mau.fi/mautrix-linkedin/pkg/connector"
	"go.mau.fi/mautrix-linkedin/pkg/linkedingo"
	"go.mau.fi/mautrix-meta/pkg/messagix/useragent"
	"maunium.net/go/mautrix/bridgev2"
)

// LinkedInPasswordHint is added once to the password step: the user chose this flow, and it signs
// in from a non-browser client, which LinkedIn is likelier to challenge (safety.md).
const LinkedInPasswordHint = "LinkedIn may ask you to verify it's you."

// LinkedInCookieUserAgent is the desktop Chrome user agent of LinkedIn's cookie step. LinkedIn's
// mobile sign-in page shows little more than a Google button in a phone's web view
// (chat-networks.md); mautrix-meta keeps this user agent current with each release set.
const LinkedInCookieUserAgent = useragent.UserAgent

func init() {
	register(&Network{
		ID:          "linkedin",
		DisplayName: "LinkedIn",
		New:         newLinkedIn,
		// Cookies first and recommended; email and password often fails (login-and-health.md).
		LoginFlows:      []string{linkedin.FlowIDCookies, linkedin.FlowIDPassword},
		Recommended:     linkedin.FlowIDCookies,
		RecommendReason: "Most reliable",
		// The connector reads only LinkedIn's newer sign-in page, which LinkedIn does not serve to
		// every client; elsewhere it falls back to the web view (chat-networks.md).
		FlowLabels: map[string]bridgev2.LoginFlow{linkedin.FlowIDPassword: {
			Name:        "Email and password (may not work)",
			Description: "LinkedIn often refuses this sign-in; you then continue on linkedin.com",
		}},
		AdjustLoginStep: adjustLinkedInStep,
		OwnHandle:       linkedInOwnHandle,
		PublicHandles:   linkedInPublicHandles,
		// Message requests (requests.md).
		AcceptMessageRequest: LinkedInAcceptMessageRequest,
	})
}

// linkedInOwnHandle reads the account's public profile slug, the <slug> of linkedin.com/in/<slug>,
// with the login's own session: one request to LinkedIn's "me" endpoint, the one the connector
// makes at login. The login ID is the member URN, which no profile link accepts.
func linkedInOwnHandle(ctx context.Context, login *bridgev2.UserLogin) (OwnHandle, error) {
	meta, ok := login.Metadata.(*linkedin.UserLoginMetadata)
	if !ok || meta == nil || meta.Cookies == nil {
		return OwnHandle{}, errors.New("LinkedIn is not logged in")
	}
	c := linkedingo.NewClient(ctx, linkedingo.NewURN(string(login.ID)), meta.Cookies, meta.XLIPageInstance, meta.XLITrack, "", linkedingo.Handlers{})
	if len(meta.BrowserHeaders) > 0 {
		c.SetBrowserHeaders(meta.BrowserHeaders)
	}
	p, err := c.GetCurrentUserProfile(ctx)
	if err != nil {
		return OwnHandle{}, err
	}
	return OwnHandle{Username: linkedInSlug(p.MiniProfile.PublicIdentifier)}, nil
}

// linkedInPublicHandles reads members' public profile slugs with the login's own session, in one
// request to LinkedIn's identity profiles endpoint. A member without a slug is absent.
func linkedInPublicHandles(ctx context.Context, login *bridgev2.UserLogin, userIDs []string) (map[string]string, error) {
	meta, ok := login.Metadata.(*linkedin.UserLoginMetadata)
	if !ok || meta == nil || meta.Cookies == nil {
		return nil, errors.New("LinkedIn is not logged in")
	}
	c := linkedingo.NewClient(ctx, linkedingo.NewURN(string(login.ID)), meta.Cookies, meta.XLIPageInstance, meta.XLITrack, "", linkedingo.Handlers{})
	if len(meta.BrowserHeaders) > 0 {
		c.SetBrowserHeaders(meta.BrowserHeaders)
	}
	urns := make([]linkedingo.URN, len(userIDs))
	for i, id := range userIDs {
		urns[i] = linkedingo.NewURN(id)
	}
	ids, err := c.GetPublicIdentifiers(ctx, urns)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, id := range userIDs {
		if slug := linkedInSlug(ids[id]); slug != "" {
			out[id] = slug
		}
	}
	return out, nil
}

// linkedInSlug keeps a public profile slug: letters, digits, "-" and "_", never a member URN.
func linkedInSlug(s string) string {
	s = strings.TrimSpace(s)
	// A slug with non-ASCII letters can arrive percent-encoded, as in its profile URL.
	if decoded, err := url.PathUnescape(s); err == nil {
		s = decoded
	}
	if s == "" || strings.HasPrefix(s, "ACoA") || strings.HasPrefix(s, "urn:") {
		return ""
	}
	for _, r := range s {
		if !(r == '-' || r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r > 127) {
			return ""
		}
	}
	return s
}

func adjustLinkedInStep(step *bridgev2.LoginStep) {
	switch {
	case step.StepID == linkedin.PasswordLoginStepID:
		if step.Instructions == "" {
			step.Instructions = LinkedInPasswordHint
		} else {
			step.Instructions += " " + LinkedInPasswordHint
		}
	case step.Type == bridgev2.LoginStepTypeCookies && step.CookiesParams != nil:
		if step.CookiesParams.UserAgent == "" {
			step.CookiesParams.UserAgent = LinkedInCookieUserAgent
		}
		for i := range step.CookiesParams.Fields {
			if step.CookiesParams.Fields[i].ID == linkedin.CookieLoginXLITrackField {
				step.CookiesParams.Fields[i].Pattern = LinkedInXLITrackPattern
			}
		}
	}
}

// LinkedInXLITrackPattern only accepts the X-LI-Track header of LinkedIn's signed-in web app. The
// sign-in page sends its own X-LI-Track first, which the connector would replace with a built-in
// default (chat-networks.md); the field fills once the feed's requests send voyager-web's.
const LinkedInXLITrackPattern = `"mpName"\s*:\s*"voyager-web"`

func newLinkedIn(s *Settings) (bridgev2.NetworkConnector, error) {
	connector := &linkedin.LinkedInConnector{}
	cfg, err := loadDefaults[linkedin.Config](connector)
	if err != nil {
		return nil, err
	}
	// Plain names, without the upstream " (LinkedIn)" suffix, so name suggestions can match them
	// (people.md).
	cfg.DisplaynameTemplate = `{{ with .Organization }}{{ . }}{{ else }}{{ .FirstName }}{{ with .LastName }} {{ . }}{{ end }}{{ end }}`
	cfg.LogRedactedLoginResponses = false
	if s != nil && s.LinkedIn.SyncConversations > 0 {
		cfg.Sync.UpdateLimit, cfg.Sync.CreateLimit = s.LinkedIn.SyncConversations, s.LinkedIn.SyncConversations
	}
	if err = cfg.PostProcess(); err != nil {
		return nil, err
	}
	return connector, nil
}
