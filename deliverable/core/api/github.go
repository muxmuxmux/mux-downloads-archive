package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/graph"
	"most/core/people"
	"most/core/secrets"
	"most/core/sources"
	"most/core/sources/github"
	"most/core/store"
)

// The GitHub source (github.md): each account polls its notifications inbox on the core's shared
// timer. Tokens live in the secret store, never in the database, settings or the log.

type githubHandle struct {
	acc    *github.Account
	cancel context.CancelFunc
	done   chan struct{}
}

// githubRuntime is the core's GitHub state.
type githubRuntime struct {
	pollSettingsMu sync.Mutex
	mu             sync.Mutex
	accounts       map[string]*githubHandle
	foreground     bool
}

// testGitHub, when set by a test before New, points GitHub at a fake server.
var testGitHub struct {
	api, login string
}

const githubClientKey = "github/oauth_client_id"

func githubTokenKey(login string) string { return "github/" + strings.ToLower(login) + "/token" }

// startGitHubAccounts starts every GitHub account found in the store.
func (c *Core) startGitHubAccounts() {
	if err := c.Store.RecoverInterruptedGitHubComments(c.ctx); err != nil {
		c.log.Err(err).Msg("Failed to recover interrupted GitHub comments")
	}
	accounts, err := c.Store.ListAccountsByNetwork(c.ctx, github.Network)
	if err != nil {
		c.log.Err(err).Msg("Failed to list GitHub accounts")
		return
	}
	for _, acc := range accounts {
		tok, err := c.secrets.Get(githubTokenKey(acc.LoginID))
		if err != nil {
			msg := "no saved GitHub token; sign in again"
			if !errors.Is(err, secrets.ErrNotFound) {
				msg = err.Error()
			}
			(*sink)(c).AccountState(c.ctx, acc.ID, sources.StateBadCreds, msg)
			continue
		}
		c.startGitHub(acc.ID, acc.LoginID, tok)
	}
}

// startGitHub (re)starts one account's polling.
func (c *Core) startGitHub(accountID, login, token string) {
	g := &c.github
	g.mu.Lock()
	if g.accounts == nil {
		g.accounts = map[string]*githubHandle{}
	}
	old := g.accounts[accountID]
	delete(g.accounts, accountID)
	fg := g.foreground
	g.mu.Unlock()
	if old != nil {
		old.cancel()
		<-old.done
	}
	ctx, cancel := context.WithCancel(c.ctx)
	g.pollSettingsMu.Lock()
	_, mode, settingsErr := c.githubInboxMode(accountID)
	if settingsErr != nil {
		mode = github.PollOff
		c.log.Warn().Msg("Could not load GitHub inbox sync settings")
	}
	acc := github.New(github.Options{AccountID: accountID, Login: login, Token: token, Store: c.Store, Sink: (*sink)(c), Log: c.log, API: testGitHub.api,
		Polled: c.publishNextTimer, Hold: func() bool { return !c.pollsAllowed() }, PollCadence: mode,
		Avatar: func(_ context.Context, data []byte) (string, error) {
			hash, err := c.blobs.Put(data)
			if err != nil {
				return "", err
			}
			return string(c.blobs.URI(hash)), nil
		},
		PeopleOn: c.githubPeopleOn})
	acc.SetForeground(fg)
	h := &githubHandle{acc: acc, cancel: cancel, done: make(chan struct{})}
	g.mu.Lock()
	g.accounts[accountID] = h
	g.mu.Unlock()
	g.pollSettingsMu.Unlock()
	c.sourcesWG.Add(2)
	people := make(chan struct{})
	go func() {
		defer c.sourcesWG.Done()
		defer close(people)
		// The people pass runs beside the inbox, paced, and only while Graph's source is on
		// (github.md "People from GitHub").
		acc.RunPeople(ctx)
	}()
	go func() {
		defer c.sourcesWG.Done()
		defer close(h.done)
		acc.Run(ctx)
		<-people
	}()
	c.publishNextTimer()
}

func (c *Core) stopGitHub(accountID string) {
	g := &c.github
	g.mu.Lock()
	h := g.accounts[accountID]
	delete(g.accounts, accountID)
	g.mu.Unlock()
	if h != nil {
		h.cancel()
		<-h.done
	}
}

