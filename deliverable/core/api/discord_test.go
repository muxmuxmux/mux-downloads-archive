//go:build !no_discord

package api

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"most/core/networks"
)

// TestDiscordLoginFlow starts and stops the core with only Discord, not logged in, and checks that
// it offers QR code (recommended), Browser and Token (advanced), refuses the email-and-password flow,
// and that the Browser step is the desktop cookie step on discord.com (chat-networks.md "Discord").
// The QR code flow is not started: it would connect to Discord.
func TestDiscordLoginFlow(t *testing.T) {
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	core, err := New(Config{DataDir: t.TempDir(), LogLevel: "warn", Networks: []string{"discord"}})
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
	var dn *NetworkInfo
	for i := range nets {
		if nets[i].ID == "discord" {
			dn = &nets[i]
		}
	}
	if dn == nil || !dn.Running || dn.DisplayName != "Discord" || dn.NeedsConfig != "" {
		t.Fatalf("discord not running: %+v", dn)
	}
	if len(dn.Flows) != 3 || dn.Flows[0].ID != "qr" || dn.Flows[0].Name != "QR code" || !dn.Flows[0].Recommended ||
		dn.Flows[0].Reason == "" || dn.Flows[1].ID != "token" || dn.Flows[1].Name != "Browser" ||
		dn.Flows[2].ID != "DEBUG_USERINPUT_token" || dn.Flows[2].Name != "Token (advanced)" {
		t.Fatalf("discord should offer QR code (recommended), Browser, Token (advanced): %+v", dn.Flows)
	}
	if resp := call(`{"method":"login.start","params":{"network":"discord","flow_id":"machine"}}`, nil); resp.OK {
		t.Fatal("the email-and-password flow started")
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
				WaitFor   string `json:"wait_for_url_pattern"`
			} `json:"cookies"`
		} `json:"step"`
	}
	if resp := call(`{"method":"login.start","params":{"network":"discord","flow_id":"token"}}`, &start); !resp.OK {
		t.Fatalf("login.start: %s", resp.Error)
	}
	c := start.Step.Cookies
	if start.Step.Type != "cookies" || !strings.HasPrefix(c.URL, "https://discord.com/login") ||
		c.UserAgent != networks.DiscordUserAgent || c.ExtractJS != networks.DiscordTokenExtractJS || c.WaitFor == "" {
		t.Errorf("browser step = %+v", start.Step)
	}
	if resp := call(`{"method":"login.cancel","params":{"login_id":"`+start.LoginID+`"}}`, nil); !resp.OK {
		t.Fatalf("login.cancel: %s", resp.Error)
	}

	var token struct {
		LoginID string `json:"login_id"`
		Step    struct {
			Type      string `json:"type"`
			UserInput struct {
				Fields []struct {
					Type string `json:"type"`
					ID   string `json:"id"`
				} `json:"fields"`
			} `json:"user_input"`
		} `json:"step"`
	}
	if resp := call(`{"method":"login.start","params":{"network":"discord","flow_id":"DEBUG_USERINPUT_token"}}`, &token); !resp.OK {
		t.Fatalf("login.start token: %s", resp.Error)
	}
	if f := token.Step.UserInput.Fields; token.Step.Type != "user_input" || len(f) != 1 || f[0].ID != "token" || f[0].Type != "password" {
		t.Errorf("token step = %+v", token.Step)
	}
	if resp := call(`{"method":"login.cancel","params":{"login_id":"`+token.LoginID+`"}}`, nil); !resp.OK {
		t.Fatalf("login.cancel: %s", resp.Error)
	}

	// No account yet: spaces are refused, not listed.
	if resp := call(`{"method":"account.spaces","params":{"account_id":"discord:nobody"}}`, nil); resp.OK {
		t.Error("spaces listed for a missing account")
	}
}
