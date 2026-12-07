package api

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"most/core/networks"
	"most/core/store"
)

// TestXLoginFlow starts and stops the core with only X, not logged in, and checks that it offers the
// browser cookie step on x.com (chat-networks.md "X"). Starting the step makes no request to X.
func TestXLoginFlow(t *testing.T) {
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	core, err := New(Config{DataDir: t.TempDir(), LogLevel: "warn", Networks: []string{"x"}})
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
	var x *NetworkInfo
	for i := range nets {
		if nets[i].ID == "x" {
			x = &nets[i]
		}
	}
	if x == nil || !x.Running || x.DisplayName != "X" || x.NeedsConfig != "" {
		t.Fatalf("x not running: %+v", x)
	}
	if len(x.Flows) != 1 || x.Flows[0].ID != "cookies" || x.Flows[0].Name != "Browser" || !x.Flows[0].Recommended {
		t.Fatalf("x should offer only the browser cookie flow, recommended: %+v", x.Flows)
	}
	if resp := call(`{"method":"login.start","params":{"network":"x","flow_id":"password"}}`, nil); resp.OK {
		t.Fatal("the hidden username-and-password flow started")
	}

	var start struct {
		LoginID string `json:"login_id"`
		Step    struct {
			Type         string `json:"type"`
			StepID       string `json:"step_id"`
			Instructions string `json:"instructions"`
			Cookies      struct {
				URL               string `json:"url"`
				UserAgent         string `json:"user_agent"`
				WaitForURLPattern string `json:"wait_for_url_pattern"`
				Fields            []struct {
					ID       string `json:"id"`
					Required bool   `json:"required"`
					Sources  []struct {
						Type string `json:"type"`
						Name string `json:"name"`
					} `json:"sources"`
				} `json:"fields"`
			} `json:"cookies"`
		} `json:"step"`
	}
	if resp := call(`{"method":"login.start","params":{"network":"x"}}`, &start); !resp.OK {
		t.Fatalf("login.start: %s", resp.Error)
	}
	st := start.Step
	if st.Type != "cookies" || st.StepID != "fi.mau.twitter.login.enter_cookies" || st.Instructions != networks.XCookieInstructions {
		t.Fatalf("unexpected first step: %+v", st)
	}
	c := st.Cookies
	if !strings.HasPrefix(c.URL, "https://x.com/") || c.UserAgent != networks.XCookieUserAgent || c.WaitForURLPattern != networks.XSignedInPattern {
		t.Errorf("cookie step params: %+v", c)
	}
	got := map[string]string{}
	for _, f := range c.Fields {
		if f.Required && len(f.Sources) == 1 && f.Sources[0].Type == "cookie" {
			got[f.ID] = f.Sources[0].Name
		}
	}
	if len(got) != 2 || got["ct0"] != "ct0" || got["auth_token"] != "auth_token" {
		t.Errorf("cookie fields = %+v", c.Fields)
	}
	if resp := call(`{"method":"login.cancel","params":{"login_id":"`+start.LoginID+`"}}`, nil); !resp.OK {
		t.Fatalf("login.cancel: %s", resp.Error)
	}
}

// TestXNeverGetsBroadcasts checks that a person reachable only on X is not eligible for a broadcast, and
// that one with a WhatsApp chat too gets it there (outbound.md "Ban safety").
func TestXNeverGetsBroadcasts(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := context.Background()
	_ = c.Store.UpsertAccount(ctx, &store.Account{ID: "x:1", Kind: "chat", Network: "x"})
	addX := func(pid int64, native string) {
		ident, _, err := c.Store.EnsureIdentity(ctx, "x", native, "@x_"+native+":most.local")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = c.Store.DB.Exec(`INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto')`, pid, ident)
		conv, _, _ := c.Store.EnsureConversation(ctx, "!xdm-"+native+":most.local", "x:1", "dm")
		_ = c.Store.AddConversationIdentity(ctx, conv, ident)
		_, _ = c.Store.DB.Exec(`UPDATE most_conversation SET thread_kind = 'person', thread_person_id = ?, last_activity_ts = 9 WHERE id = ?`, pid, conv)
		if _, err = c.Store.InsertItem(ctx, &store.Item{AccountID: "x:1", ConversationID: conv, Kind: "message",
			NativeID: "$x" + native, TS: time.Now().Add(-time.Hour).UnixMilli(), Summary: "hi"}, false); err != nil {
			t.Fatal(err)
		}
	}
	// A person whose only chat is on X, and one with chats on WhatsApp and X.
	res, err := c.Store.DB.Exec(`INSERT INTO most_person (display_name) VALUES ('Only X')`)
	if err != nil {
		t.Fatal(err)
	}
	onlyX, _ := res.LastInsertId()
	addX(onlyX, "100")
	both := broadcastPerson(t, c, "Both Nets", "7", true)
	addX(both, "200")

	var pv broadcastPreview
	_ = json.Unmarshal(call(t, c, "broadcast.preview", map[string]any{"person_ids": []int64{onlyX, both}, "body": "Hi"}), &pv)
	byName := map[string]*broadcastPreviewRecipient{}
	for _, r := range pv.Recipients {
		byName[r.Name] = r
	}
	if r := byName["Only X"]; r == nil || r.Eligible || r.Reason != "X chats never get broadcasts" {
		t.Fatalf("only-X recipient = %+v", r)
	}
	if r := byName["Both Nets"]; r == nil || !r.Eligible || r.Network != "whatsapp" {
		t.Fatalf("recipient on WhatsApp and X = %+v", r)
	}
}
