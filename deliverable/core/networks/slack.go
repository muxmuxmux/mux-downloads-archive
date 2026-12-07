//go:build !no_slack

package networks

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	slackgo "github.com/slack-go/slack"
	"go.mau.fi/mautrix-meta/pkg/messagix/useragent"
	slack "go.mau.fi/mautrix-slack/pkg/connector"
	"go.mau.fi/mautrix-slack/pkg/slackid"
	"gopkg.in/yaml.v3"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/directory"
	"most/core/knowledge"
	"most/core/people"
)

// SlackUserAgent is the desktop Chrome user agent of Slack's cookie steps and of the connector's
// requests with a browser session, so Slack sees one browser (chat-networks.md "Slack"). Slack's
// web client does not run in a phone browser. mautrix-meta keeps this user agent current.
const SlackUserAgent = useragent.UserAgent

// SlackTokenExtractJS reads the xoxc- token of the workspace the Slack web client has open: the
// team ID in the page's /client/<team> address, else Slack's last active team, else the only one,
// from the web client's localConfig_v2, else from a page's boot_data. The connector's own script
// takes the first team in local storage, which is the wrong one when the web view is already signed
// in to another workspace (chat-networks.md "Several workspaces").
//
// When Slack offers the desktop app instead (/ssb/redirect, "Launching <workspace>"), it continues in
// the browser: it follows the page's "use Slack in your browser" link, else opens
// app.slack.com/client/<team> with the team ID found in the page, else app.slack.com/client.
// Every DOM access is null-safe, so it never fails on a page that is still loading.
const SlackTokenExtractJS = `
new Promise(resolve => {
	let opened = false
	let redirectTicks = 0
	const teamPattern = /^[TE][A-Z0-9]{4,}$/
	function go(target) {
		opened = true
		location.href = new URL(target, location.href).href
	}
	function continueInBrowser() {
		if (opened || !/(^|\.)slack\.com$/.test(location.host)) {
			return
		}
		const onRedirect = /^\/ssb\/redirect/.test(location.pathname)
		const marked = document?.querySelector?.(".p-ssb_redirect__body")?.querySelector?.(".c-link")
		if (!marked && !onRedirect) {
			return
		}
		const links = Array.from(document?.querySelectorAll?.("a") || [])
		const link = marked
			|| links.find(a => /\/client\/[TE][A-Z0-9]+/.test(a?.getAttribute?.("href") || ""))
			|| links.find(a => /browser/i.test(a?.textContent || ""))
		const href = link?.getAttribute?.("href") || ""
		if (href && !/^(#|javascript:|slack:)/i.test(href)) {
			go(href)
			return
		}
		if (link?.click && redirectTicks === 0) {
			link.click()
		}
		// Give the page's own link a few seconds, then open the web client directly.
		if (++redirectTicks < 4) {
			return
		}
		const params = new URLSearchParams(location.search || "")
		const html = document?.documentElement?.innerHTML || ""
		const team = [params.get("team"), params.get("team_id"),
			html.match(/"team_id"\s*:\s*"([TE][A-Z0-9]+)"/)?.[1],
			html.match(/app\.slack\.com\/client\/([TE][A-Z0-9]+)/)?.[1]]
			.find(id => id && teamPattern.test(id))
		go(team ? "https://app.slack.com/client/" + team : "https://app.slack.com/client")
	}
	function findToken() {
		const fromURL = (location.pathname || "").match(/^\/client\/([TE][A-Z0-9]+)/)?.[1]
		let config = null
		try {
			config = JSON.parse(window.localStorage?.localConfig_v2 || "null")
		} catch (e) {
		}
		const teams = config?.teams
		if (teams) {
			const ids = Object.keys(teams)
			const id = [fromURL, ids.length === 1 ? ids[0] : null, config.lastActiveTeamId]
				.find(id => id && teams[id]?.token?.startsWith?.("xoxc-"))
			if (id) {
				return teams[id].token
			}
		}
		const boot = window.boot_data
		const token = boot?.api_token
		if (typeof token === "string" && token.startsWith("xoxc-") && (!fromURL || !boot.team_id || boot.team_id === fromURL)) {
			return token
		}
		return null
	}
	const timer = window.setInterval(() => {
		try {
			continueInBrowser()
			const token = findToken()
			if (token) {
				window.clearInterval(timer)
				resolve({ auth_token: token })
			}
		} catch (e) {
			// A page still loading; try again on the next tick.
		}
	}, 1000)
})
`

