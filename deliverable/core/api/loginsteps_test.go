package api

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"maunium.net/go/mautrix/bridgev2"

	"most/core/store"
)

// fakePasswordLogin is a connector login with a password step, then a can_cancel wait (like
// LinkedIn's app approval) whose Back returns a choice step.
type fakePasswordLogin struct {
	waiting  chan struct{}
	password string
}

func (f *fakePasswordLogin) Start(context.Context) (*bridgev2.LoginStep, error) {
	return &bridgev2.LoginStep{
		Type: bridgev2.LoginStepTypeUserInput, StepID: "creds", Instructions: "Enter your details.",
		UserInputParams: &bridgev2.LoginUserInputParams{Fields: []bridgev2.LoginInputDataField{
			{Type: bridgev2.LoginInputFieldTypeUsername, ID: "identifier", Name: "Email"},
			{Type: bridgev2.LoginInputFieldTypePassword, ID: "password", Name: "Password"},
		}},
	}, nil
}

func (f *fakePasswordLogin) Cancel() {}

func (f *fakePasswordLogin) SubmitUserInput(_ context.Context, input map[string]string) (*bridgev2.LoginStep, error) {
	f.password = input["password"]
	return &bridgev2.LoginStep{
		Type: bridgev2.LoginStepTypeDisplayAndWait, StepID: "approve", Instructions: "Approve it in the app.",
		DisplayAndWaitParams: &bridgev2.LoginDisplayAndWaitParams{Type: bridgev2.LoginDisplayTypeNothing, CanCancel: true},
	}, nil
}

func (f *fakePasswordLogin) Wait(ctx context.Context) (*bridgev2.LoginStep, error) {
	close(f.waiting)
	<-ctx.Done()
	return nil, context.Cause(ctx)
}

func (f *fakePasswordLogin) CancelStep(context.Context) (*bridgev2.LoginStep, error) {
	return &bridgev2.LoginStep{
		Type: bridgev2.LoginStepTypeUserInput, StepID: "method",
		UserInputParams: &bridgev2.LoginUserInputParams{Fields: []bridgev2.LoginInputDataField{
			{Type: bridgev2.LoginInputFieldTypeSelect, ID: "action", Name: "Method", Options: []string{"App", "Code"}},
		}},
	}, nil
}

// TestLoginPasswordAndStepBack runs a password login through the core at trace level: the network's
// hint is added, the password reaches the connector but no file under the data directory, and Back
// on a can_cancel wait returns the connector's step without ending the login (login-and-health.md).
func TestLoginPasswordAndStepBack(t *testing.T) {
	// The core points TMPDIR (and HOME) into its data directory; restore them for later tests.
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	dir := t.TempDir()
	core, err := New(Config{DataDir: dir, LogLevel: "trace", Networks: []string{"linkedin"}})
	if err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{}, 1)
	core.SetEventHandler(func(data []byte) {
		if strings.Contains(string(data), `"core.ready"`) {
			select {
			case ready <- struct{}{}:
			default:
			}
		}
	})
	select {
	case <-ready:
	case <-time.After(60 * time.Second):
		t.Fatal("core did not become ready")
	}
	shutdown := sync1(core.Shutdown)
	defer shutdown()

	const secret = "correct-horse-battery-staple-7731"
	proc := &fakePasswordLogin{waiting: make(chan struct{})}
	hint := func(s *bridgev2.LoginStep) {
		if s.StepID == "creds" {
			s.Instructions += " May ask you to verify."
		}
	}
	resp, err := core.startLoginSession("fake", proc, core.ctx, true, hint)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Step.Instructions != "Enter your details. May ask you to verify." {
		t.Errorf("instructions = %q", resp.Step.Instructions)
	}
	id := resp.LoginID
	resp, err = core.loginSubmit(id, "creds", map[string]string{"identifier": "me@example.com", "password": secret})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Step.StepID != "approve" || proc.password != secret {
		t.Fatalf("after submit: step %s, password passed: %v", resp.Step.StepID, proc.password == secret)
	}

	waitErr := make(chan error, 1)
	go func() {
		_, err := core.loginWait(id, "approve")
		waitErr <- err
	}()
	<-proc.waiting
	resp, err = core.loginCancelStep(id, "approve")
	if err != nil {
		t.Fatalf("cancel step: %v", err)
	}
	if resp.Step.StepID != "method" || resp.Done {
		t.Errorf("after Back: %+v", resp.Step)
	}
	if err := <-waitErr; !errors.Is(err, errLoginStepBack) {
		t.Errorf("the abandoned wait returned %v", err)
	}
	if core.loginSession(id) == nil {
		t.Fatal("going back ended the login")
	}
	if _, err := core.loginCancelStep(id, "method"); err == nil {
		t.Error("a user input step has no way back")
	}
	if err := core.loginCancel(id); err != nil {
		t.Fatal(err)
	}

	shutdown()
	logged := false
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		// SQLite can remove its -wal and -shm files while the walk runs; a file that is gone holds
		// nothing to check.
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if bytes.Contains(data, []byte(secret)) {
			t.Errorf("the password was written to %s", path)
		}
		if filepath.Base(path) == "most.log" && bytes.Contains(data, []byte("approve")) {
			logged = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !logged {
		t.Error("the login steps were not logged; the check above proves nothing")
	}
}

