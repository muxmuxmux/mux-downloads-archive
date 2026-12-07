//go:build !no_line

package api

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	lineconnector "github.com/beeper/line/pkg/connector"
	"maunium.net/go/mautrix/bridgev2"

	"most/core/networks"
	"most/core/store"
)

// TestLineLoginFlow starts and stops the core with only LINE, not logged in: the connector starts on
// localmx, most offers QR code then email and password, and the email step carries most's password
// note (chat-networks.md "LINE"). Only the email flow is started, because its first step is local;
// starting the QR flow would ask LINE for a session.
func TestLineLoginFlow(t *testing.T) {
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	core, err := New(Config{DataDir: t.TempDir(), LogLevel: "warn", Networks: []string{"line"}})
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
	var ln *NetworkInfo
	for i := range nets {
		if nets[i].ID == "line" {
			ln = &nets[i]
		}
	}
	if ln == nil || !ln.Running || ln.DisplayName != "LINE" || ln.NeedsConfig != "" || ln.StartError != "" {
		t.Fatalf("line not running: %+v", ln)
	}
	if len(ln.Flows) != 2 || ln.Flows[0].Name != "QR code" || !ln.Flows[0].Recommended || ln.Flows[0].Reason == "" ||
		ln.Flows[1].Name != "Email and password" || ln.Flows[1].Recommended {
		t.Fatalf("line flows: %+v", ln.Flows)
	}

	var start struct {
		LoginID string `json:"login_id"`
		Step    struct {
			Type         string `json:"type"`
			StepID       string `json:"step_id"`
			Instructions string `json:"instructions"`
			UserInput    struct {
				Fields []struct {
					ID   string `json:"id"`
					Type string `json:"type"`
				} `json:"fields"`
			} `json:"user_input"`
		} `json:"step"`
	}
	if resp := call(`{"method":"login.start","params":{"network":"line","flow_id":"`+ln.Flows[1].ID+`"}}`, &start); !resp.OK {
		t.Fatalf("login.start: %s", resp.Error)
	}
	st := start.Step
	if st.Type != "user_input" || st.StepID != "dev.highest.matrix.line.enter_creds" || !strings.Contains(st.Instructions, networks.LinePasswordHint) {
		t.Fatalf("unexpected first step: %+v", st)
	}
	if f := st.UserInput.Fields; len(f) != 2 || f[0].ID != "email" || f[1].ID != "password" || f[1].Type != "password" {
		t.Errorf("fields = %+v", f)
	}
	if resp := call(`{"method":"login.cancel","params":{"login_id":"`+start.LoginID+`"}}`, nil); !resp.OK {
		t.Fatalf("login.cancel: %s", resp.Error)
	}
}

// TestLineNeverGetsBroadcasts checks that a person reachable only on LINE is not eligible for a broadcast
// (outbound.md "Ban safety").
func TestLineNeverGetsBroadcasts(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := context.Background()
	_ = c.Store.UpsertAccount(ctx, &store.Account{ID: "line:1", Kind: "chat", Network: "line"})
	res, err := c.Store.DB.Exec(`INSERT INTO most_person (display_name) VALUES ('Only LINE')`)
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := res.LastInsertId()
	ident, _, err := c.Store.EnsureIdentity(ctx, "line", "u100", "@line_u100:most.local")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = c.Store.DB.Exec(`INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto')`, pid, ident)
	conv, _, _ := c.Store.EnsureConversation(ctx, "!linedm-u100:most.local", "line:1", "dm")
	_ = c.Store.AddConversationIdentity(ctx, conv, ident)
	_, _ = c.Store.DB.Exec(`UPDATE most_conversation SET thread_kind = 'person', thread_person_id = ?, last_activity_ts = 9 WHERE id = ?`, pid, conv)
	if _, err = c.Store.InsertItem(ctx, &store.Item{AccountID: "line:1", ConversationID: conv, Kind: "message",
		NativeID: "$line100", TS: time.Now().Add(-time.Hour).UnixMilli(), Summary: "hi"}, false); err != nil {
		t.Fatal(err)
	}

	var pv broadcastPreview
	_ = json.Unmarshal(call(t, c, "broadcast.preview", map[string]any{"person_ids": []int64{pid}, "body": "Hi"}), &pv)
	if len(pv.Recipients) != 1 || pv.Recipients[0].Eligible || pv.Recipients[0].Reason != "LINE chats never get broadcasts" {
		t.Fatalf("recipients = %+v", pv.Recipients)
	}
}

// TestLineNeverSearched checks that people search never calls LINE's connector search, which looks
// each query up as a LINE ID (directory.md "Directory sources").
func TestLineNeverSearched(t *testing.T) {
	login := &bridgev2.UserLogin{Client: &lineconnector.LineClient{}}
	if (&bridgeTarget{network: "line", login: login}).CanSearch() {
		t.Error("LINE search is on")
	}
	if !(&bridgeTarget{network: "other", login: login}).CanSearch() {
		t.Error("the LINE client should implement user search")
	}
}
