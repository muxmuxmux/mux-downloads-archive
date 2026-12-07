//go:build !no_slack

package networks

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	slackgo "github.com/slack-go/slack"
	slack "go.mau.fi/mautrix-slack/pkg/connector"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/directory"
)

func TestSlackDirectoryProfileOnlyUsesNamedFields(t *testing.T) {
	user := slackgo.User{Name: "alex", RealName: "Alex Example", TZ: "America/Toronto", Profile: slackgo.UserProfile{
		Email: "ALEX@example.com", Phone: " (613) 555-0101 ", Title: "Designer", Pronouns: "they/them",
		StatusText: "Do not store this without its expiration", StatusExpiration: 1700000000,
	}}
	facts := slackProfileFacts(user, "Example Studio")
	want := map[string][2]string{
		"contact.name": {"text", "Alex Example"}, "contact.email": {"email", "alex@example.com"},
		"contact.phone": {"phone", "(613) 555-0101"}, "contact.pronouns": {"text", "they/them"},
		"profile.username": {"text", "alex"}, "profile.timezone": {"text", "America/Toronto"},
		"profile.workspace": {"text", "Example Studio"}, "employment.title": {"text", "Designer"},
	}
	for _, fact := range facts {
		if got := [2]string{fact.ValueType, fact.Value}; got != want[fact.Predicate] {
			t.Fatalf("unexpected fact: %+v", fact)
		}
		delete(want, fact.Predicate)
	}
	if len(want) != 0 {
		t.Fatalf("missing facts: %+v", want)
	}
}