func (c *Core) githubAccounts() []*github.Account {
	g := &c.github
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]*github.Account, 0, len(g.accounts))
	for _, h := range g.accounts {
		out = append(out, h.acc)
	}
	return out
}

// githubAccount returns the running GitHub account a conversation belongs to, or nil.
func (c *Core) githubAccount(conv *store.Conversation) *github.Account {
	if conv == nil || conv.Network != github.Network {
		return nil
	}
	g := &c.github
	g.mu.Lock()
	defer g.mu.Unlock()
	if h := g.accounts[conv.AccountID]; h != nil {
		return h.acc
	}
	return nil
}

// nextGitHubDue is the earliest poll of any GitHub account, for the shared timer (0 when none).
func (c *Core) nextGitHubDue() int64 {
	var next int64
	for _, a := range c.githubAccounts() {
		if d := a.NextDue(); !d.IsZero() && (next == 0 || d.UnixMilli() < next) {
			next = d.UnixMilli()
		}
	}
	return next
}

// runGitHub kicks the accounts whose poll is due; the alarm wakes a sleeping phone for it.
func (c *Core) runGitHub(string) {
	now := time.Now()
	for _, a := range c.githubAccounts() {
		if d := a.NextDue(); !d.IsZero() && !d.After(now.Add(5*time.Second)) {
			a.Kick()
		}
	}
}

// wakeGitHub polls every account after the device woke (github.md "Sync").
func (c *Core) wakeGitHub() {
	for _, a := range c.githubAccounts() {
		a.Kick()
	}
}

// setAppVisible switches GitHub between the on-screen and background cadence, and feeds the nearby
// signal that Only while open features follow (battery.md "Nearby features after leaving the app").
func (c *Core) setAppVisible(on bool) {
	c.github.mu.Lock()
	c.github.foreground = on
	c.github.mu.Unlock()
	for _, a := range c.githubAccounts() {
		a.SetForeground(on)
	}
	c.publishNextTimer()
	// Nearby features follow the app with a grace period (battery.md "Nearby features after
	// leaving the app").
	c.noteAppVisible(on)
	// Own presence follows the app (safety.md "Incognito and presence").
	c.ownPresenceChanged("")
}

// appVisible reports whether the app last said it is on screen.
func (c *Core) appVisible() bool {
	c.github.mu.Lock()
	defer c.github.mu.Unlock()
	return c.github.foreground
}

// ---- network list and login ----

func (c *Core) githubNetworkInfo() *NetworkInfo {
	_, err := c.secrets.Get(githubClientKey)
	hasClient := err == nil
	info := &NetworkInfo{ID: github.Network, DisplayName: "GitHub", Running: true, State: "RUNNING",
		Flows: []LoginFlow{{
			ID: "token", Name: "Personal access token",
			Description: "Paste a classic token with the notifications, repo, read:org and read:user scopes; the sign-in explains how to create one.",
		}, {
			ID: "device", Name: "Sign in with GitHub",
			Description: "Uses an OAuth App you create on GitHub with Device Flow on; the sign-in explains how.",
		}}}
	if hasClient {
		info.Flows[1].Recommended, info.Flows[1].Reason = true, "Fewer steps; your GitHub client is already set up"
	} else {
		info.Flows[0].Recommended, info.Flows[0].Reason = true, "No GitHub app needed"
	}
	return info
}

const githubTokenInstructions = `GitHub's notifications only work with a classic personal access token (fine-grained tokens are refused).
1. On GitHub open Settings → Developer settings → Personal access tokens → Tokens (classic), or github.com/settings/tokens/new.
2. Name it "mux", choose an expiration, and tick the scopes "notifications", "repo" (or "public_repo" for public repositories only), "read:org" and "read:user". The last two let mux read your organizations, teams and private contributions for People from GitHub.
3. Choose Generate token and copy the token (it starts with ghp_).
4. For an organisation with SAML single sign-on, choose Configure SSO next to the token and authorise it.
Paste the token below. It stays on this device; revoke it on the same page any time.`

const githubDeviceInstructions = `mux signs in with an OAuth App that you create on GitHub. You do this once; later sign-ins reuse it.
1. Open github.com/settings/developers → OAuth Apps → New OAuth App.
2. Enter any name ("mux"), homepage https://github.com and callback URL https://github.com (it is not used).
3. Choose Register application, then tick "Enable Device Flow" and save.
4. Copy the Client ID into the field below. No client secret is needed.`

