package api

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"most/core/networks"
)

// TestLinkedInLoginFlow starts and stops the core with only LinkedIn, not logged in, and checks that
// the logins it offers are email and password, then the webview cookie step (chat-networks.md "LinkedIn"). Starting the step
// makes no request to LinkedIn.
func TestLinkedInLoginFlow(t *testing.T) {
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	core, err := New(Config{DataDir: t.TempDir(), LogLevel: "warn", Networks: []string{"linkedin"}})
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
	var li *NetworkInfo
	for i := range nets {
		if nets[i].ID == "linkedin" {
			li = &nets[i]
		}
	}
	if li == nil || !li.Running || li.DisplayName != "LinkedIn" || li.NeedsConfig != "" {
		t.Fatalf("linkedin not running: %+v", li)
	}
	// Cookies first and recommended; email and password second, marked "(may not work)"
	// (login-and-health.md "Sign-in methods").
	if len(li.Flows) != 2 || li.Flows[0].ID != "cookies" || !li.Flows[0].Recommended ||
		li.Flows[1].ID != "password" || li.Flows[1].Name != "Email and password (may not work)" || li.Flows[1].Recommended {
		t.Fatalf("linkedin should offer cookies (recommended), then email and password: %+v", li.Flows)
	}

	if resp := call(`{"method":"login.start","params":{"network":"linkedin","flow_id":"bogus"}}`, nil); resp.OK {
		t.Fatal("an unknown flow started")
	}

	// Email and password is most's own form, with the risk hint once. Starting it makes no request
	// to LinkedIn.
	var pw struct {
		LoginID string `json:"login_id"`
		Step    struct {
			Type         string `json:"type"`
			StepID       string `json:"step_id"`
			Instructions string `json:"instructions"`
			UserInput    struct {
				Fields []struct {
					Type string `json:"type"`
					ID   string `json:"id"`
				} `json:"fields"`
			} `json:"user_input"`
		} `json:"step"`
	}
	if resp := call(`{"method":"login.start","params":{"network":"linkedin","flow_id":"password"}}`, &pw); !resp.OK {
		t.Fatalf("login.start: %s", resp.Error)
	}
	if pw.Step.Type != "user_input" || pw.Step.StepID != "fi.mau.linkedin.login.credentials" {
		t.Fatalf("unexpected password step: %+v", pw.Step)
	}
	if strings.Count(pw.Step.Instructions, networks.LinkedInPasswordHint) != 1 {
		t.Errorf("password step instructions = %q", pw.Step.Instructions)
	}
	if f := pw.Step.UserInput.Fields; len(f) != 2 || f[0].ID != "identifier" || f[1].ID != "password" || f[1].Type != "password" {
		t.Errorf("password step fields = %+v", f)
	}
	if resp := call(`{"method":"login.cancel","params":{"login_id":"`+pw.LoginID+`"}}`, nil); !resp.OK {
		t.Fatalf("login.cancel: %s", resp.Error)
	}

	type source struct {
		Type            string `json:"type"`
		Name            string `json:"name"`
		RequestURLRegex string `json:"request_url_regex"`
	}
	var start struct {
		LoginID string `json:"login_id"`
		Step    struct {
			Type    string `json:"type"`
			StepID  string `json:"step_id"`
			Cookies struct {
				URL               string `json:"url"`
				UserAgent         string `json:"user_agent"`
				WaitForURLPattern string `json:"wait_for_url_pattern"`
				ExtractJS         string `json:"extract_js"`
				Fields            []struct {
					ID       string   `json:"id"`
					Required bool     `json:"required"`
					Sources  []source `json:"sources"`
				} `json:"fields"`
			} `json:"cookies"`
		} `json:"step"`
	}
	if resp := call(`{"method":"login.start","params":{"network":"linkedin","flow_id":"cookies"}}`, &start); !resp.OK {
		t.Fatalf("login.start: %s", resp.Error)
	}
	st := start.Step
	if st.Type != "cookies" || st.StepID != "fi.mau.linkedin.login.enter_cookies" {
		t.Fatalf("unexpected first step: %+v", st)
	}
	c := st.Cookies
	if !strings.Contains(c.URL, "linkedin.com/login") || !strings.Contains(c.WaitForURLPattern, "feed") || c.ExtractJS == "" {
		t.Errorf("cookie step params: %+v", c)
	}
	if c.UserAgent != networks.LinkedInCookieUserAgent {
		t.Errorf("cookie step user agent = %q, want the desktop one", c.UserAgent)
	}
	required := map[string]string{}
	for _, f := range c.Fields {
		if !f.Required {
			continue
		}
		if len(f.Sources) != 1 || f.Sources[0].Type != "request_header" || f.Sources[0].RequestURLRegex == "" {
			t.Errorf("field %s: unexpected sources %+v", f.ID, f.Sources)
			continue
		}
		required[f.ID] = f.Sources[0].Name
	}
	want := map[string]string{
		"fi.mau.linkedin.login.cookie_header":      "Cookie",
		"fi.mau.linkedin.login.x_li_track":         "X-LI-Track",
		"fi.mau.linkedin.login.x_li_page_instance": "X-LI-Page-Instance",
	}
	if len(required) != len(want) {
		t.Errorf("required fields = %v, want %v", required, want)
	}
	for id, header := range want {
		if required[id] != header {
			t.Errorf("required field %s reads %q, want header %q", id, required[id], header)
		}
	}
	if resp := call(`{"method":"login.cancel","params":{"login_id":"`+start.LoginID+`"}}`, nil); !resp.OK {
		t.Fatalf("login.cancel: %s", resp.Error)
	}
}