// fakeCookieLogin completes on its first cookie submit, which blocks until released.
type fakeCookieLogin struct {
	entered chan struct{}
	release chan struct{}
	calls   int
}

func (f *fakeCookieLogin) Start(context.Context) (*bridgev2.LoginStep, error) {
	return &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeCookies, StepID: "cookies",
		CookiesParams: &bridgev2.LoginCookiesParams{URL: "https://example.com",
			Fields: []bridgev2.LoginCookieField{{ID: "c", Required: true}}}}, nil
}

func (f *fakeCookieLogin) Cancel() {}

func (f *fakeCookieLogin) SubmitCookies(ctx context.Context, _ map[string]string) (*bridgev2.LoginStep, error) {
	f.calls++
	if f.calls == 1 {
		close(f.entered)
		<-f.release
	}
	if ctx.Err() != nil {
		return nil, ctx.Err() // what a second run on the ended login would report
	}
	return &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeComplete, StepID: "done"}, nil
}

// TestCookieSubmitTwice is the cookie step's own submit racing a tap on Continue: both get the
// success and the connector runs once (login-and-health.md).
func TestCookieSubmitTwice(t *testing.T) {
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	core, err := New(Config{DataDir: t.TempDir(), LogLevel: "warn", Networks: []string{"linkedin"}})
	if err != nil {
		t.Fatal(err)
	}
	defer core.Shutdown()
	proc := &fakeCookieLogin{entered: make(chan struct{}), release: make(chan struct{})}
	resp, err := core.startLoginSession("fake", proc, core.ctx, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	id := resp.LoginID
	type result struct {
		resp *LoginStepResponse
		err  error
	}
	first, second := make(chan result, 1), make(chan result, 1)
	go func() {
		r, err := core.loginSubmit(id, "cookies", map[string]string{"c": "1"})
		first <- result{r, err}
	}()
	<-proc.entered
	go func() {
		r, err := core.loginSubmit(id, "cookies", map[string]string{"c": "1"})
		second <- result{r, err}
	}()
	time.Sleep(50 * time.Millisecond) // let the second submit wait on the session
	close(proc.release)
	for name, ch := range map[string]chan result{"first": first, "second": second} {
		r := <-ch
		if r.err != nil || r.resp == nil || !r.resp.Done {
			t.Errorf("%s submit: %+v, %v", name, r.resp, r.err)
		}
	}
	if proc.calls != 1 {
		t.Errorf("the connector ran %d times", proc.calls)
	}
	if _, err := core.loginSubmit(id, "cookies", map[string]string{"c": "1"}); !errors.Is(err, errLoginGone) {
		t.Errorf("a submit after the login ended: %v", err)
	}
}

// refusingCookieLogin refuses every cookie submit and keeps what it was handed.
type refusingCookieLogin struct{ got map[string]string }

func (f *refusingCookieLogin) Start(context.Context) (*bridgev2.LoginStep, error) {
	return &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeCookies, StepID: "cookies",
		CookiesParams: &bridgev2.LoginCookiesParams{URL: "https://example.com",
			Fields: []bridgev2.LoginCookieField{{ID: "c", Required: true}}}}, nil
}

func (f *refusingCookieLogin) Cancel() {}

func (f *refusingCookieLogin) SubmitCookies(_ context.Context, c map[string]string) (*bridgev2.LoginStep, error) {
	f.got = c
	return nil, bridgev2.WrapRespErrManual(errors.New("Google asked to sign in again."), "X.REFUSED", 400)
}

