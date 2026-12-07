package api

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"most/core/sources/github"
	"most/core/sources/github/githubtest"
	"most/core/store"
)

// TestGitHubLoginSyncAndActions signs in with a token against a fake GitHub, waits for a thread to
// reach the hub, then replies, reacts, marks done, puts its repository in a profile, and checks that
// the token stays in the secret store only.
func TestGitHubLoginSyncAndActions(t *testing.T) {
	const tok = "ghp_fake0000000000000000000000000000000"
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	gh := githubtest.New(tok)
	defer gh.Close()
	past := time.Now().Add(-2 * time.Hour)
	issue := gh.Add(&githubtest.Thread{Repo: "initech/api", Number: 12, Type: "Issue", Title: "Login loops", User: "nadja",
		Body: "It **loops**", Created: past, Reason: "review_requested", Unread: true, Updated: past})
	testGitHub.api, testGitHub.login = gh.URL, gh.URL
	t.Cleanup(func() { testGitHub.api, testGitHub.login = "", "" })
	dir := t.TempDir()
	core, err := New(Config{DataDir: dir, LogLevel: "debug", Networks: []string{"none"}})
	if err != nil {
		t.Fatal(err)
	}
	raw := func(method string, params any) Response {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"method": method, "params": params})
		var resp Response
		if err := json.Unmarshal(core.Call(b), &resp); err != nil {
			t.Fatal(err)
		}
		return resp
	}
	nets, _ := json.Marshal(raw("networks.list", nil).Result)
	if !strings.Contains(string(nets), `"id":"github"`) {
		t.Fatalf("GitHub is not offered: %s", nets)
	}
	start := call(t, core, "login.start", map[string]string{"network": "github", "flow_id": "token"})
	var s LoginStepResponse
	_ = json.Unmarshal(start, &s)
	if !strings.Contains(s.Step.Instructions, "Tokens (classic)") {
		t.Fatalf("instructions: %q", s.Step.Instructions)
	}
	// A fine-grained token is refused before any request.
	res := call(t, core, "login.submit", map[string]any{"login_id": s.LoginID, "step_id": "most.github.token", "input": map[string]string{"token": "github_pat_x"}})
	_ = json.Unmarshal(res, &s)
	if s.Done || !strings.Contains(s.Step.Instructions, "fine-grained") {
		t.Fatalf("fine-grained token: %q", s.Step.Instructions)
	}
	res = call(t, core, "login.submit", map[string]any{"login_id": s.LoginID, "step_id": "most.github.token", "input": map[string]string{"token": tok}})
	_ = json.Unmarshal(res, &s)
	if !s.Done {
		t.Fatalf("login did not complete: %s", res)
	}

	var convID int64
	deadline := time.Now().Add(10 * time.Second)
	for convID == 0 && time.Now().Before(deadline) {
		_ = core.Store.DB.QueryRow(`SELECT c.id FROM most_conversation c JOIN most_item it ON it.conversation_id = c.id WHERE c.kind = 'thread'`).Scan(&convID)
		time.Sleep(30 * time.Millisecond)
	}
	if convID == 0 {
		t.Fatal("the GitHub thread did not sync")
	}
	var hub []*store.Thread
	_ = json.Unmarshal(call(t, core, "hub.threads", map[string]any{"repos": []string{"repo:github:matus/initech/*"}}), &hub)
	if len(hub) != 1 || hub[0].Title != "initech/api#12 Login loops" || len(hub[0].GitHubRepos) != 1 {
		t.Fatalf("hub = %+v", hub)
	}
	// The row carries GitHub's reason label for its chip (views.md "Hub list").
	if hub[0].GitHubReason != "Review" {
		t.Errorf("github_reason = %q", hub[0].GitHubReason)
	}
	var thread GitHubThread
	_ = json.Unmarshal(call(t, core, "github.thread", map[string]any{"conversation_id": convID}), &thread)
	if thread.ReasonLabel != "Review" || thread.State != "open" || thread.Repo != "initech/api" {
		t.Fatalf("thread = %+v", thread)
	}
	var feats Features
	_ = json.Unmarshal(call(t, core, "channel.features", map[string]any{"conversation_id": convID}), &feats)
	if !feats.Reply || !feats.React || len(feats.AllowedReactions) != 8 {
		t.Fatalf("features = %+v", feats)
	}

	// Reply quoting the opening post, then react to it.
	var opening int64
	_ = core.Store.DB.QueryRow(`SELECT id FROM most_item WHERE conversation_id = ? ORDER BY ts LIMIT 1`, convID).Scan(&opening)
	it, _ := core.Store.GetItem(core.ctx, opening)
	call(t, core, "channel.send", map[string]any{"conversation_id": convID, "text": "On it", "reply_to": it.NativeID})
	if last := issue.Comments[len(issue.Comments)-1].Body; last != "> @nadja wrote:\n> It **loops**\n\nOn it" {
		t.Fatalf("posted %q", last)
	}
	call(t, core, "github.react", map[string]any{"item_id": opening, "reaction": "+1", "on": true})
	if gh.Count("POST /repos/initech/api/issues/12/reactions") != 1 {
		t.Fatal("reaction did not reach GitHub")
	}

	// Opening the thread marks it read on GitHub.
	call(t, core, "channel.mark_read", map[string]any{"conversation_id": convID})
	deadline = time.Now().Add(5 * time.Second)
	for gh.Count("PATCH /notifications/threads/") == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if gh.Count("PATCH /notifications/threads/") != 1 {
		t.Fatal("not marked read on GitHub")
	}

	// A profile claims the repository.
	var prof store.Profile
	_ = json.Unmarshal(call(t, core, "profiles.create", map[string]any{"name": "Work", "icon": "briefcase", "color": "blue"}), &prof)
	call(t, core, "profiles.set_repo_member", map[string]any{"profile_id": prof.ID, "account_id": "github:matus", "repo": "initech/*", "member": true})
	for _, profileID := range []string{prof.ID, store.GlobalProfile} {
		var conversation store.Conversation
		_ = json.Unmarshal(call(t, core, "conversation.get", map[string]any{
			"conversation_id": convID, "profile_id": profileID,
		}), &conversation)
		var participants []store.AvatarMember
		if err := json.Unmarshal(call(t, core, "conversation.participants", map[string]any{
			"conversation_id": convID, "profile_id": profileID,
		}), &participants); err != nil {
			t.Fatal(err)
		}
		if len(participants) != len(conversation.AvatarMembers) {
			t.Fatalf("thread participants escaped the active profile: %+v", participants)
		}
		if profileID == prof.ID {
			if members := conversation.AvatarMembers; len(members) != 1 || !strings.EqualFold(members[0].Name, "nadja") {
				t.Fatalf("GitHub header members in the repository profile: %+v", members)
			}
		} else if len(conversation.AvatarMembers) != 0 {
			t.Fatal("GitHub header exposed contributors outside the active profile")
		}
	}

	var repos []store.RepoInfo
	_ = json.Unmarshal(call(t, core, "github.repos", map[string]any{"profile_id": prof.ID}), &repos)
	if len(repos) != 1 || repos[0].Repo != "initech/api" {
		t.Fatalf("repos = %+v", repos)
	}

	// Team mentions: the user's teams per organisation, and the organisation's switch.
	gh.Lock(func() { gh.Teams = []string{"initech/example-team"} })
	var tm github.TeamMentions
	_ = json.Unmarshal(call(t, core, "github.set_team_mention", map[string]any{"account_id": "github:matus", "org": "initech", "ignored": true}), &tm)
	if len(tm.Orgs) != 1 || tm.Orgs[0].Org != "initech" || !tm.Orgs[0].All || len(tm.Orgs[0].Teams) != 1 || !tm.Orgs[0].Teams[0].Ignored {
		t.Fatalf("team mentions = %+v", tm)
	}

	// Done archives it here and on GitHub.
	call(t, core, "github.action", map[string]any{"conversation_id": convID, "action": "done"})
	if !issue.Done {
		t.Fatal("not done on GitHub")
	}
	if c, _ := core.Store.GetConversation(core.ctx, convID); !c.Archived {
		t.Fatal("not archived")
	}
	if r := raw("github.action", map[string]any{"conversation_id": convID, "action": "merge"}); r.OK {
		t.Fatal("an unknown action is accepted")
	}
	call(t, core, "app.visible", map[string]bool{"visible": true})
	if next := core.nextGitHubDue(); next == 0 || time.Until(time.UnixMilli(next)) > 2*time.Minute {
		t.Fatalf("foreground poll due in %v", time.Until(time.UnixMilli(next)))
	}
	// GitHub's polls never set the exact wake-up, on screen or off (architecture.md "Timers and
	// wake-ups"); this core has no other schedule.
	for _, visible := range []bool{true, false} {
		call(t, core, "app.visible", map[string]bool{"visible": visible})
		var next struct {
			DueTS int64 `json:"due_ts"`
		}
		_ = json.Unmarshal(call(t, core, "timers.next", nil), &next)
		if next.DueTS != 0 && time.Until(time.UnixMilli(next.DueTS)) < time.Hour {
			t.Fatalf("visible=%v: exact wake-up in %v", visible, time.Until(time.UnixMilli(next.DueTS)))
		}
	}

	// The same exact thread retains an attempted post while its account is unavailable.
	core.stopGitHub("github:matus")
	beforePosts := gh.Count("POST /repos/initech/api/issues/12/comments")
	var offline store.Item
	if err := json.Unmarshal(call(t, core, "channel.send", map[string]any{
		"conversation_id": convID, "profile_id": prof.ID, "text": "Waiting for connection", "reply_to": it.NativeID,
	}), &offline); err != nil || offline.ID == 0 || offline.Kind != "github" || offline.SendStatus != "failed" {
		t.Fatalf("offline comment: %+v, %v", offline, err)
	}
	if gh.Count("POST /repos/initech/api/issues/12/comments") != beforePosts {
		t.Fatal("the unavailable account made a post")
	}
	payload, err := github.DecodePayload(offline.Payload)
	if err != nil || payload.Body != "> @nadja wrote:\n> It **loops**\n\nWaiting for connection" {
		t.Fatalf("saved exact offline body: %+v, %v", payload, err)
	}
	if r := raw("channel.send", map[string]any{
		"conversation_id": convID, "profile_id": "missing-profile", "text": "Outside scope",
	}); r.OK {
		t.Fatal("an out-of-scope comment was accepted")
	}

	call(t, core, "account.remove", map[string]string{"account_id": "github:matus"})
	core.Shutdown()
	for _, name := range []string{"most.db", "most.db-wal", "settings.json", filepath.Join("logs", "most.log")} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err == nil && bytes.Contains(data, []byte(tok)) {
			t.Fatalf("the token leaked into %s", name)
		}
	}
	if data, err := os.ReadFile(filepath.Join(dir, "secrets.json")); err == nil && bytes.Contains(data, []byte(tok)) {
		t.Fatal("the removed account's token is still stored")
	}
}