// githubLogin is GitHub sign-in as generic login steps (login-and-health.md).
type githubLogin struct {
	c        *Core
	flow     string // token or device
	clientID string
	code     *github.DeviceCode
}

// tokenStep is the token field. A problem is shown twice: at the top of the instructions and as the
// field's note right above Continue, where the user is looking after tapping it.
func (l *githubLogin) tokenStep(problem string) *bridgev2.LoginStep {
	ins := githubTokenInstructions
	note := "A classic token, starting with ghp_"
	if problem != "" {
		ins = "⚠ " + problem + "\n\n" + ins
		note = "⚠ " + problem
	}
	return &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeUserInput, StepID: "most.github.token", Instructions: ins,
		UserInputParams: &bridgev2.LoginUserInputParams{Fields: []bridgev2.LoginInputDataField{
			{Type: bridgev2.LoginInputFieldTypePassword, ID: "token", Name: "Personal access token", Description: note},
		}}}
}

func (l *githubLogin) clientStep(problem string) *bridgev2.LoginStep {
	ins := githubDeviceInstructions
	if problem != "" {
		ins = problem + "\n\n" + ins
	}
	saved, _ := l.c.secrets.Get(githubClientKey)
	return &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeUserInput, StepID: "most.github.client", Instructions: ins,
		UserInputParams: &bridgev2.LoginUserInputParams{Fields: []bridgev2.LoginInputDataField{
			{Type: bridgev2.LoginInputFieldTypeToken, ID: "client_id", Name: "Client ID", DefaultValue: saved},
		}}}
}

func (l *githubLogin) Start(context.Context) (*bridgev2.LoginStep, error) {
	if l.flow == "device" {
		return l.clientStep(""), nil
	}
	return l.tokenStep(""), nil
}

func (l *githubLogin) Cancel() {}

func (l *githubLogin) SubmitUserInput(ctx context.Context, input map[string]string) (*bridgev2.LoginStep, error) {
	c := l.c
	if l.flow == "device" {
		id := strings.TrimSpace(input["client_id"])
		if id == "" {
			return l.clientStep("Enter the OAuth App's client ID."), nil
		}
		dc, err := github.RequestDeviceCode(ctx, testGitHub.login, id)
		if err != nil {
			return l.clientStep(err.Error()), nil
		}
		if err = c.secrets.Put(githubClientKey, id); err != nil {
			return nil, fmt.Errorf("save the client ID: %w", err)
		}
		l.clientID, l.code = id, dc
		return &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeDisplayAndWait, StepID: "most.github.device",
			Instructions:         "Open " + dc.VerificationURI + ", enter this code and approve mux. Then come back here.",
			DisplayAndWaitParams: &bridgev2.LoginDisplayAndWaitParams{Type: bridgev2.LoginDisplayTypeCode, Data: dc.UserCode}}, nil
	}
	// Pasting often brings spaces, line breaks or quotes along (github.md "Accounts and login").
	tok := github.CleanToken(input["token"])
	step, err := l.finish(ctx, tok)
	if err != nil {
		return l.tokenStep(err.Error()), nil
	}
	return step, nil
}

func (l *githubLogin) Wait(ctx context.Context) (*bridgev2.LoginStep, error) {
	if l.code == nil {
		return nil, errors.New("the sign-in has not started")
	}
	tok, err := github.PollDeviceToken(ctx, testGitHub.login, l.clientID, l.code)
	if err != nil {
		return nil, err
	}
	return l.finish(ctx, tok)
}

// finish verifies a token, saves it and starts the account.
func (l *githubLogin) finish(ctx context.Context, tok string) (*bridgev2.LoginStep, error) {
	c := l.c
	res, err := github.Verify(ctx, testGitHub.api, tok)
	// The outcome, never the token: what GitHub answered, the scopes it listed and why it failed.
	c.log.Info().Str("flow", l.flow).Str("token_kind", res.TokenKind).Int("token_length", len(tok)).Int("status", res.Status).
		Str("scopes", res.Scopes).Str("result", res.Kind).Msg("GitHub token check")
	if err != nil {
		return nil, err
	}
	login, name := res.Login, res.Name
	accountID := github.AccountID(login)
	if err = c.secrets.Put(githubTokenKey(login), tok); err != nil {
		return nil, fmt.Errorf("save the token: %w", err)
	}
	remote := login
	if name != "" {
		remote = name + " (" + login + ")"
	}
	if err = c.Store.UpsertAccount(c.ctx, &store.Account{ID: accountID, Kind: "code", Network: github.Network,
		LoginID: strings.ToLower(login), RemoteName: remote}); err != nil {
		return nil, err
	}
	c.publishAccount(accountID)
	c.startGitHub(accountID, login, tok)
	c.markPeopleDirty()
	c.log.Info().Str("account", accountID).Msg("GitHub account added")
	return &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeComplete, StepID: "most.github.complete",
		Instructions:   "GitHub is connected. Threads from your notifications appear in the hub as they sync.",
		CompleteParams: &bridgev2.LoginCompleteParams{UserLoginID: networkid.UserLoginID(login)}}, nil
}

