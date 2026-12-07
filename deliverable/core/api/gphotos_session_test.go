package api

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"most/core/sources/gphotos"
)

// The stored Google session (google-photos.md "The stored Google session"): kept until the export
// schedule ends, deleted on Sign out and Forget; a new export email starts its download by itself;
// a refused session waits for a new sign-in, which replaces it and starts the export. All data is
// fictional.

const fakeArchive = "fake-archive-id"

// googleTransport sends every request for a Google host to the fake server, keeping the request's
// own URL on the response, as the real hosts would.
type googleTransport struct {
	base   http.RoundTripper
	target *url.URL
}

func (g googleTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r2 := r.Clone(r.Context())
	r2.URL.Scheme, r2.URL.Host = g.target.Scheme, g.target.Host
	r2.Header.Set("X-Fake-Host", r.URL.Host)
	r2.Host = g.target.Host
	resp, err := g.base.RoundTrip(r2)
	if resp != nil {
		resp.Request = r
	}
	return resp, err
}

// fakeGoogle is Takeout's Manage page, its part downloads and Google's sign-in. A session cookie
// of "SID=new" is signed in; "SID=old" gets the re-authentication prompt.
type fakeGoogle struct {
	parts  [][]byte
	manage atomic.Int32
}

func (f *fakeGoogle) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	host := r.Header.Get("X-Fake-Host")
	signedIn := strings.Contains(r.Header.Get("Cookie"), "SID=new")
	switch {
	case host == "accounts.google.com":
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html>Verify it's you</html>"))
	case !signedIn:
		http.Redirect(w, r, "https://accounts.google.com/signin/v2/challenge/pwd?rapt=fake", http.StatusFound)
	case strings.HasPrefix(r.URL.Path, "/manage/archive/"):
		f.manage.Add(1)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		var b strings.Builder
		b.WriteString("<html><body>")
		for i := range f.parts {
			fmt.Fprintf(&b, `<a href="https://takeout.google.com/takeout/download?j=fake-job&amp;i=%d">Download</a>`, i)
		}
		b.WriteString("</body></html>")
		_, _ = w.Write([]byte(b.String()))
	case strings.Contains(r.URL.Path, "download"):
		var i int
		fmt.Sscanf(r.URL.Query().Get("i"), "%d", &i)
		w.Header().Set("Content-Type", "application/zip")
		http.ServeContent(w, r, "takeout.zip", time.Time{}, bytes.NewReader(f.parts[i]))
	default:
		http.NotFound(w, r)
	}
}

type sessionEnv struct {
	t     *testing.T
	dir   string
	key   string
	fake  *fakeGoogle
	clock atomic.Int64
}

func newSessionEnv(t *testing.T) *sessionEnv {
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	e := &sessionEnv{t: t, dir: t.TempDir(), key: base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{9}, 32)),
		fake: &fakeGoogle{parts: [][]byte{fakeZip(t), fakeZip(t)}}}
	srv := httptest.NewTLSServer(e.fake)
	t.Cleanup(srv.Close)
	target, _ := url.Parse(srv.URL)
	gphotosTestTransport = googleTransport{base: srv.Client().Transport, target: target}
	t.Cleanup(func() { gphotosTestTransport = nil })
	e.clock.Store(time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC).UnixMilli())
	return e
}

func (e *sessionEnv) core() *Core {
	e.t.Helper()
	c, err := New(Config{DataDir: e.dir, LogLevel: "warn", Networks: []string{"whatsapp"}, SecretsKey: e.key,
		Now: func() time.Time { return time.UnixMilli(e.clock.Load()) }})
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(c.Shutdown)
	// The start's own look at new exports would otherwise race the test's session and email.
	select {
	case <-c.gphotosStartupLooked():
	case <-time.After(30 * time.Second):
		e.t.Fatal("the start's look at new exports did not finish")
	}
	return c
}

func (e *sessionEnv) call(c *Core, method string, params any) map[string]any {
	e.t.Helper()
	req, _ := json.Marshal(map[string]any{"method": method, "params": params})
	var resp Response
	_ = json.Unmarshal(c.Call(req), &resp)
	if !resp.OK {
		e.t.Fatalf("%s: %s", method, resp.Error)
	}
	m, _ := resp.Result.(map[string]any)
	return m
}

