//go:build goolm

package matrix

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"

	"most/core/localmx"
)

func TestLoginIdentifier(t *testing.T) {
	for _, tc := range []struct {
		typed, typ, medium, value string
	}{
		{"alice", mautrix.IdentifierTypeUser, "", "alice"},
		{"@alice:example.org", mautrix.IdentifierTypeUser, "", "@alice:example.org"},
		{"alice@example.com", mautrix.IdentifierTypeThirdParty, "email", "alice@example.com"},
		{"alice@localhost", mautrix.IdentifierTypeUser, "", "alice@localhost"},
		{"+1 613 555 0123", mautrix.IdentifierTypeThirdParty, "msisdn", "16135550123"},
		{"+1 (613) 555-0123", mautrix.IdentifierTypeThirdParty, "msisdn", "16135550123"},
		{"+12", mautrix.IdentifierTypeUser, "", "+12"},
	} {
		ident, _ := loginIdentifier(tc.typed)
		value := ident.User
		if ident.Type == mautrix.IdentifierTypeThirdParty {
			value = ident.Address
		}
		if string(ident.Type) != tc.typ || ident.Medium != tc.medium || value != tc.value {
			t.Errorf("%q = %+v", tc.typed, ident)
		}
	}
}

// passwordLogin runs the password flow against the fake homeserver with one username and password.
func passwordLogin(t *testing.T, e *testEnv, username, pw string) (*bridgev2.LoginStep, error) {
	t.Helper()
	ctx := context.Background()
	user, err := e.br.GetUserByMXID(ctx, localmx.OwnerMXID)
	if err != nil {
		t.Fatal(err)
	}
	proc, err := e.mc.CreateLogin(ctx, user, LoginFlowIDPassword)
	if err != nil {
		t.Fatal(err)
	}
	step, err := proc.Start(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if f := step.UserInputParams.Fields[1]; f.Name != "Username or email" || !strings.Contains(f.Description, "Forgot your username?") {
		t.Fatalf("username field = %+v", f)
	}
	if !strings.Contains(step.Instructions, "homeserver above") {
		t.Fatalf("instructions = %q", step.Instructions)
	}
	return proc.(bridgev2.LoginProcessUserInput).SubmitUserInput(ctx, map[string]string{
		FieldHomeserver: e.fake.srv.URL, FieldUsername: username, FieldPassword: pw,
	})
}

// TestEmailLogin signs in with the email linked to the account, as a third-party identifier.
func TestEmailLogin(t *testing.T) {
	e := startEnv(t)
	e.fake.addToken(me, "OTHER", password)
	e.fake.locked(func() { e.fake.thirdParty["email|me@example.com"] = me })
	host, _ := url.Parse(e.fake.srv.URL)

	_, err := passwordLogin(t, e, "me@example.com", "wrong")
	if err == nil || !strings.Contains(err.Error(), "wrong email or password") || !strings.Contains(err.Error(), "on "+host.Host) {
		t.Fatalf("wrong password = %v", err)
	}
	_, err = passwordLogin(t, e, "bob@example.com", password)
	if err == nil || !strings.Contains(err.Error(), "isn't linked to an account on "+host.Host) {
		t.Fatalf("unknown email = %v", err)
	}
	done, err := passwordLogin(t, e, "Me@Example.com", password)
	if err != nil {
		t.Fatal(err)
	}
	if done.Type != bridgev2.LoginStepTypeComplete || done.CompleteParams.UserLogin.ID != LoginID(me) {
		t.Fatalf("last step = %+v", done)
	}
	e.fake.locked(func() {
		last := e.fake.identifiers[len(e.fake.identifiers)-1]
		if last["type"] != "m.id.thirdparty" || last["medium"] != "email" || last["address"] != "Me@Example.com" || last["user"] != nil {
			t.Fatalf("identifier = %v", last)
		}
	})
}

// TestEmailLoginRefused is a homeserver without email login: the error says so and points to the
// username.
func TestEmailLoginRefused(t *testing.T) {
	e := startEnv(t)
	e.fake.addToken(me, "OTHER", password)
	e.fake.locked(func() {
		e.fake.thirdParty["email|me@example.com"] = me
		e.fake.noThirdParty = true
	})
	host, _ := url.Parse(e.fake.srv.URL)
	_, err := passwordLogin(t, e, "me@example.com", password)
	if err == nil || err.Error() != host.Host+" doesn't accept sign-in with an email; use your username (Element shows it under Settings → Account)" {
		t.Fatalf("refused email = %v", err)
	}
	// The username still works on the same server.
	done, err := passwordLogin(t, e, "me", password)
	if err != nil || done.Type != bridgev2.LoginStepTypeComplete {
		t.Fatalf("username after a refused email = %+v, %v", done, err)
	}
	if _, err = passwordLogin(t, e, "me", "wrong"); err == nil || err.Error() != "wrong username or password" {
		t.Fatalf("wrong password = %v", err)
	}
}

// TestMatrixIDWellKnown finds the homeserver of a full Matrix ID through its server's .well-known.
func TestMatrixIDWellKnown(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/.well-known/matrix/client" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"m.homeserver":{"base_url":"` + srv.URL + `/"}}`))
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	mc := New("", nil)
	mc.HTTPClient = srv.Client()
	for _, server := range []string{"", DefaultServer} {
		hs, err := mc.resolveHomeserver(context.Background(), server, "@alice:"+u.Host)
		if err != nil || hs != srv.URL {
			t.Fatalf("homeserver field %q: %q, %v; want %q", server, hs, err, srv.URL)
		}
	}
}

// TestNotAHomeserver is an address with no Matrix client API, such as a web client's.
func TestNotAHomeserver(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	mc := New("", nil)
	cli, err := mc.newMatrixClient(srv.URL, "", "")
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(srv.URL)
	err = requireFlow(context.Background(), cli, mautrix.AuthTypePassword, "no password")
	if err == nil || !strings.HasPrefix(err.Error(), u.Host+" isn't a Matrix homeserver") || !strings.Contains(err.Error(), DefaultServer) {
		t.Fatalf("not a homeserver = %v", err)
	}
}

// TestSendErrorForbidden turns a room's refusal into a plain sentence.
func TestSendErrorForbidden(t *testing.T) {
	refused := mautrix.HTTPError{RespError: &mautrix.RespError{ErrCode: "M_FORBIDDEN", Err: "user_level (-10) < send_level (0)"}}
	if err := sendError(context.Background(), refused); !errors.Is(err, errCantPost) {
		t.Fatalf("forbidden = %v", err)
	}
	other := errors.New("network down")
	if err := sendError(context.Background(), other); err != other {
		t.Fatalf("other = %v", err)
	}
	if sendError(context.Background(), nil) != nil {
		t.Fatal("no error became one")
	}
}