// TestGitHubTokenErrorsShowInTheStep submits tokens GitHub refuses for different reasons: each
// comes back as the token step with the reason in its instructions and in the field's note, and
// the log records the outcome without the token.
func TestGitHubTokenErrorsShowInTheStep(t *testing.T) {
	const tok = "ghp_fake1111111111111111111111111111111"
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	gh := githubtest.New(tok)
	defer gh.Close()
	testGitHub.api, testGitHub.login = gh.URL, gh.URL
	t.Cleanup(func() { testGitHub.api, testGitHub.login = "", "" })
	dir := t.TempDir()
	core, err := New(Config{DataDir: dir, LogLevel: "debug", Networks: []string{"none"}})
	if err != nil {
		t.Fatal(err)
	}
	var s LoginStepResponse
	_ = json.Unmarshal(call(t, core, "login.start", map[string]string{"network": "github", "flow_id": "token"}), &s)
	submit := func(token string, want string) {
		t.Helper()
		res := call(t, core, "login.submit", map[string]any{"login_id": s.LoginID, "step_id": "most.github.token", "input": map[string]string{"token": token}})
		var next LoginStepResponse
		if err := json.Unmarshal(res, &next); err != nil {
			t.Fatal(err)
		}
		if next.Done || next.Step == nil || next.Step.StepID != "most.github.token" {
			t.Fatalf("%s: %s", want, res)
		}
		if !strings.Contains(next.Step.Instructions, want) || !strings.Contains(next.Step.UserInputParams.Fields[0].Description, want) {
			t.Fatalf("the reason %q is not shown: %q / %q", want, next.Step.Instructions, next.Step.UserInputParams.Fields[0].Description)
		}
	}
	submit("ghp_wrong", "401 Bad credentials")
	gh.Lock(func() { gh.Scopes = "read:user" })
	submit("  \""+tok+"\"\n", "missing the scopes notifications, repo and read:org")
	gh.Lock(func() { gh.Scopes = "notifications, repo, read:org, read:user"; gh.SSO = true })
	submit(tok, "single sign-on")
	gh.Lock(func() { gh.SSO = false; gh.RateLimited = 120 })
	submit(tok, "limiting requests")
	gh.Lock(func() { gh.Scopes = "-"; gh.InboxForbidden = true; gh.Token = "github_pat_fine" })
	submit("github_pat_fine", "fine-grained token")
	gh.Lock(func() {
		gh.Scopes = "notifications, repo, read:org, read:user"
		gh.InboxForbidden = false
		gh.Token = tok
	})
	res := call(t, core, "login.submit", map[string]any{"login_id": s.LoginID, "step_id": "most.github.token", "input": map[string]string{"token": " " + tok + "\n"}})
	if !strings.Contains(string(res), `"done":true`) {
		t.Fatalf("a pasted token with spaces did not sign in: %s", res)
	}
	core.Shutdown()
	logData, _ := os.ReadFile(filepath.Join(dir, "logs", "most.log"))
	if bytes.Contains(logData, []byte(tok)) {
		t.Fatal("the token is in the log")
	}
	for _, want := range []string{`"result":"bad_token"`, `"status":401`, `"result":"missing_scopes"`, `"scopes":"read:user"`,
		`"result":"sso"`, `"result":"rate_limited"`, `"result":"fine_grained"`, `"result":"ok"`} {
		if !bytes.Contains(logData, []byte(want)) {
			t.Fatalf("the log lacks %s", want)
		}
	}
}