func TestSlackRegistered(t *testing.T) {
	n, err := Get("slack")
	if err != nil {
		t.Fatal(err)
	}
	if n.DisplayName != "Slack" || n.NeedsConfig(&Settings{}) != "" {
		t.Errorf("unexpected network: %+v", n)
	}
	connector, err := n.New(&Settings{})
	if err != nil {
		t.Fatal(err)
	}
	sc, ok := connector.(*slack.SlackConnector)
	if !ok {
		t.Fatalf("connector is %T", connector)
	}
	if !sc.Config.MuteChannelsByDefault || sc.Config.DMOnly || sc.Config.Backfill.ConversationCount != -1 {
		t.Errorf("config = %+v", sc.Config)
	}
	user := func(real, display, name string, bot bool) *slack.DisplaynameParams {
		u := &slackgo.User{Name: name, IsBot: bot}
		u.Profile.RealName, u.Profile.DisplayName = real, display
		return &slack.DisplaynameParams{User: u}
	}
	for _, tc := range []struct {
		p    *slack.DisplaynameParams
		want string
	}{
		{user("Nadja Ford", "nadja", "nadja.f", false), "Nadja Ford"},
		{user("", "nadja", "nadja.f", false), "nadja"},
		{user("", "", "nadja.f", false), "nadja.f"},
		{user("", "Deploy Bot", "deploy", true), "Deploy Bot (bot)"},
	} {
		if got := sc.Config.FormatDisplayname(tc.p); got != tc.want {
			t.Errorf("display name = %q, want %q", got, tc.want)
		}
	}
	if slackgo.BrowserUserAgent != SlackUserAgent {
		t.Errorf("connector browser user agent = %q", slackgo.BrowserUserAgent)
	}

	// Browser first, then Email code; the Slack app flow is hidden.
	flows := n.Flows(connector)
	if len(flows) != 2 || flows[0].ID != slack.LoginFlowIDAuthToken || flows[0].Name != "Browser" ||
		flows[1].ID != slack.LoginFlowIDEmail || flows[1].Name != "Email code" {
		t.Errorf("offered flows = %+v", flows)
	}
	if got := connector.GetLoginFlows(); got[1].Name != "Auth token & cookie" {
		t.Errorf("renaming changed the connector's own flows: %+v", got)
	}
	if !n.OffersFlow(slack.LoginFlowIDAuthToken) || !n.OffersFlow(slack.LoginFlowIDEmail) || n.OffersFlow(slack.LoginFlowIDApp) {
		t.Error("OffersFlow disagrees with LoginFlows")
	}

	// The connector's own Browser step: a desktop user agent, the workspace-aware token script and
	// only its source for the token; the d cookie is read as before. Starting it makes no request.
	proc, err := connector.CreateLogin(context.Background(), nil, slack.LoginFlowIDAuthToken)
	if err != nil {
		t.Fatal(err)
	}
	step, err := proc.Start(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	n.AdjustLoginStep(step)
	p := step.CookiesParams
	if step.Type != bridgev2.LoginStepTypeCookies || p == nil || !strings.Contains(p.URL, "slack.com/signin") {
		t.Fatalf("browser step = %+v", step)
	}
	ua := p.UserAgent
	if ua != SlackUserAgent || !strings.Contains(ua, "Chrome/") || strings.Contains(ua, "Mobile") || strings.Contains(ua, "Android") {
		t.Errorf("browser step user agent = %q", ua)
	}
	if p.ExtractJS != SlackDOMReady(SlackTokenExtractJS) || !strings.Contains(p.ExtractJS, "lastActiveTeamId") {
		t.Errorf("browser step extract_js is not most's")
	}
	fields := map[string]bridgev2.LoginCookieField{}
	for _, f := range p.Fields {
		fields[f.ID] = f
	}
	tok, cookie := fields["auth_token"], fields["cookie_token"]
	if len(p.Fields) != 2 || !tok.Required || !cookie.Required {
		t.Fatalf("browser step fields = %+v", p.Fields)
	}
	if len(tok.Sources) != 1 || tok.Sources[0].Type != bridgev2.LoginCookieTypeSpecial || tok.Pattern != `^xoxc-.+$` {
		t.Errorf("token field = %+v", tok)
	}
	if len(cookie.Sources) != 1 || cookie.Sources[0].Type != bridgev2.LoginCookieTypeCookie || cookie.Sources[0].Name != "d" ||
		cookie.Sources[0].CookieDomain != "slack.com" {
		t.Errorf("cookie field = %+v", cookie)
	}

	// The Email code flow's first step is most's own form and stays as the connector wrote it.
	proc, err = connector.CreateLogin(context.Background(), nil, slack.LoginFlowIDEmail)
	if err != nil {
		t.Fatal(err)
	}
	email, err := proc.Start(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	before := email.Instructions
	n.AdjustLoginStep(email)
	if email.Type != bridgev2.LoginStepTypeUserInput || email.StepID != slack.LoginStepIDEmail || email.Instructions != before {
		t.Errorf("email step = %+v", email)
	}

	// The emailed code has letters, so it is a text field; the workspace's two-factor code stays
	// numeric.
	code := &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeUserInput, StepID: slack.LoginStepIDEmailCode, UserInputParams: &bridgev2.LoginUserInputParams{
		Fields: []bridgev2.LoginInputDataField{{Type: bridgev2.LoginInputFieldType2FACode, ID: "code"}},
	}}
	n.AdjustLoginStep(code)
	if f := code.UserInputParams.Fields[0]; f.Type != bridgev2.LoginInputFieldTypeToken || f.ID != "code" {
		t.Errorf("email code field = %+v", f)
	}
	twoFactor := &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeUserInput, StepID: slack.LoginStepIDTwoFactor, UserInputParams: &bridgev2.LoginUserInputParams{
		Fields: []bridgev2.LoginInputDataField{{Type: bridgev2.LoginInputFieldType2FACode, ID: "two_factor_code"}},
	}}
	n.AdjustLoginStep(twoFactor)
	if f := twoFactor.UserInputParams.Fields[0]; f.Type != bridgev2.LoginInputFieldType2FACode {
		t.Errorf("two-factor field = %+v", f)
	}

	// A CAPTCHA cookie step gets the user agent but keeps its own script and source.
	captcha := &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeCookies, StepID: slack.LoginStepIDEmailCaptcha, CookiesParams: &bridgev2.LoginCookiesParams{
		URL: "https://slack.com/signin", ExtractJS: "captcha()",
		Fields: []bridgev2.LoginCookieField{{ID: "captcha_token", Required: true, Sources: []bridgev2.LoginCookieFieldSource{{Type: bridgev2.LoginCookieTypeSpecial, Name: "captcha_token"}}}},
	}}
	n.AdjustLoginStep(captcha)
	if captcha.CookiesParams.UserAgent != SlackUserAgent || captcha.CookiesParams.ExtractJS != SlackDOMReady("captcha()") {
		t.Errorf("captcha step = %+v", captcha.CookiesParams)
	}

	for in, want := range map[string]string{
		"Acme - nadja@acme.com":     "Acme",
		"Acme - Design - nadja@x.y": "Acme - Design",
		"Acme - ":                   "Acme",
		"Acme":                      "Acme",
		"":                          "",
	} {
		if got := n.AccountNameOf(in); got != want {
			t.Errorf("account name of %q = %q, want %q", in, got, want)
		}
	}

	pos := map[string]int{}
	for i, id := range IDs() {
		pos[id] = i
	}
	if l, ok := pos["linkedin"]; ok && pos["slack"] < l {
		t.Errorf("slack listed before LinkedIn: %v", IDs())
	}
}