// SlackDOMReady wraps a step's extract_js so it runs only once the page has a head and a body.
// The web view injects it at document start, where the connector's CAPTCHA script, which appends
// to document.head and document.body, would fail with "Cannot read properties of null".
func SlackDOMReady(js string) string {
	if strings.TrimSpace(js) == "" || strings.HasPrefix(js, slackDOMReadyPrefix) {
		return js
	}
	return slackDOMReadyPrefix + js + "\n))"
}

const slackDOMReadyPrefix = `new Promise(function (ready) {
	function check() {
		if (document.head && document.body) {
			ready()
			return true
		}
		return false
	}
	if (!check()) {
		document.addEventListener("DOMContentLoaded", check)
		window.addEventListener("load", check)
	}
}).then(() => (
`

func init() {
	register(&Network{
		ID:          "slack",
		DisplayName: "Slack",
		New:         newSlack,
		// The Slack app flow needs a Slack app, a cloud resource most never creates (safety.md).
		LoginFlows: []string{slack.LoginFlowIDAuthToken, slack.LoginFlowIDEmail},
		FlowNames: map[string]string{
			slack.LoginFlowIDAuthToken: "Browser",
			slack.LoginFlowIDEmail:     "Email code",
		},
		Recommended:       slack.LoginFlowIDAuthToken,
		RecommendReason:   "Works with every workspace's sign-in",
		AdjustLoginStep:   adjustSlackStep,
		AccountName:       slackWorkspaceName,
		Directory:         slackMembers,
		FetchProfileAbout: slackFetchStatus,
	})
}

// slackMaxMembers caps a workspace's directory pass; everyone else is found by live search
// (directory.md "Directory sources").
const slackMaxMembers = 2000

// slackMembers reads one page of the workspace's members through Slack's users.list, with the
// connector's own session. The cursor is "<members so far>|<Slack cursor>".
func slackMembers(ctx context.Context, login *bridgev2.UserLogin, cursor string, size int) (directory.Page, error) {
	sc, ok := login.Client.(*slack.SlackClient)
	if !ok || sc.Client == nil {
		return directory.Page{}, directory.ErrAuth
	}
	seen := 0
	slackCursor := ""
	if n, c, found := strings.Cut(cursor, "|"); found {
		seen, _ = strconv.Atoi(n)
		slackCursor = c
	}
	if seen >= slackMaxMembers {
		return directory.Page{Completion: directory.PageCapped}, nil
	}
	if size <= 0 || size > 200 {
		size = 200
	}
	p := sc.Client.GetUsersPaginated(slackgo.GetUsersOptionLimit(size), slackgo.GetUsersOptionCursor(slackCursor), slackgo.GetUsersOptionTeamID(sc.TeamID))
	p, err := p.Next(ctx)
	if err != nil && !p.Done(err) {
		var rl *slackgo.RateLimitedError
		if errors.As(err, &rl) {
			return directory.Page{}, &directory.RateLimitError{Wait: rl.RetryAfter, Err: err}
		}
		return directory.Page{}, directory.Classify(err)
	}
	out := make([]directory.Entry, 0, len(p.Users))
	workspace := ""
	if sc.BootResp != nil {
		workspace = sc.BootResp.Team.TeamInfo.Name
	}
	malformed := false
	for _, u := range p.Users {
		if u.ID == "" {
			malformed = true
			continue
		}
		if u.Deleted || u.IsBot || u.IsAppUser || u.ID == sc.UserID || u.ID == "USLACKBOT" {
			continue
		}
		e := directory.Entry{UserID: string(slackid.MakeUserID(sc.TeamID, u.ID))}
		e.Network = "slack"
		e.NativeID = e.UserID
		e.Name = u.RealName
		if e.Name == "" {
			e.Name = u.Profile.DisplayName
		}
		if e.Name == "" {
			e.Name = u.Name
		}
		e.Relation = "member"
		e.Extra = map[string]string{"handle": u.Name, "title": u.Profile.Title}
		if email := strings.ToLower(strings.TrimSpace(u.Profile.Email)); email != "" {
			e.Keys = [][2]string{{"email", email}}
		}
		e.ProfileFacts = slackProfileFacts(u, workspace)
		out = append(out, e)
	}
	page := directory.Page{Entries: out}
	remaining := slackMaxMembers - seen
	switch {
	case len(out) > remaining:
		page.Entries = out[:remaining]
		page.Completion = directory.PageCapped
	case malformed || (p.Cursor != "" && p.Cursor == slackCursor):
		page.Completion = directory.PagePartial
	case p.Cursor == "":
		page.Completion = directory.PageComplete
	case len(out) == remaining:
		page.Completion = directory.PageCapped
	default:
		page.Next = strconv.Itoa(seen+len(out)) + "|" + p.Cursor
	}
	return page, nil
}

