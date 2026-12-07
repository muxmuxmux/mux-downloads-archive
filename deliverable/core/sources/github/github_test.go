package github

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
	"github.com/rs/zerolog"

	"most/core/sources/github/githubtest"
	"most/core/store"
)

const token = "ghp_testtoken0000000000000000000000000000"

func openStore(t *testing.T) *store.Store {
	t.Helper()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "most.db")+"?_foreign_keys=on&_txlock=immediate&_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	s := store.New(db)
	if err = s.Upgrade(context.Background()); err != nil {
		t.Fatal(err)
	}
	return s
}

type testSink struct {
	mu       sync.Mutex
	added    []*store.Item
	notified int
	alerted  []int64 // the conversation of each item that notified
	states   []string
}

func (s *testSink) ItemAdded(_ context.Context, it *store.Item, notify bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.added = append(s.added, it)
	if notify {
		s.notified++
		s.alerted = append(s.alerted, it.ConversationID)
	}
}
func (s *testSink) ItemChanged(context.Context, int64, string) {}
func (s *testSink) ConversationChanged(context.Context, int64) {}
func (s *testSink) ConversationRemoved(context.Context, int64) {}
func (s *testSink) AccountState(_ context.Context, _, state, msg string) {
	s.mu.Lock()
	s.states = append(s.states, state+" "+msg)
	s.mu.Unlock()
}

type fixture struct {
	gh   *githubtest.Server
	s    *store.Store
	sink *testSink
	acc  *Account
	now  time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	writeGap = time.Millisecond
	gh := githubtest.New(token)
	t.Cleanup(gh.Close)
	s := openStore(t)
	f := &fixture{gh: gh, s: s, sink: &testSink{}, now: time.Now()}
	_ = s.UpsertAccount(context.Background(), &store.Account{ID: "github:matus", Kind: "code", Network: Network, LoginID: "matus"})
	f.acc = New(Options{Login: "Matus", Token: token, Store: s, Sink: f.sink, Log: zerolog.Nop(), API: gh.URL,
		Now: func() time.Time { return f.now }})
	return f
}

func (f *fixture) poll(t *testing.T) {
	t.Helper()
	if err := f.acc.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) conv(t *testing.T, ref store.GitHubThreadRef) *store.Conversation {
	t.Helper()
	id, _, err := f.s.ConversationIDByNativeID(context.Background(), ref.NativeID())
	if err != nil || id == 0 {
		t.Fatalf("no conversation %s: %v", ref.NativeID(), err)
	}
	c, _ := f.s.GetConversation(context.Background(), id)
	return c
}