// TestSlackMembers pages a workspace's members from a local fake of Slack's users.list: bots,
// deleted users and the user themselves are left out, emails become keys, and a rate-limit answer
// carries Slack's wait.
func TestSlackMembers(t *testing.T) {
	limited := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if limited {
			w.Header().Set("Retry-After", "30")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_ = r.ParseForm()
		w.Header().Set("Content-Type", "application/json")
		if cursor := r.Form.Get("cursor"); cursor == "" || cursor == "safety-cap" {
			_, _ = w.Write([]byte(`{"ok":true,"members":[
				{"id":"U1","name":"eve","real_name":"Eve Ford","profile":{"email":"Eve@Acme.com","title":"CTO"}},
				{"id":"U0","name":"me","real_name":"Me"},
				{"id":"B1","name":"bot","is_bot":true},
				{"id":"U9","name":"gone","deleted":true}],
				"response_metadata":{"next_cursor":"c2"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"members":[{"id":"U2","name":"nadja","profile":{"display_name":"Nadja"}}],"response_metadata":{"next_cursor":""}}`))
	}))
	defer srv.Close()
	sc := &slack.SlackClient{Client: slackgo.New("xoxc-test", slackgo.OptionAPIURL(srv.URL+"/")), TeamID: "T1", UserID: "U0"}
	login := &bridgev2.UserLogin{Client: sc}
	page, err := slackMembers(context.Background(), login, "", 200)
	if err != nil || page.Completion != directory.PageContinues || len(page.Entries) != 1 {
		t.Fatalf("page 1: %+v %v", page, err)
	}
	e := page.Entries[0]
	if e.NativeID != "t1-u1" || e.Name != "Eve Ford" || len(e.Keys) != 1 || e.Keys[0][1] != "eve@acme.com" || e.Extra["title"] != "CTO" || e.Relation != "member" {
		t.Errorf("entry: %+v", e)
	}
	page, err = slackMembers(context.Background(), login, page.Next, 200)
	if err != nil || page.Completion != directory.PageComplete || len(page.Entries) != 1 || page.Entries[0].Name != "Nadja" {
		t.Fatalf("page 2: %+v %v", page, err)
	}
	page, err = slackMembers(context.Background(), login, "1999|safety-cap", 200)
	if err != nil || page.Completion != directory.PageCapped || len(page.Entries) != 1 {
		t.Fatalf("safety cap must keep observations without claiming exhaustion: %+v %v", page, err)
	}
	limited = true
	_, err = slackMembers(context.Background(), login, "", 200)
	var rl *directory.RateLimitError
	if !errors.As(err, &rl) || rl.Wait != 30*time.Second {
		t.Errorf("rate limit: %v", err)
	}
}

func TestSlackStatusReadsOnlyVerifiedDirectPeer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/conversations.info":
			if r.Form.Get("channel") == "D1" {
				_, _ = w.Write([]byte(`{"ok":true,"channel":{"id":"D1","is_im":true,"user":"U1"}}`))
			} else {
				_, _ = w.Write([]byte(`{"ok":true,"channel":{"id":"C1","is_channel":true}}`))
			}
		case "/users.profile.get":
			if r.Form.Get("user") != "U1" {
				t.Errorf("profile requested for %q", r.Form.Get("user"))
			}
			_, _ = w.Write([]byte(`{"ok":true,"profile":{"status_text":"Out for lunch","status_emoji":":fork_and_knife:","status_expiration":1795700000}}`))
		default:
			t.Errorf("unexpected endpoint %s", r.URL.Path)
			http.Error(w, "unexpected endpoint", http.StatusBadRequest)
		}
	}))
	defer srv.Close()
	login := &bridgev2.UserLogin{Client: &slack.SlackClient{
		Client: slackgo.New("xoxc-fixture", slackgo.OptionAPIURL(srv.URL+"/")), TeamID: "T1", UserID: "U0",
	}}
	got, err := slackFetchStatus(context.Background(), login, "T1-D1")
	if err != nil || got.NativeID != "t1-u1" || got.Text != ":fork_and_knife: Out for lunch" || got.Expires.Unix() != 1795700000 {
		t.Fatalf("snapshot = %+v, %v", got, err)
	}
	for _, portal := range []networkid.PortalID{"T2-D1", "T1-C1"} {
		if _, err := slackFetchStatus(context.Background(), login, portal); err == nil {
			t.Fatalf("accepted %s", portal)
		}
	}
}
