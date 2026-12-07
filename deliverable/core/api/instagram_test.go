//go:build !no_instagram && !no_messenger

package api

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"most/core/networks"
)

// TestInstagramLoginFlow starts and stops the core with Instagram beside Messenger, neither logged
// in, so both connectors share the meta tables. Instagram offers only Browser (recommended), refuses
// its password flows, and its step is the desktop cookie step on instagram.com (chat-networks.md
// "Instagram"). Starting the cookie flow only describes the step; it does not contact Instagram.
func TestInstagramLoginFlow(t *testing.T) {
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	core, err := New(Config{DataDir: t.TempDir(), LogLevel: "warn", Networks: []string{"messenger", "instagram"}})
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
	byID := map[string]*NetworkInfo{}
	for i := range nets {
		byID[nets[i].ID] = &nets[i]
	}
	if m := byID["messenger"]; m == nil || !m.Running {
		t.Fatalf("messenger not running beside instagram: %+v", m)
	}
	in := byID["instagram"]
	if in == nil || !in.Running || in.DisplayName != "Instagram" || in.NeedsConfig != "" || in.StartError != "" {
		t.Fatalf("instagram not running: %+v", in)
	}
	if len(in.Flows) != 1 || in.Flows[0].ID != "instagram" || in.Flows[0].Name != "Browser" || !in.Flows[0].Recommended || in.Flows[0].Reason == "" {
		t.Fatalf("instagram should offer only Browser, recommended: %+v", in.Flows)
	}
	for _, flow := range []string{"android", "instagram-password"} {
		if resp := call(`{"method":"login.start","params":{"network":"instagram","flow_id":"`+flow+`"}}`, nil); resp.OK {
			t.Errorf("password flow %q started", flow)
		}
	}

	var start struct {
		LoginID string `json:"login_id"`
		Step    struct {
			Type    string `json:"type"`
			Cookies struct {
				URL       string `json:"url"`
				UserAgent string `json:"user_agent"`
				WaitFor   string `json:"wait_for_url_pattern"`
				Fields    []struct {
					ID       string `json:"id"`
					Required bool   `json:"required"`
				} `json:"fields"`
			} `json:"cookies"`
		} `json:"step"`
	}
	if resp := call(`{"method":"login.start","params":{"network":"instagram","flow_id":"instagram"}}`, &start); !resp.OK {
		t.Fatalf("login.start: %s", resp.Error)
	}
	c := start.Step.Cookies
	if start.Step.Type != "cookies" || !strings.HasPrefix(c.URL, "https://www.instagram.com/") ||
		c.UserAgent != networks.InstagramUserAgent || c.WaitFor == "" {
		t.Errorf("browser step = %+v", start.Step)
	}
	required := map[string]bool{}
	for _, f := range c.Fields {
		if f.Required {
			required[f.ID] = true
		}
	}
	if !required["sessionid"] || !required["ds_user_id"] || !required["csrftoken"] {
		t.Errorf("required cookies = %v", required)
	}
	if resp := call(`{"method":"login.cancel","params":{"login_id":"`+start.LoginID+`"}}`, nil); !resp.OK {
		t.Fatalf("login.cancel: %s", resp.Error)
	}
}