// removeGitHub stops an account and deletes its token on this device; it never revokes it on GitHub.
func (c *Core) removeGitHub(acc *store.Account) {
	c.stopGitHub(acc.ID)
	_ = c.secrets.Delete(githubTokenKey(acc.LoginID))
}

// ---- threads and actions ----

// GitHubThread is what a GitHub thread's header shows (github.md "Rendering").
type GitHubThread struct {
	Repo        string `json:"repo"`
	Number      int    `json:"number"`
	Type        string `json:"type"`
	Title       string `json:"title"`
	URL         string `json:"html_url"`
	State       string `json:"state"`
	CI          string `json:"ci,omitempty"`
	Reason      string `json:"reason"`
	ReasonLabel string `json:"reason_label"`
	Unread      bool   `json:"unread"`
	Done        bool   `json:"done"`
}

func (c *Core) githubConversation(convID int64) (*store.Conversation, *github.Account, error) {
	conv, err := c.Store.GetConversation(c.ctx, convID)
	if err != nil {
		return nil, nil, err
	}
	acc := c.githubAccount(conv)
	if acc == nil {
		return nil, nil, errors.New("this is not a connected GitHub thread")
	}
	return conv, acc, nil
}

func (c *Core) githubThread(convID int64) (*GitHubThread, error) {
	conv, acc, err := c.githubConversation(convID)
	if err != nil {
		return nil, err
	}
	ts, r, err := acc.Thread(c.ctx, conv)
	if err != nil {
		return nil, err
	}
	url := ts.URL
	if url == "" {
		kind := map[string]string{"issue": "issues", "pull": "pull", "discussion": "discussions"}[r.Type]
		url = fmt.Sprintf("https://github.com/%s/%s/%d", r.FullName(), kind, r.Number)
	}
	return &GitHubThread{Repo: r.FullName(), Number: r.Number, Type: r.Type, Title: ts.Title, URL: url, State: ts.State, CI: ts.CI,
		Reason: ts.Reason, ReasonLabel: github.ReasonLabel(ts.Reason), Unread: ts.Unread, Done: ts.Done}, nil
}

// githubReason is a GitHub conversation's reason label, for notifications.
func (c *Core) githubReason(conv *store.Conversation) string {
	if conv == nil || conv.Network != github.Network {
		return ""
	}
	t, err := c.githubThread(conv.ID)
	if err != nil {
		return ""
	}
	return t.ReasonLabel
}

// sendGitHub posts a reply comment; replyTo is the native ID of the item it quotes.
func (c *Core) sendGitHub(ctx context.Context, conv *store.Conversation, text, replyTo string) (*store.Item, error) {
	var quoted *store.Item
	if replyTo != "" {
		var err error
		quoted, err = c.Store.ItemByNativeID(c.ctx, replyTo)
		if err != nil {
			return nil, err
		}
		if quoted == nil || quoted.ConversationID != conv.ID || quoted.Kind != "github" {
			return nil, errors.New("the GitHub reply target is unavailable")
		}
	}
	var it *store.Item
	var err error
	if acc := c.githubAccount(conv); acc != nil {
		it, err = acc.Reply(ctx, conv, text, quoted)
	} else {
		account, lookupErr := c.Store.GetAccount(c.ctx, conv.AccountID)
		if lookupErr != nil {
			return nil, lookupErr
		}
		if account == nil || account.Network != github.Network || account.LoginID == "" {
			return nil, errors.New("the GitHub account of this thread is unavailable")
		}
		acc := github.New(github.Options{AccountID: account.ID, Login: account.LoginID, Store: c.Store, Sink: (*sink)(c), Log: c.log})
		it, err = acc.RetainOfflineReply(ctx, conv, text, quoted)
	}
	if err == nil {
		c.publishHubChanged()
	}
	return it, err
}