func TestPollIssuesPullsAndDiscussions(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	past := f.now.Add(-2 * time.Hour)
	f.gh.Users["nadja"] = "nadja@example.com"
	issue := f.gh.Add(&githubtest.Thread{Repo: "Initech/api", Number: 12, Type: "Issue", Title: "Login redirect loops", User: "nadja",
		Body: "Steps:\n\n```\ncurl /login\n```\nIt **loops**.", Created: past, Reason: "mention", Unread: true, Updated: past})
	f.gh.AddComment(issue, "dave", "Same here", past.Add(time.Minute))
	f.gh.AddComment(issue, "Matus", "Looking", past.Add(2*time.Minute))
	f.gh.Add(&githubtest.Thread{Repo: "initech/web", Number: 7, Type: "PullRequest", Title: "Fix header", User: "dave", Body: "Fixes #12",
		Created: past, Reason: "review_requested", Unread: true, Updated: past, HeadSHA: "abc", Checks: []string{"success", "failure"},
		Reviews:        []*githubtest.Review{{ID: 1, User: "nadja", State: "APPROVED", At: past}, {ID: 2, User: "eve", State: "COMMENTED", At: past}},
		ReviewComments: []*githubtest.Comment{{ID: 99, User: "nadja", Body: "nit: rename", Path: "src/app.go", Line: 4, CreatedAt: past}}})
	f.gh.Add(&githubtest.Thread{Repo: "matus/most", Number: 3, Type: "Discussion", Title: "Ideas", User: "eve", Body: "What next?",
		Created: past, Reason: "subscribed", Updated: past,
		Comments: []*githubtest.Comment{{ID: 5, NodeID: "DC_5", User: "dave", Body: "GitHub!", CreatedAt: past}}})
	f.gh.Add(&githubtest.Thread{Repo: "matus/most", Number: 0, Type: "Release", Title: "v1", Updated: past})

	f.poll(t)

	issueRef := store.GitHubThreadRef{AccountID: "github:matus", Owner: "initech", Repo: "api", Type: "issue", Number: 12}
	c := f.conv(t, issueRef)
	if c.Title != "initech/api#12 Login redirect loops" || c.Kind != "thread" || c.UnreadCount != 1 || c.GitHubRepo != "initech/api" {
		t.Fatalf("issue conversation = %+v", c)
	}
	items, _ := f.s.ConversationItems(ctx, c.ID)
	if len(items) != 3 || items[0].Summary != "Steps: It loops." || !items[2].FromMe {
		t.Fatalf("issue items = %d, %q", len(items), items[0].Summary)
	}
	p, _ := DecodePayload(items[0].Payload)
	if p.Type != "opening" || p.Author != "nadja" || !strings.Contains(p.Body, "```") {
		t.Fatalf("opening payload = %+v", p)
	}
	// The author's public email and github key are identity keys.
	ident, _ := f.s.GetIdentity(ctx, *items[0].SenderIdentityID)
	keys, _ := f.s.IdentityKeys(ctx, ident.ID)
	if ident.NativeID != "nadja" || !hasKey(keys, "email", "nadja@example.com") || !hasKey(keys, "github", "nadja") {
		t.Fatalf("identity = %+v keys %v", ident, keys)
	}

	prc := f.conv(t, store.GitHubThreadRef{AccountID: "github:matus", Owner: "initech", Repo: "web", Type: "pull", Number: 7})
	items, _ = f.s.ConversationItems(ctx, prc.ID)
	var types []string
	for _, it := range items {
		p, _ := DecodePayload(it.Payload)
		types = append(types, p.Type)
	}
	// The empty COMMENTED review is skipped.
	if strings.Join(types, ",") != "opening,review,review_comment" {
		t.Fatalf("pull items = %v", types)
	}
	ts, _, _ := f.acc.Thread(ctx, prc)
	if ts.State != "open" || ts.CI != "failure" || ts.Reason != "review_requested" || ReasonLabel(ts.Reason) != "Review" {
		t.Fatalf("pull state = %+v", ts)
	}

	dc := f.conv(t, store.GitHubThreadRef{AccountID: "github:matus", Owner: "matus", Repo: "most", Type: "discussion", Number: 3})
	items, _ = f.s.ConversationItems(ctx, dc.ID)
	if len(items) != 2 || dc.UnreadCount != 0 {
		t.Fatalf("discussion items = %d unread %d", len(items), dc.UnreadCount)
	}
	// History never notifies on the first sync.
	if f.sink.notified != 0 {
		t.Fatalf("first sync notified %d", f.sink.notified)
	}

	// The first sync shows as backfilling as soon as the inbox answers, then connected.
	if len(f.sink.states) == 0 || !strings.HasPrefix(f.sink.states[0], "BACKFILLING") {
		t.Fatalf("states = %v", f.sink.states)
	}
	// An unchanged inbox is a free 304; nothing is fetched again.
	before := f.gh.Count("GET /repos/")
	f.poll(t)
	if last := f.sink.states[len(f.sink.states)-1]; !strings.HasPrefix(last, "CONNECTED") {
		t.Fatalf("after a 304: %v", f.sink.states)
	}
	if f.gh.NotModified != 1 || f.gh.Count("GET /repos/") != before {
		t.Fatalf("304s = %d, repo requests %d -> %d", f.gh.NotModified, before, f.gh.Count("GET /repos/"))
	}

	// A new comment notifies and only the new comment is fetched.
	f.now = f.now.Add(2 * time.Minute)
	f.gh.AddComment(issue, "dave", "Fixed by #7?", f.now.Add(-time.Minute))
	f.poll(t)
	items, _ = f.s.ConversationItems(ctx, c.ID)
	if len(items) != 4 || f.sink.notified != 1 {
		t.Fatalf("after new comment: %d items, %d notified", len(items), f.sink.notified)
	}
}

