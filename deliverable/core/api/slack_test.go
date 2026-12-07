package api

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"most/core/networks"
)

// TestSlackLoginFlow starts and stops the core with only Slack, not logged in, and checks that the
// logins it offers are Browser, then Email code, and that the Slack app flow is refused
// (chat-networks.md "Slack"). Starting either step makes no request to Slack.
func TestSlackLoginFlow(t *testing.T) {
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	core, err := New(Config{DataDir: t.TempDir(), LogLevel: "warn", Networks: []string{"slack"}})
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
	defer core.Shutdown()

	call := func(req string, out any) Response {
		t.Helper()
		var resp Response
		if err := json.Unmarshal(core.Call([]byte(req)), &resp); err != nil {
			t.Fatal(err)
		}
		if out != nil && resp.OK {
			raw, _ := json.Marshal(resp.Result)
			if err := json.Unmarshal(raw, out); err != nil {
				t.Fatal(err)
			}
		}
		return resp
	}

	var nets []NetworkInfo
	if resp := call(`{"method":"networks.list"}`, &nets); !resp.OK {
		t.Fatalf("networks.list: %s", resp.Error)
	}
	var sl *NetworkInfo
	for i := range nets {
		if nets[i].ID == "slack" {
			sl = &nets[i]
		}
	}
	if sl == nil || !sl.Running || sl.DisplayName != "Slack" || sl.NeedsConfig != "" {
		t.Fatalf("slack not running: %+v", sl)
	}
	if len(sl.Flows) != 2 || sl.Flows[0].ID != "token" || sl.Flows[0].Name != "Browser" || sl.Flows[1].ID != "email" || sl.Flows[1].Name != "Email code" {
		t.Fatalf("slack should offer Browser, then Email code: %+v", sl.Flows)
	}
	if resp := call(`{"method":"login.start","params":{"network":"slack","flow_id":"app"}}`, nil); resp.OK {
		t.Fatal("the Slack app flow started")
	}

	// The default flow is the Browser cookie step on slack.com.
	type source struct {
		Type         string `json:"type"`
		Name         string `json:"name"`
		CookieDomain string `json:"cookie_domain"`
	}
	var start struct {
		LoginID string `json:"login_id"`
		Step    struct {
			Type    string `json:"type"`
			StepID  string `json:"step_id"`
			Cookies struct {
				URL       string `json:"url"`
				UserAgent string `json:"user_agent"`
				ExtractJS string `json:"extract_js"`
				Fields    []struct {
					ID       string   `json:"id"`
					Required bool     `json:"required"`
					Sources  []source `json:"sources"`
				} `json:"fields"`
			} `json:"cookies"`
		} `json:"step"`
	}
	if resp := call(`{"method":"login.start","params":{"network":"slack"}}`, &start); !resp.OK {
		t.Fatalf("login.start: %s", resp.Error)
	}
	st := start.Step
	if st.Type != "cookies" || st.StepID != "fi.mau.slack.login.enter_auth_token" {
		t.Fatalf("unexpected first step: %+v", st)
	}
	c := st.Cookies
	if !strings.Contains(c.URL, "slack.com/signin") || c.ExtractJS != networks.SlackDOMReady(networks.SlackTokenExtractJS) {
		t.Errorf("cookie step params: %+v", c)
	}
	if c.UserAgent != networks.SlackUserAgent {
		t.Errorf("cookie step user agent = %q, want the desktop one", c.UserAgent)
	}
	got := map[string]source{}
	for _, f := range c.Fields {
		if !f.Required || len(f.Sources) != 1 {
			t.Errorf("field %s: required %v, sources %+v", f.ID, f.Required, f.Sources)
			continue
		}
		got[f.ID] = f.Sources[0]
	}
	if s := got["auth_token"]; s.Type != "special" {
		t.Errorf("token source = %+v", s)
	}
	if s := got["cookie_token"]; s.Type != "cookie" || s.Name != "d" || s.CookieDomain != "slack.com" {
		t.Errorf("cookie source = %+v", s)
	}
	if resp := call(`{"method":"login.cancel","params":{"login_id":"`+start.LoginID+`"}}`, nil); !resp.OK {
		t.Fatalf("login.cancel: %s", resp.Error)
	}

	// Email code starts with most's own email form.
	var email struct {
		LoginID string `json:"login_id"`
		Step    struct {
			Type      string `json:"type"`
			StepID    string `json:"step_id"`
			UserInput struct {
				Fields []struct {
					Type string `json:"type"`
					ID   string `json:"id"`
				} `json:"fields"`
			} `json:"user_input"`
		} `json:"step"`
	}
	if resp := call(`{"method":"login.start","params":{"network":"slack","flow_id":"email"}}`, &email); !resp.OK {
		t.Fatalf("login.start email: %s", resp.Error)
	}
	if email.Step.Type != "user_input" || email.Step.StepID != "fi.mau.slack.login.enter_email" {
		t.Fatalf("unexpected email step: %+v", email.Step)
	}
	if f := email.Step.UserInput.Fields; len(f) != 1 || f[0].ID != "email" || f[0].Type != "email" {
		t.Errorf("email step fields = %+v", f)
	}
	if resp := call(`{"method":"login.cancel","params":{"login_id":"`+email.LoginID+`"}}`, nil); !resp.OK {
		t.Fatalf("login.cancel: %s", resp.Error)
	}
}

// TestSlackAccountName: a Slack account is named by its workspace, other networks keep the login's
// name (login-and-health.md "Several accounts per network").
func TestSlackAccountName(t *testing.T) {
	if got := accountName("slack", "Acme - nadja@acme.com"); got != "Acme" {
		t.Errorf("slack account name = %q", got)
	}
	if got := accountName("whatsapp", "+421 900 000 000 - x"); got != "+421 900 000 000 - x" {
		t.Errorf("whatsapp account name = %q", got)
	}
	if got := accountName("nope", "x - y"); got != "x - y" {
		t.Errorf("unknown network account name = %q", got)
	}
}