// handleGitHub answers the github.* methods, app.visible and repository members (core-api.md).
func (c *Core) handleGitHub(method string, params json.RawMessage) (any, bool, error) {
	switch method {
	case "app.visible":
		p, err := parse[struct {
			Visible bool `json:"visible"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		c.setAppVisible(p.Visible)
		c.wakeReminderLoop()
		c.mcpSetVisible(p.Visible)
		c.batteryChanged()
		if p.Visible {
			c.requestsOnOpen()
			c.requestStoryRefresh()
		} else {
			// Android may stop a backgrounded app without a shutdown: write pending drafts now
			// (views.md "Drafts").
			c.flushDrafts()
		}
		return map[string]bool{"visible": p.Visible}, true, nil

	case "github.inbox_sync", "github.inbox_sync.set", "github.inbox_sync.now":
		result, err := c.handleGitHubInboxSync(method, params)
		return result, true, err

	case "github.thread":
		p, err := parse[struct {
			ConversationID int64 `json:"conversation_id"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		t, err := c.githubThread(p.ConversationID)
		return t, true, err

	case "github.action":
		// Sent only on the user's tap (github.md "Actions").
		p, err := parse[struct {
			ConversationID int64  `json:"conversation_id"`
			Action         string `json:"action"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		conv, acc, err := c.githubConversation(p.ConversationID)
		if err != nil {
			return nil, true, err
		}
		if err = acc.ThreadAction(c.ctx, conv, p.Action); err != nil {
			return nil, true, err
		}
		c.publishHubChanged()
		t, err := c.githubThread(p.ConversationID)
		return t, true, err

	case "github.react":
		// Sent only on the user's tap.
		p, err := parse[struct {
			ItemID   int64  `json:"item_id"`
			Reaction string `json:"reaction"`
			On       bool   `json:"on"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		it, err := c.Store.GetItem(c.ctx, p.ItemID)
		if err != nil {
			return nil, true, err
		} else if it == nil || it.Kind != "github" {
			return nil, true, errors.New("no such GitHub comment")
		}
		_, acc, err := c.githubConversation(it.ConversationID)
		if err != nil {
			return nil, true, err
		}
		return map[string]bool{"ok": true}, true, acc.React(c.ctx, it, p.Reaction, p.On)

	case "github.team_mentions", "github.set_team_mention":
		// Per-organisation team mentions (github.md "Team mentions"), only on the user's tap.
		p, err := parse[struct {
			AccountID string `json:"account_id"`
			Refresh   bool   `json:"refresh"`
			Org       string `json:"org"`
			Team      string `json:"team"`
			Ignored   bool   `json:"ignored"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		acc := c.githubAccountByID(p.AccountID)
		if acc == nil {
			return nil, true, errors.New("this GitHub account is not signed in")
		}
		if method == "github.set_team_mention" {
			if err = acc.SetTeamMention(c.ctx, p.Org, p.Team, p.Ignored); err != nil {
				return nil, true, err
			}
			c.publishHubChanged()
		}
		tm, err := acc.TeamMentions(c.ctx, p.Refresh)
		return tm, true, err

	case "github.people", "github.people.set", "github.people.sync_now", "github.people.org", "github.people.forget_org":
		// People from GitHub (github.md "People settings"), only on the user's tap.
		p, err := parse[struct {
			AccountID      string  `json:"account_id"`
			Every          *string `json:"every"`
			IncludeMembers *bool   `json:"include_members"`
			Org            string  `json:"org"`
			On             bool    `json:"on"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		acc := c.githubAccountByID(p.AccountID)
		if acc == nil {
			return nil, true, errors.New("this GitHub account is not signed in")
		}
		switch method {
		case "github.people.set":
			err = acc.SetPeople(c.ctx, p.Every, p.IncludeMembers)
		case "github.people.sync_now":
			err = acc.SyncPeopleNow(c.ctx)
		case "github.people.org":
			err = acc.SetOrgOn(c.ctx, p.Org, p.On)
		case "github.people.forget_org":
			err = acc.ForgetOrg(c.ctx, p.Org)
		}
		if err != nil {
			return nil, true, err
		}
		if method != "github.people" {
			c.markPeopleDirty()
			c.graphChanged()
		}
		v, err := acc.People(c.ctx)
		return v, true, err

	case "github.repos":
		p, err := parse[struct {
			AccountID string `json:"account_id"`
			ProfileID string `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		repos, err := c.Store.GitHubRepos(c.ctx, p.AccountID, p.ProfileID)
		return repos, true, err

	case "profiles.set_repo_member":
		p, err := parse[struct {
			ProfileID string `json:"profile_id"`
			AccountID string `json:"account_id"`
			Repo      string `json:"repo"` // owner/name or owner/*
			Member    bool   `json:"member"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		owner, name, ok := strings.Cut(p.Repo, "/")
		if !ok {
			return nil, true, errors.New("a repository is owner/name")
		}
		if err = c.Store.SetRepoMember(c.ctx, p.ProfileID, p.AccountID, owner, name, p.Member); err != nil {
			return nil, true, err
		}
		c.profilesChanged()
		prof, err := c.Store.GetProfile(c.ctx, p.ProfileID)
		return prof, true, err
	}
	return nil, false, nil
}

// removeGitHubSystemIdentities removes, once, the identities earlier versions made of GitHub's own
// addresses and bots (github.md "GitHub addresses are not people"): an identity on any network
// whose address is a GitHub system address, every github identity of a bot, and every system
// address used as a key. Items keep their text and headers; only the link to the identity goes
// (the store sets their sender to none and drops their participant rows). Local only.
func (c *Core) removeGitHubSystemIdentities() {
	const key = "migrated:github_system_identities_v1"
	if done, err := c.Store.Meta(c.ctx, key); err != nil || done != "" {
		return
	}
	ctx := c.ctx
	rows, err := c.Store.DB.QueryContext(ctx, `SELECT id, network, native_id FROM most_identity
		WHERE native_id LIKE '%github.com' OR native_id LIKE '%[bot]'`)
	if err != nil {
		c.log.Warn().Err(err).Msg("Failed to look for GitHub system identities")
		return
	}
	var ids []int64
	for rows.Next() {
		var id int64
		var network, native string
		if err = rows.Scan(&id, &network, &native); err != nil {
			rows.Close()
			return
		}
		if people.IsGitHubSystemAddress(native) || network == github.Network && people.IsGitHubBot(native, "") {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		if err = c.Store.DeleteIdentity(ctx, id); err != nil {
			c.log.Warn().Err(err).Msg("Failed to remove a GitHub system identity")
			return
		}
	}
	keys := 0
	krows, err := c.Store.DB.QueryContext(ctx, `SELECT identity_id, value FROM most_identity_key WHERE type = 'email' AND value LIKE '%github.com'`)
	if err != nil {
		return
	}
	var drop [][2]any
	for krows.Next() {
		var id int64
		var v string
		if krows.Scan(&id, &v) == nil && people.IsGitHubSystemAddress(v) {
			drop = append(drop, [2]any{id, v})
		}
	}
	krows.Close()
	for _, d := range drop {
		if err = c.Store.RemoveIdentityKey(ctx, d[0].(int64), "email", d[1].(string)); err == nil {
			keys++
		}
	}
	if len(ids) > 0 || keys > 0 {
		c.log.Info().Int("identities", len(ids)).Int("keys", keys).Msg("Removed GitHub repository, notification and bot identities")
		c.markPeopleDirty()
	}
	_ = c.Store.SetMeta(ctx, key, "1")
}

// githubPeopleOn reports whether GitHub's people pass may run: Graph and its GitHub people source
// are on (github.md "People from GitHub").
func (c *Core) githubPeopleOn() bool {
	return c.graph != nil && c.graph.State() == graph.StateOn && c.graph.SourceOn(c.ctx, graph.SourceGitHub)
}

// kickGitHubPeople asks every account's people pass to look again (Graph or its source changed).
func (c *Core) kickGitHubPeople() {
	for _, a := range c.githubAccounts() {
		a.KickPeople()
	}
}

// forgetGitHubPeople deletes what the people pass learned on every account (Forget, or Delete
// Graph's data).
func (c *Core) forgetGitHubPeople() error {
	for _, a := range c.githubAccounts() {
		if err := a.ForgetPeople(c.ctx); err != nil {
			return err
		}
	}
	c.markPeopleDirty()
	return nil
}