func (e *sessionEnv) saveSession(c *Core, cookie string, setup bool) {
	e.t.Helper()
	e.call(c, "gphotos.session.save", map[string]any{"cookies": map[string]string{"https://takeout.google.com": cookie},
		"authuser": 0, "user_agent": "Mozilla/5.0 (Linux; Android 16) fake", "account": "alice@example.com", "setup": setup})
}

// addExportEmail stores Takeout's "ready" email, linking only the Manage page.
func (e *sessionEnv) addExportEmail(c *Core) {
	e.t.Helper()
	now := e.clock.Load()
	res, err := c.Store.DB.Exec(`INSERT INTO most_conversation (account_id, native_id, kind, title, thread_kind, last_activity_ts)
		VALUES ('gmail:alice@example.com', 'gmail:thread-fake', 'dm', 'Google', 'dm', ?)`, now)
	if err != nil {
		e.t.Fatal(err)
	}
	conv, _ := res.LastInsertId()
	payload, _ := json.Marshal(map[string]any{"message_id": "<fake@google.com>", "subject": "Your Google data is ready to download",
		"from": map[string]string{"addr": "noreply@google.com", "name": "Google"},
		"auth": map[string]string{"server": "mx.google.com", "dmarc": "pass", "domain": "google.com"},
		"text": "You can download your files until December 1, 2026.\nManage Google Takeout request\n" +
			"(https://accounts.google.com/AccountChooser?continue=https://takeout.google.com/manage/archive/" + fakeArchive + ")\n"})
	if _, err = c.Store.DB.Exec(`INSERT INTO most_item (account_id, conversation_id, kind, native_id, ts, summary, payload)
		VALUES ('gmail:alice@example.com', ?, 'email', 'gmail:msg-fake', ?, 'Your Google data is ready to download', ?)`,
		conv, now, string(payload)); err != nil {
		e.t.Fatal(err)
	}
}

func (e *sessionEnv) status(c *Core) map[string]any {
	return e.call(c, "gphotos.status", map[string]any{})
}