func hasKey(keys [][2]string, typ, value string) bool {
	for _, k := range keys {
		if k[0] == typ && k[1] == value {
			return true
		}
	}
	return false
}

func TestReadDoneAndUnsubscribeSyncBothWays(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	past := f.now.Add(-time.Hour)
	a := f.gh.Add(&githubtest.Thread{Repo: "initech/api", Number: 1, Type: "Issue", Title: "A", User: "dave", Body: "a", Created: past, Reason: "assign", Unread: true, Updated: past})
	b := f.gh.Add(&githubtest.Thread{Repo: "initech/api", Number: 2, Type: "Issue", Title: "B", User: "dave", Body: "b", Created: past, Reason: "comment", Unread: true, Updated: past})
	c := f.gh.Add(&githubtest.Thread{Repo: "initech/api", Number: 3, Type: "Issue", Title: "C", User: "dave", Body: "c", Created: past, Reason: "comment", Unread: true, Updated: past})
	f.poll(t)
	ref := func(n int) store.GitHubThreadRef {
		return store.GitHubThreadRef{AccountID: "github:matus", Owner: "initech", Repo: "api", Type: "issue", Number: n}
	}

	// Read in most marks the notification read on GitHub.
	if err := f.acc.MarkRead(ctx, f.conv(t, ref(1))); err != nil {
		t.Fatal(err)
	}
	if a.Unread {
		t.Fatal("not marked read on GitHub")
	}
	// Read on GitHub clears the unread count.
	f.gh.Lock(func() { b.Unread = false })
	f.poll(t)
	if f.conv(t, ref(2)).UnreadCount != 0 {
		t.Fatal("read elsewhere still unread")
	}

	// Done in most marks done on GitHub and archives; unsubscribe also ignores the thread.
	if err := f.acc.ThreadAction(ctx, f.conv(t, ref(1)), "done"); err != nil {
		t.Fatal(err)
	}
	if !a.Done || !f.conv(t, ref(1)).Archived {
		t.Fatalf("done: github %v local %v", a.Done, f.conv(t, ref(1)).Archived)
	}
	if err := f.acc.ThreadAction(ctx, f.conv(t, ref(2)), "unsubscribe"); err != nil {
		t.Fatal(err)
	}
	if !b.Ignored || !b.Done {
		t.Fatal("unsubscribe did not ignore the thread")
	}

	// Done on GitHub archives at the next full reconciliation.
	f.gh.Lock(func() { c.Done = true })
	f.now = f.now.Add(fullEvery + time.Minute)
	f.poll(t)
	if !f.conv(t, ref(3)).Archived {
		t.Fatal("done elsewhere not archived")
	}
	// New activity brings it back.
	f.gh.AddComment(c, "dave", "ping", f.now)
	f.poll(t)
	if cv := f.conv(t, ref(3)); cv.Archived || cv.UnreadCount != 1 {
		t.Fatalf("new activity: archived %v unread %d", cv.Archived, cv.UnreadCount)
	}
}

