package api

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"most/core/sources"
	"most/core/sources/gmail"
	"most/core/store"
)

func TestGenericMailLoginUsesTLSSettings(t *testing.T) {
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	core, err := New(Config{DataDir: t.TempDir(), Networks: []string{"none"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { core.Shutdown() })
	for _, test := range []struct {
		network string
		port    string
	}{{gmail.IMAPNetwork, "993"}, {gmail.POP3Network, "995"}} {
		t.Run(test.network, func(t *testing.T) {
			resp, err := core.loginStart(test.network, incomingMailFlow)
			if err != nil {
				t.Fatal(err)
			}
			fields := resp.Step.UserInputParams.Fields
			if len(fields) != 10 || fields[2].ID != "port" || fields[2].DefaultValue != test.port {
				t.Fatal("wrong fields for incoming TLS or optional SMTP")
			}
			for _, field := range fields[5:] {
				if !field.Optional {
					t.Fatalf("SMTP setup field %s must be optional", field.ID)
				}
			}
			info := genericMailNetworkInfo(test.network)
			if info.Capabilities == nil || info.Capabilities.Broadcasts.Supported || info.Capabilities.StartByEmail.Supported {
				t.Fatal("a receiving-only account advertises outbound capabilities")
			}
			values := map[string]string{"email": "reader@example.com", "server": "https://example.com", "password": "fixture password"}
			bad, err := core.loginSubmit(resp.LoginID, resp.Step.StepID, values)
			if err != nil || bad == nil || !bad.Repeated || !strings.Contains(bad.Error, "hostname") {
				t.Fatalf("expected invalid host rejected on the same step: %v, %+v", err, bad)
			}
			values["server"] = "example.com"
			values["password"] = "fixture\r\nQUIT"
			if _, err = core.loginSubmit(resp.LoginID, resp.Step.StepID, values); err == nil {
				t.Fatal("credential contained a protocol line break")
			}
			accounts, err := core.Store.ListAccountsByNetwork(core.ctx, test.network)
			if err != nil || len(accounts) != 0 {
				t.Fatalf("invalid login stored an account: %v", err)
			}
		})
	}
}

func TestMailServerAddress(t *testing.T) {
	if got, err := mailServerAddress(" EXAMPLE.com. ", "0993"); err != nil || got != "example.com:993" {
		t.Fatalf("canonical host: %q, %v", got, err)
	}
	if got, err := mailServerAddress("[2001:db8::1]", "995"); err != nil || got != "[2001:db8::1]:995" {
		t.Fatalf("IPv6 host: %q, %v", got, err)
	}
	for _, pair := range [][2]string{{"/var/run/server", "993"}, {"example.com:993", "993"}, {"example.com", "0"}, {"example.com", "65536"}} {
		if _, err := mailServerAddress(pair[0], pair[1]); err == nil {
			t.Fatalf("accepted invalid fixture: %q", pair)
		}
	}
}

func TestGenericMailSMTPAccountScopeAndRemoval(t *testing.T) {
	c, _ := newBareCore(t)
	c.deviceState(deviceParams{Network: "none"})
	const id = "pop3:fixture"
	cred := incomingMailCredential{Server: "pop.example.com:995", Username: "incoming-user", Password: "incoming-fixture-password"}
	opts := c.genericMailOptions(id, "sender@example.com", gmail.POP3Network, cred)
	running := gmail.New(opts)
	c.mu.Lock()
	c.gmail[id] = &gmailHandle{acc: running}
	c.mu.Unlock()
	t.Cleanup(func() {
		c.mu.Lock()
		delete(c.gmail, id)
		c.mu.Unlock()
	})
	if err := c.Store.UpsertAccount(c.ctx, &store.Account{ID: id, Network: gmail.POP3Network,
		Kind: "email", LoginID: opts.Address, State: sources.StateConnected}); err != nil {
		t.Fatal(err)
	}
	writeCredential := func() {
		t.Helper()
		raw, err := json.Marshal(cred)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.secrets.Put(genericMailSecretKey(id), string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	writeCredential()
	checkCompose := func(n int) {
		t.Helper()
		got, err := c.emailComposeOptions("other-network@example.com", store.EverythingProfile)
		if err != nil || got == nil || len(got.Accounts) != n {
			t.Fatalf("compose options: %+v, %v", got, err)
		}
		if n > 0 && got.Accounts[0].ID != id {
			t.Fatalf("wrong SMTP account: %+v", got.Accounts)
		}
	}
	checkCompose(0)
	input := outgoingMailInput{Host: "smtp.example.com", Port: "587", Mode: "starttls", Username: "smtp-user", Password: "fixture-smtp-password"}
	settings, err := input.settings()
	if err != nil {
		t.Fatal(err)
	}
	cred.SMTP = settings
	writeCredential()
	running.SetOutgoingSMTP(settings)
	checkCompose(1)
	if err := c.checkEmailComposeAccount("missing-profile", id); err == nil {
		t.Fatal("SMTP account escaped profile scope")
	}
	raw := call(t, c, "email.get_smtp", map[string]string{"account_id": id})
	var got outgoingMailInfo
	if err := json.Unmarshal(raw, &got); err != nil || got != smtpInfo(settings) || strings.Contains(string(raw), "password") {
		t.Fatal("SMTP readback should contain public configuration only")
	}
	if _, err := c.handleGenericSMTP("email.set_smtp", json.RawMessage(`{"account_id":"pop3:fixture","host":"smtp.example.com","port":"587","mode":"starttls"}`)); err == nil {
		t.Fatal("accepted missing SMTP credentials")
	}
	checkCompose(1)
	call(t, c, "email.set_smtp", map[string]any{"account_id": id, "remove": true})
	checkCompose(0)
	gotCred, err := c.readIncomingMailCredential(id)
	cred.SMTP = nil
	if err != nil || gotCred != cred {
		t.Fatal("removing SMTP should preserve incoming credentials")
	}
}