func slackProfileFacts(user slackgo.User, workspace string) []knowledge.Fact {
	var facts []knowledge.Fact
	for _, field := range []knowledge.Fact{
		{Predicate: "contact.name", ValueType: "text", Value: user.RealName},
		{Predicate: "contact.email", ValueType: "email", Value: people.NormalizeEmail(user.Profile.Email)},
		{Predicate: "contact.pronouns", ValueType: "text", Value: user.Profile.Pronouns},
		{Predicate: "contact.phone", ValueType: "phone", Value: user.Profile.Phone},
		{Predicate: "profile.username", ValueType: "text", Value: user.Name},
		{Predicate: "profile.timezone", ValueType: "text", Value: user.TZ},
		{Predicate: "profile.workspace", ValueType: "text", Value: workspace},
		{Predicate: "employment.title", ValueType: "text", Value: user.Profile.Title},
	} {
		field.Value = strings.TrimSpace(field.Value)
		if field.Value != "" && len(field.Value) <= 1024 && utf8.ValidString(field.Value) && !strings.ContainsRune(field.Value, '\x00') {
			facts = append(facts, field)
		}
	}
	return facts
}

func adjustSlackStep(step *bridgev2.LoginStep) {
	// Slack's emailed code has letters ("ABC-123"); a 2FA code field would get a number keyboard.
	if step.StepID == slack.LoginStepIDEmailCode && step.UserInputParams != nil {
		for i := range step.UserInputParams.Fields {
			if f := &step.UserInputParams.Fields[i]; f.Type == bridgev2.LoginInputFieldType2FACode {
				f.Type = bridgev2.LoginInputFieldTypeToken
			}
		}
	}
	if step.Type != bridgev2.LoginStepTypeCookies || step.CookiesParams == nil {
		return
	}
	p := step.CookiesParams
	if p.UserAgent == "" {
		p.UserAgent = SlackUserAgent
	}
	for i := range p.Fields {
		f := &p.Fields[i]
		if f.ID != "auth_token" {
			continue
		}
		// Only the workspace-aware script: a request body may carry the token of another signed-in
		// workspace the web client polls in the background.
		var sources []bridgev2.LoginCookieFieldSource
		for _, src := range f.Sources {
			if src.Type == bridgev2.LoginCookieTypeSpecial {
				sources = append(sources, src)
			}
		}
		if len(sources) > 0 {
			f.Sources = sources
			p.ExtractJS = SlackTokenExtractJS
		}
	}
	p.ExtractJS = SlackDOMReady(p.ExtractJS)
}

// slackWorkspaceName drops the " - <email>" the connector appends to a login's name, leaving the
// workspace's name (login-and-health.md "Several accounts per network").
func slackWorkspaceName(remoteName string) string {
	if i := strings.LastIndex(remoteName, " - "); i > 0 {
		return strings.TrimSpace(remoteName[:i])
	}
	return remoteName
}