func (e *sessionEnv) waitDone(c *Core, n int) {
	e.t.Helper()
	for i := 0; i < 600; i++ {
		if scalar(e.t, c, `SELECT COUNT(*) FROM most_gphotos_part WHERE state = 'done'`) == int64(n) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	e.t.Fatalf("parts done: %d, want %d", scalar(e.t, c, `SELECT COUNT(*) FROM most_gphotos_part WHERE state = 'done'`), n)
}

// TestSessionScheduleEnds: a session stored at Setup is kept for a year, then deleted by the sweep,
// which leaves the "schedule ended" notice until the next Setup.
func TestSessionScheduleEnds(t *testing.T) {
	e := newSessionEnv(t)
	c := e.core()
	e.saveSession(c, "SID=new", true)
	s := c.gphotosSession()
	if s == nil || s.Account != "alice@example.com" || s.EndsTS != e.clock.Load()+gphotos.ScheduleLength.Milliseconds() {
		t.Fatalf("session %+v", s)
	}
	st := e.status(c)
	if info, _ := st["session"].(map[string]any); info["account"] != "alice@example.com" || st["schedule_ended"] != nil {
		t.Fatalf("status %v", st)
	}
	if raw, _ := json.Marshal(st); strings.Contains(string(raw), "SID=") {
		t.Error("the status holds a cookie")
	}
	// A later sign-in keeps the schedule's end.
	e.clock.Add((30 * 24 * time.Hour).Milliseconds())
	e.saveSession(c, "SID=new", false)
	if c.gphotosSession().EndsTS != s.EndsTS {
		t.Error("a sign-in moved the schedule's end")
	}
	e.clock.Add((gphotos.ScheduleLength - 30*24*time.Hour - time.Minute).Milliseconds())
	c.gphotosSessionSweep()
	if c.gphotosSession() == nil {
		t.Fatal("deleted before the schedule ended")
	}
	e.clock.Add((2 * time.Minute).Milliseconds())
	c.gphotosSessionSweep()
	if c.gphotosSession() != nil {
		t.Fatal("kept past the schedule's end")
	}
	if v, _ := e.status(c)["schedule_ended"].(float64); int64(v) != s.EndsTS {
		t.Errorf("schedule_ended %v", e.status(c)["schedule_ended"])
	}
	e.saveSession(c, "SID=new", true)
	if e.status(c)["schedule_ended"] != nil {
		t.Error("a new Setup kept the schedule-ended notice")
	}
}

// TestSessionSignOutAndForget: both delete the stored session at once.
func TestSessionSignOutAndForget(t *testing.T) {
	e := newSessionEnv(t)
	c := e.core()
	e.saveSession(c, "SID=new", true)
	e.call(c, "gphotos.signout", map[string]any{})
	if c.gphotosSession() != nil {
		t.Error("Sign out kept the session")
	}
	e.saveSession(c, "SID=new", true)
	e.call(c, "gphotos.forget", map[string]any{})
	if c.gphotosSession() != nil {
		t.Error("Forget kept the session")
	}
}

// TestAutoStartDownloads: a new export email with a working session downloads every part with no
// tap, reading only the sidecars.
func TestAutoStartDownloads(t *testing.T) {
	e := newSessionEnv(t)
	c := e.core()
	e.saveSession(c, "SID=new", true)
	e.addExportEmail(c)
	// The core's own look at start may get there first; either way both parts are queued once.
	c.gphotosAutoStart()
	e.waitDone(c, 2)
	if n := scalar(t, c, `SELECT COUNT(*) FROM most_gphotos_part`); n != 2 {
		t.Errorf("%d part rows", n)
	}
	if auto, _ := e.status(c)["auto"].(map[string]any); auto[fakeArchive] != "started" {
		t.Errorf("auto %v", auto)
	}
	// Seen once: a second look starts nothing.
	if n := c.gphotosAutoStart(); n != 0 || e.fake.manage.Load() != 1 {
		t.Errorf("a second look queued %d, manage fetched %d times", n, e.fake.manage.Load())
	}
}

// TestAutoStartResumesAfterSignIn: Google's re-authentication prompt pauses the export until the
// user signs in again; that sign-in replaces the stored session and the export downloads.
func TestAutoStartResumesAfterSignIn(t *testing.T) {
	e := newSessionEnv(t)
	c := e.core()
	e.saveSession(c, "SID=old", true)
	e.addExportEmail(c)
	if n := c.gphotosAutoStart(); n != 0 {
		t.Fatalf("queued %d parts with a refused session", n)
	}
	if auto, _ := e.status(c)["auto"].(map[string]any); auto[fakeArchive] != "sign_in" {
		t.Fatalf("auto %v", auto)
	}
	if n := scalar(t, c, `SELECT COUNT(*) FROM most_gphotos_part`); n != 0 {
		t.Errorf("%d parts", n)
	}
	// The Accounts entry needs a sign-in, as any network's login trouble shows.
	if st := accountState(t, c); st != gphotos.SignInState || !c.gphotosNeedsSignIn(c.ctx, c.Store) {
		t.Errorf("account state %q", st)
	}
	// The browser's sign-in hands the parts over with the new cookies.
	for i := 0; i < 2; i++ {
		e.call(c, "gphotos.download", map[string]any{
			"url": fmt.Sprintf("https://takeout.google.com/takeout/download?j=fake-job&i=%d", i), "export_id": fakeArchive, "index": i,
			"name": fmt.Sprintf("takeout-20261124T000000Z-%03d.zip", i+1), "authuser": 0, "account": "alice@example.com",
			"user_agent": "Mozilla/5.0 (Linux; Android 16) fake",
			"cookies":    map[string]string{"https://takeout.google.com": "SID=new"}})
	}
	if s := c.gphotosSession(); s == nil || s.Cookies["https://takeout.google.com"] != "SID=new" {
		t.Fatalf("the session was not replaced: %+v", s)
	}
	if auto, _ := e.status(c)["auto"].(map[string]any); auto[fakeArchive] != "started" {
		t.Errorf("auto %v", auto)
	}
	e.waitDone(c, 2)
	if st := accountState(t, c); st != gphotos.AccountState {
		t.Errorf("account state after the sign-in %q", st)
	}
}

// A Manage page without links still opens manually; it does not imply a sign-in failure.
func TestBrowserExportDoesNotNeedSignIn(t *testing.T) {
	e := newSessionEnv(t)
	e.fake.parts = nil
	c := e.core()
	e.saveSession(c, "SID=new", true)
	e.addExportEmail(c)
	if err := gphotos.EnsureAccount(c.ctx, c.Store); err != nil {
		t.Fatal(err)
	}
	if n := c.gphotosAutoStart(); n != 0 {
		t.Fatalf("queued %d parts for a Manage page without links", n)
	}
	if auto, _ := e.status(c)["auto"].(map[string]any); auto[fakeArchive] != "browser" {
		t.Fatalf("auto %v", auto)
	}
	if st := accountState(t, c); st != gphotos.AccountState || c.gphotosNeedsSignIn(c.ctx, c.Store) {
		t.Errorf("browser fallback looks like sign-in trouble, state = %q", st)
	}
}

func TestInterruptedExportCanResumeWithoutSignInWarning(t *testing.T) {
	e := newSessionEnv(t)
	c := e.core()
	e.saveSession(c, "SID=new", true)
	e.addExportEmail(c)
	p, err := gphotos.QueuePart(c.ctx, c.Store, gphotos.Request{ExportID: fakeArchive, Index: 0, Name: "takeout-fake-001.zip"}, c.now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gphotos.RecoverParts(c.ctx, c.Store, c.now()); err != nil {
		t.Fatal(err)
	}
	if err := gphotos.EnsureAccount(c.ctx, c.Store); err != nil {
		t.Fatal(err)
	}
	ps, err := gphotos.Parts(c.ctx, c.Store)
	if err != nil || len(ps) != 1 || ps[0].ID != p.ID || !ps[0].ResumeInBrowser {
		t.Fatalf("interrupted part not available to resume: %+v, %v", ps, err)
	}
	if c.gphotosSession() == nil || accountState(t, c) != gphotos.AccountState || c.gphotosNeedsSignIn(c.ctx, c.Store) {
		t.Error("the interrupted part made the saved sign-in look invalid")
	}
}

// TestSignInExpires: an export that waited for a sign-in until its links expired no longer puts
// the account in trouble.
func TestSignInExpires(t *testing.T) {
	e := newSessionEnv(t)
	c := e.core()
	e.saveSession(c, "SID=old", true)
	e.addExportEmail(c)
	c.gphotosAutoStart()
	if st := accountState(t, c); st != gphotos.SignInState {
		t.Fatalf("account state %q", st)
	}
	// The email says until 1 December.
	e.clock.Store(time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC).UnixMilli())
	c.gphotosAutoStart()
	if st := accountState(t, c); st != gphotos.AccountState {
		t.Errorf("account state after the links expired %q", st)
	}
	if auto, _ := e.status(c)["auto"].(map[string]any); auto[fakeArchive] != "expired" {
		t.Errorf("auto %v", auto)
	}
}

func accountState(t *testing.T, c *Core) string {
	t.Helper()
	var s string
	if err := c.Store.DB.QueryRow(`SELECT state FROM most_account WHERE id = ?`, gphotos.AccountID).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

// TestNoSessionAsksForSignIn: an export email with no stored sign-in (signed out, or a sign-in
// from before it was kept) puts the account in "needs sign-in", so the user sees it.
func TestNoSessionAsksForSignIn(t *testing.T) {
	e := newSessionEnv(t)
	c := e.core()
	e.addExportEmail(c)
	if n := c.gphotosAutoStart(); n != 0 {
		t.Fatalf("queued %d parts without a sign-in", n)
	}
	if auto, _ := e.status(c)["auto"].(map[string]any); auto[fakeArchive] != "sign_in" {
		t.Fatalf("auto %v", auto)
	}
	if st := accountState(t, c); st != gphotos.SignInState {
		t.Errorf("account state %q", st)
	}
	var msg string
	_ = c.Store.DB.QueryRow(`SELECT state_error FROM most_account WHERE id = ?`, gphotos.AccountID).Scan(&msg)
	if msg != gphotos.SignInError {
		t.Errorf("message %q", msg)
	}
}