func TestReplyQuoteAndReactions(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	past := f.now.Add(-time.Hour)
	issue := f.gh.Add(&githubtest.Thread{Repo: "initech/api", Number: 5, Type: "Issue", Title: "X", User: "dave", Body: "first line\n> old quote\nsecond", Created: past, Updated: past})
	f.gh.Add(&githubtest.Thread{Repo: "matus/most", Number: 9, Type: "Discussion", Title: "Talk", User: "eve", Body: "hi", Created: past, Updated: past})
	f.poll(t)
	conv := f.conv(t, store.GitHubThreadRef{AccountID: "github:matus", Owner: "initech", Repo: "api", Type: "issue", Number: 5})
	items, _ := f.s.ConversationItems(ctx, conv.ID)
	it, err := f.acc.Reply(ctx, conv, "Agreed", items[0])
	if err != nil {
		t.Fatal(err)
	}
	want := "> @dave wrote:\n> first line\n> second\n\nAgreed"
	if got := issue.Comments[len(issue.Comments)-1].Body; got != want {
		t.Fatalf("posted %q", got)
	}
	if it == nil || !it.FromMe {
		t.Fatalf("reply item = %+v", it)
	}

	// React and unreact on the opening post.
	if err = f.acc.React(ctx, items[0], "rocket", true); err != nil {
		t.Fatal(err)
	}
	got, _ := f.s.GetItem(ctx, items[0].ID)
	p, _ := DecodePayload(got.Payload)
	if p.Reactions["rocket"] != 1 || p.MyReactions["rocket"] == "" {
		t.Fatalf("after react: %+v", p)
	}
	if err = f.acc.React(ctx, got, "rocket", false); err != nil {
		t.Fatal(err)
	}
	if f.gh.Count("DELETE /repos/initech/api/issues/5/reactions/") != 1 {
		t.Fatal("reaction not removed on GitHub")
	}
	if err = f.acc.React(ctx, got, "party", true); err == nil {
		t.Fatal("unknown reaction accepted")
	}

	// Discussion replies go through GraphQL.
	dconv := f.conv(t, store.GitHubThreadRef{AccountID: "github:matus", Owner: "matus", Repo: "most", Type: "discussion", Number: 9})
	if _, err = f.acc.Reply(ctx, dconv, "Sounds good", nil); err != nil {
		t.Fatal(err)
	}
	items, _ = f.s.ConversationItems(ctx, dconv.ID)
	if len(items) != 2 || !items[1].FromMe {
		t.Fatalf("discussion items = %d", len(items))
	}
}

func TestRateLimitAndBadToken(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.gh.RateLimited = 120
	err := f.acc.Poll(ctx)
	var rl *RateLimitError
	if !errors.As(err, &rl) || rl.Until.Sub(f.now) != 120*time.Second {
		t.Fatalf("rate limit = %v", err)
	}
	// Until then no request leaves the device, and the next poll is due after the wait.
	n := len(f.gh.Requests)
	if err = f.acc.Poll(ctx); !errors.As(err, &rl) || len(f.gh.Requests) != n {
		t.Fatalf("polled while limited: %v", err)
	}
	if due := f.acc.NextDue(); due.Before(rl.Until) {
		t.Fatalf("next due %v before %v", due, rl.Until)
	}
	f.now = f.now.Add(3 * time.Minute)
	f.poll(t)

	bad := New(Options{Login: "matus", Token: "ghp_wrong", Store: f.s, Sink: f.sink, Log: zerolog.Nop(), API: f.gh.URL})
	if err = bad.Poll(ctx); !errors.Is(err, ErrBadCredentials) {
		t.Fatalf("bad token = %v", err)
	}
	bad.reportPoll(ctx, err)
	if !bad.NextDue().IsZero() || !strings.HasPrefix(f.sink.states[len(f.sink.states)-1], "BAD_CREDENTIALS") {
		t.Fatalf("bad token state %v", f.sink.states)
	}
}

func TestCadence(t *testing.T) {
	f := newFixture(t)
	f.poll(t)
	if d := f.acc.NextDue().Sub(f.now); d != BackgroundEvery {
		t.Fatalf("background due in %v", d)
	}
	f.acc.SetForeground(true)
	if d := f.acc.NextDue().Sub(f.now); d != ForegroundEvery {
		t.Fatalf("foreground due in %v", d)
	}
}