// slackOverrides are most's changes to the connector's default config:
//   - real names first, so name suggestions can match them (people.md); Slack's display name is
//     often a nickname;
//   - channels start muted, like Slack's default of notifying for DMs and mentions only
//     (chat-networks.md "Slack");
//   - chat sync takes the web client's own boot list and fetches nothing separately.
const slackOverrides = `
displayname_template: '{{or .Profile.RealName .Profile.DisplayName .Name}}{{if .IsBot}} (bot){{end}}'
mute_channels_by_default: true
workspace_avatar_in_rooms: true
dm_only: false
backfill:
    conversation_count: -1
`

func newSlack(s *Settings) (bridgev2.NetworkConnector, error) {
	connector := &slack.SlackConnector{}
	cfg, err := loadDefaults[slack.Config](connector)
	if err != nil {
		return nil, err
	}
	// most's settings, applied as YAML because the connector parses its templates while reading it.
	if err = yaml.Unmarshal([]byte(slackOverrides), cfg); err != nil {
		return nil, err
	}
	if s != nil && s.Slack.UnmuteChannels {
		cfg.MuteChannelsByDefault = false
	}
	if s != nil && s.ProfileAbout != nil {
		connector.OnRTMUserStatus = func(ctx context.Context, client *slack.SlackClient, user slackgo.User, eventTS string) {
			if ctx.Err() == nil {
				publishSlackStatus(s.ProfileAbout, client, user, eventTS, time.Now())
			}
		}
	}
	slackgo.BrowserUserAgent = SlackUserAgent
	return connector, nil
}

func publishSlackStatus(publish func(ProfileAboutEvent), client *slack.SlackClient, user slackgo.User, eventTS string, now time.Time) {
	if client.TeamID == "" || client.UserID == "" || user.ID == "" || user.ID == client.UserID ||
		(user.TeamID != "" && user.TeamID != client.TeamID) || user.IsBot || user.Deleted {
		return
	}
	updated := now
	if eventTS != "" {
		seconds, err := strconv.ParseFloat(eventTS, 64)
		if err != nil || !(seconds > 0 && seconds <= float64(now.UnixMilli())/1000) {
			return
		}
		updated = time.UnixMilli(int64(seconds * 1000))
	}
	snapshot := slackStatusSnapshot(client.TeamID, user.ID, &user.Profile)
	publish(ProfileAboutEvent{Network: "slack", Login: client.UserLogin, NativeIDs: []string{snapshot.NativeID},
		Text: snapshot.Text, Updated: updated, Expires: snapshot.Expires})
}

func slackFetchStatus(ctx context.Context, login *bridgev2.UserLogin, portalID networkid.PortalID) (ProfileAboutSnapshot, error) {
	client, ok := login.Client.(*slack.SlackClient)
	team, channel := slackid.ParsePortalID(portalID)
	if !ok || client.Client == nil || team == "" || team != client.TeamID || channel == "" {
		return ProfileAboutSnapshot{}, errors.New("this Slack conversation is unavailable")
	}
	room, err := client.Client.GetConversationInfoContext(ctx, &slackgo.GetConversationInfoInput{ChannelID: channel})
	if err != nil {
		return ProfileAboutSnapshot{}, err
	}
	if room == nil || room.ID != channel || !room.IsIM || room.IsMpIM || room.User == "" || room.User == client.UserID {
		return ProfileAboutSnapshot{}, errors.New("this Slack conversation has no verified direct peer")
	}
	profile, err := client.Client.GetUserProfileContext(ctx, &slackgo.GetUserProfileParameters{UserID: room.User})
	if err != nil {
		return ProfileAboutSnapshot{}, err
	}
	if profile == nil {
		return ProfileAboutSnapshot{}, errors.New("Slack did not return a profile")
	}
	return slackStatusSnapshot(team, room.User, profile), nil
}

func slackStatusSnapshot(team, user string, profile *slackgo.UserProfile) ProfileAboutSnapshot {
	snapshot := ProfileAboutSnapshot{NativeID: string(slackid.MakeUserID(team, user))}
	emoji := strings.TrimSpace(profile.StatusEmoji)
	if emoji == ":speech_balloon:" {
		emoji = ""
	}
	snapshot.Text = strings.TrimSpace(emoji + " " + strings.TrimSpace(profile.StatusText))
	if profile.StatusExpiration > 0 {
		snapshot.Expires = time.Unix(int64(profile.StatusExpiration), 0)
	}
	return snapshot
}