// TestCookieStepFailure checks a refused cookie step (login-and-health.md "Login errors"): the step
// names the network's fallback flow, the webview's cookie names are logged and never reach the
// network, the error comes back with the network's text, and the login has ended, so the app
// starts a new one to try again.
func TestCookieStepFailure(t *testing.T) {
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	dir := t.TempDir()
	core, err := New(Config{DataDir: dir, LogLevel: "info", Networks: []string{"googlechat"}})
	if err != nil {
		t.Fatal(err)
	}
	defer core.Shutdown()
	proc := &refusingCookieLogin{}
	resp, err := core.startLoginSession("googlechat", proc, core.ctx, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Fallback == nil || resp.Fallback.ID != "paste" || resp.Fallback.Name != "Paste from a desktop browser" {
		t.Errorf("fallback = %+v", resp.Fallback)
	}
	names := "chat.google.com: COMPASS, OSID; .google.com: SID, HSID, SSID"
	_, err = core.loginSubmit(resp.LoginID, "cookies", map[string]string{"c": "value-1", CookieNamesField: names})
	if err == nil || err.Error() != "Google asked to sign in again." {
		t.Fatalf("submit error = %v", err)
	}
	if _, ok := proc.got[CookieNamesField]; ok || proc.got["c"] != "value-1" {
		t.Errorf("the network got %v", proc.got)
	}
	if _, err = core.loginSubmit(resp.LoginID, "cookies", map[string]string{"c": "value-1"}); !errors.Is(err, errLoginGone) {
		t.Errorf("a submit after the refusal: %v", err)
	}
	var log []byte
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && filepath.Base(path) == "most.log" {
			log, _ = os.ReadFile(path)
		}
		return nil
	})
	if !bytes.Contains(log, []byte(`"cookie_names":"`+names+`"`)) {
		t.Errorf("cookie names not logged:\n%s", log)
	}
	if bytes.Contains(log, []byte("value-1")) {
		t.Error("a cookie value was logged")
	}
}

func TestMessengerBrowserReconnectBindsTheExistingAccount(t *testing.T) {
	c, _ := newBareCore(t)
	account := &store.Account{
		ID: "messenger:112", Network: "messenger", BridgeID: "messenger", LoginID: "112", Kind: "chat", RemoteName: "Alice Example",
	}
	if err := c.Store.UpsertAccount(c.ctx, account); err != nil {
		t.Fatal(err)
	}
	if _, err := c.loginStartForAccount("messenger", "messenger-lite", account.ID); err == nil {
		t.Fatal("an incompatible login method accepted a browser reconnect")
	}
	if _, err := c.loginStartForAccount("instagram", "instagram", account.ID); err == nil {
		t.Fatal("a different network accepted a Messenger reconnect")
	}
	target, err := c.messengerReconnectTarget(account.ID)
	if err != nil {
		t.Fatal(err)
	}
	proc := &refusingCookieLogin{}
	resp, err := c.startBoundLoginSession("messenger", proc, c.ctx, false, nil, target)
	if err != nil {
		t.Fatal(err)
	}
	if resp.MessengerReconnect == nil || resp.MessengerReconnect.UserLoginID != account.LoginID {
		t.Fatal("cookie step did not identify the intended account")
	}
	if _, err = c.loginSubmit(resp.LoginID, "cookies", map[string]string{"c_user": "113", "c": "fixture"}); err == nil || proc.got != nil {
		t.Fatal("an unrelated browser identity reached the connector")
	}
	if _, err = c.loginSubmit(resp.LoginID, "cookies", map[string]string{"c_user": "112", "c": "fixture"}); err == nil || proc.got["c_user"] != "112" {
		t.Fatal("the verified account did not reach the connector for its normal validation")
	}

	proc = &refusingCookieLogin{}
	resp, err = c.startBoundLoginSession("messenger", proc, c.ctx, false, nil, target)
	if err != nil {
		t.Fatal(err)
	}
	if err = c.Store.DeleteAccountData(c.ctx, account.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = c.loginSubmit(resp.LoginID, "cookies", map[string]string{"c_user": "112", "c": "fixture"}); err == nil || proc.got != nil {
		t.Fatal("a deleted target account reached the connector")
	}
}

// sync1 returns f wrapped to run at most once.
func sync1(f func()) func() {
	done := false
	return func() {
		if !done {
			done = true
			f()
		}
	}
}