// TestCadenceAcrossRestart: a restarted account keeps the cadence from its last poll (github.md
// "Sync"): it does not poll at start, and a kick (the app coming on screen) waits for
// X-Poll-Interval; an account whose last poll is older than the background interval polls at once.
func TestCadenceAcrossRestart(t *testing.T) {
	f := newFixture(t)
	f.poll(t)
	restarted := func() (*Account, func() int, context.CancelFunc) {
		a := New(Options{Login: "Matus", Token: token, Store: f.s, Sink: f.sink, Log: zerolog.Nop(), API: f.gh.URL,
			Now: func() time.Time { return f.now }})
		polls := make(chan error, 8)
		a.synced = func(err error) { polls <- err }
		ctx, cancel := context.WithCancel(context.Background())
		go a.Run(ctx)
		return a, func() int { return len(polls) }, cancel
	}

	// Just polled: the restarted account waits for the background interval.
	a, polled, cancel := restarted()
	time.Sleep(200 * time.Millisecond)
	if n := polled(); n != 0 {
		t.Fatalf("polled %d times at start", n)
	}
	// The stored time has millisecond precision.
	if d := a.NextDue().Sub(f.now); d <= BackgroundEvery-time.Millisecond || d > BackgroundEvery {
		t.Fatalf("next due in %v after a restart", d)
	}
	a.Kick()
	time.Sleep(200 * time.Millisecond)
	if n := polled(); n != 0 {
		t.Fatal("a kick polled within X-Poll-Interval of the last poll")
	}
	cancel()

	// The last poll was 20 minutes ago (the core was off): the restarted account polls at once.
	if err := f.s.SetSourceStateJSON(context.Background(), f.acc.ID(), inboxKey, &inboxState{
		Initialized: true, PollEvery: 60, LastFull: f.now.UnixMilli(), LastPoll: f.now.Add(-20 * time.Minute).UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	_, polled, cancel = restarted()
	defer cancel()
	deadline := time.Now().Add(5 * time.Second)
	for polled() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if polled() == 0 {
		t.Fatal("an overdue account did not poll at start")
	}
}

func TestVerifyAndDeviceFlow(t *testing.T) {
	ctx := context.Background()
	gh := githubtest.New(token)
	defer gh.Close()
	res, err := Verify(ctx, gh.URL, token)
	if err != nil || res.Login != "Matus" || res.Name != "Matus Faro" || res.Kind != "ok" || res.Status != 200 || res.Scopes != "notifications, repo, read:org, read:user" {
		t.Fatalf("verify = %+v %v", res, err)
	}
	// Each failure says why, with its kind and status for the log.
	expect := func(tok, kind, text string) {
		t.Helper()
		res, err := Verify(ctx, gh.URL, tok)
		var ve *VerifyError
		if !errors.As(err, &ve) || ve.Kind != kind || res.Kind != kind || !strings.Contains(ve.Message, text) {
			t.Fatalf("%s: %+v %v", kind, res, err)
		}
	}
	expect("ghp_nope", "bad_token", "401 Bad credentials")
	gh.Scopes = "read:user"
	expect(token, "missing_scopes", "missing the scopes notifications, repo and read:org (it has: read:user)")
	gh.Scopes = "notifications, public_repo, admin:org, user"
	if _, err = Verify(ctx, gh.URL, token); err != nil {
		t.Fatalf("notifications, public_repo and the broader org and user scopes: %v", err)
	}
	// A classic token without the people pass's scopes is refused at sign-in, saying which.
	gh.Scopes = "notifications, repo"
	expect(token, "missing_scopes", "missing the scopes read:org and read:user")
	gh.Scopes = "notifications, repo, read:org, read:user"
	gh.SSO = true
	expect(token, "sso", "https://github.com/orgs/initech/sso")
	gh.SSO = false
	gh.RateLimited = 60
	expect(token, "rate_limited", "limiting requests")
	expect("", "bad_token", "Paste the token")
	if _, err = Verify(ctx, "http://127.0.0.1:1", token); err == nil || !strings.Contains(err.Error(), "Could not reach api.github.com") {
		t.Fatalf("network = %v", err)
	}

	fine := githubtest.New("github_pat_11ABC")
	defer fine.Close()
	fine.Scopes, fine.InboxForbidden = "-", true
	res, err = Verify(ctx, fine.URL, "github_pat_11ABC")
	var ve *VerifyError
	if !errors.As(err, &ve) || ve.Kind != "fine_grained" || res.TokenKind != TokenFineGrained || !strings.Contains(ve.Message, "Tokens (classic)") {
		t.Fatalf("fine-grained = %+v %v", res, err)
	}
	// A fine-grained token that can read the inbox is accepted.
	fine.InboxForbidden = false
	if _, err = Verify(ctx, fine.URL, "github_pat_11ABC"); err != nil {
		t.Fatalf("fine-grained with inbox access: %v", err)
	}

	for in, want := range map[string]string{" ghp_abc\n": "ghp_abc", `"ghp_abc"`: "ghp_abc", "Bearer ghp_abc": "ghp_abc", "ghp_a bc\r\n": "ghp_abc", "‘gho_x’": "gho_x"} {
		if got := CleanToken(in); got != want {
			t.Errorf("CleanToken(%q) = %q", in, got)
		}
	}
	gh.DeviceClient, gh.DevicePending = "Iv1.client", 1
	if _, err = RequestDeviceCode(ctx, gh.URL, "wrong"); err == nil {
		t.Fatal("wrong client accepted")
	}
	dc, err := RequestDeviceCode(ctx, gh.URL, "Iv1.client")
	if err != nil || dc.UserCode != "ABCD-1234" {
		t.Fatalf("device code = %+v %v", dc, err)
	}
	dc.Interval = 0 // poll fast in the test
	tok, err := PollDeviceToken(ctx, gh.URL, "Iv1.client", &DeviceCode{DeviceCode: dc.DeviceCode, Interval: 0, ExpiresIn: 60})
	if err != nil || tok != token {
		t.Fatalf("token = %q %v", tok, err)
	}
}

func TestPlainTextSummary(t *testing.T) {
	for in, want := range map[string]string{
		"## Title\n\n- [x] done item\n> quoted\n<details>see [docs](http://x)</details>": "Title done item see docs",
		"```go\ncode\n```\n":      "",
		"![img](http://x.png) hi": "img hi",
	} {
		if got := PlainText(in); got != want {
			t.Errorf("PlainText(%q) = %q, want %q", in, got, want)
		}
	}
	if s := Summary(&Payload{Type: "review", ReviewState: "APPROVED"}); s != "Approved" {
		t.Errorf("review summary = %q", s)
	}
}

func TestRefreshRepairsMissingStoredContributorProfile(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.gh.Users["author"] = "author@example.com"
	past := f.now.Add(-time.Hour)
	f.gh.Add(&githubtest.Thread{Repo: "example/repo", Number: 1, Type: "Issue", Title: "Example issue", User: "author",
		Body: "Example body", Created: past, Updated: past, Reason: "mention", Unread: true,
		Comments: []*githubtest.Comment{{ID: 50, User: f.acc.opts.Login, Body: "Example reply", CreatedAt: f.now}}})
	f.poll(t)
	conv := f.conv(t, store.GitHubThreadRef{AccountID: f.acc.opts.AccountID, Owner: "example", Repo: "repo", Type: "issue", Number: 1})
	ids, err := f.s.GitHubThreadAuthors(ctx, conv.ID, conv.AccountID)
	if err != nil || len(ids) != 1 {
		t.Fatalf("contributors = %v, err = %v", ids, err)
	}
	if err := f.s.SetIdentityExtraField(ctx, ids[0], ProfileExtra, nil); err != nil {
		t.Fatal(err)
	}
	before := f.gh.Count("GET /users/author")
	if before == 0 {
		t.Fatal("initial poll did not fetch the profile")
	}
	if err := f.acc.ThreadAction(ctx, conv, "refresh"); err != nil {
		t.Fatal(err)
	}
	var profile Profile
	if err := f.s.IdentityExtraField(ctx, ids[0], ProfileExtra, &profile); err != nil || profile.Login != "author" {
		t.Fatalf("repaired profile = %+v, err = %v", profile, err)
	}
	if err := f.acc.ThreadAction(ctx, conv, "refresh"); err != nil {
		t.Fatal(err)
	}
	if got := f.gh.Count("GET /users/author"); got != before+1 {
		t.Fatalf("public profile reads = %d, want %d", got, before+1)
	}
}
