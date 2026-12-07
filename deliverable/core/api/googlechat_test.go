//go:build !no_googlechat

package api

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	gchat "github.com/Deniel9204/mautrix-googlechat/pkg/connector"
	"maunium.net/go/mautrix/bridgev2/database"

	"most/core/localmx"
	"most/core/networks"
	"most/core/store"
)

// TestGoogleChatLoginFlow starts and stops the core with only Google Chat, not logged in: the
// connector starts on localmx, most offers the browser then the paste flow, both steps carry the
// account warning, and a login's cookies written to the database land in the secret store instead
// (chat-networks.md "Google Chat"). Nothing is submitted, so nothing talks to Google.
func TestGoogleChatLoginFlow(t *testing.T) {
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	core, err := New(Config{DataDir: t.TempDir(), LogLevel: "warn", Networks: []string{"googlechat"}})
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
	var gn *NetworkInfo
	for i := range nets {
		if nets[i].ID == "googlechat" {
			gn = &nets[i]
		}
	}
	if gn == nil || !gn.Running || gn.DisplayName != "Google Chat" || gn.NeedsConfig != "" || gn.StartError != "" {
		t.Fatalf("googlechat not running: %+v", gn)
	}
	if len(gn.Flows) != 2 || gn.Flows[0].ID != networks.GoogleChatBrowserFlowID || !gn.Flows[0].Recommended ||
		gn.Flows[1].ID != networks.GoogleChatPasteFlowID || gn.Flows[1].Recommended {
		t.Fatalf("googlechat flows: %+v", gn.Flows)
	}

	type step struct {
		Type         string `json:"type"`
		StepID       string `json:"step_id"`
		Instructions string `json:"instructions"`
		UserInput    struct {
			Fields []struct {
				ID   string `json:"id"`
				Type string `json:"type"`
			} `json:"fields"`
		} `json:"user_input"`
		Cookies struct {
			URL    string `json:"url"`
			Fields []struct {
				ID string `json:"id"`
			} `json:"fields"`
		} `json:"cookies"`
	}
	var start struct {
		LoginID string                  `json:"login_id"`
		Step    step                    `json:"step"`
		Desktop *networks.DesktopPages  `json:"desktop"`
		Picker  *networks.AccountPicker `json:"account_picker"`
	}
	for _, flow := range []string{networks.GoogleChatBrowserFlowID, networks.GoogleChatPasteFlowID} {
		start.LoginID, start.Step, start.Desktop, start.Picker = "", step{}, nil, nil
		if resp := call(`{"method":"login.start","params":{"network":"googlechat","flow_id":"`+flow+`"}}`, &start); !resp.OK {
			t.Fatalf("login.start %s: %s", flow, resp.Error)
		}
		st := start.Step
		if !strings.Contains(st.Instructions, networks.GoogleChatAccountWarning) {
			t.Errorf("%s step has no account warning: %q", flow, st.Instructions)
		}
		switch flow {
		case networks.GoogleChatBrowserFlowID:
			if st.Type != "cookies" || st.Cookies.URL != networks.GoogleChatSignInURL || len(st.Cookies.Fields) < 6 {
				t.Errorf("browser step = %+v", st)
			}
			if start.Desktop == nil || start.Desktop.URL != "https://chat.google.com/" || start.Desktop.UserAgent == "" {
				t.Errorf("desktop pages = %+v", start.Desktop)
			}
			if start.Picker == nil || start.Picker.UsableIndex != "0" || !start.Picker.Isolated || start.Picker.Probe == "" {
				t.Errorf("account picker = %+v", start.Picker)
			}
		case networks.GoogleChatPasteFlowID:
			if st.Type != "user_input" || len(st.UserInput.Fields) != 2 || st.UserInput.Fields[0].Type != "password" {
				t.Errorf("paste step = %+v", st)
			}
			if start.Desktop != nil {
				t.Errorf("a user input step names desktop pages: %+v", start.Desktop)
			}
		}
		if resp := call(`{"method":"login.cancel","params":{"login_id":"`+start.LoginID+`"}}`, nil); !resp.OK {
			t.Fatalf("login.cancel: %s", resp.Error)
		}
	}

	// A login row written the way bridgev2 writes it keeps no cookies in the database.
	h, err := core.bridge("googlechat")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err = h.br.GetUserByMXID(ctx, localmx.OwnerMXID); err != nil {
		t.Fatal(err)
	}
	const fakeSID = "g.a000example-sid"
	login := &database.UserLogin{ID: "1001", UserMXID: localmx.OwnerMXID, RemoteName: "alice@example.com",
		Metadata: &gchat.UserLoginMetadata{Cookies: map[string]string{"SID": fakeSID, "COMPASS": "dynamite-ui=example"}, Revision: 7}}
	if err = h.br.DB.UserLogin.Insert(ctx, login); err != nil {
		t.Fatal(err)
	}
	var meta string
	if err = core.db.RawDB.QueryRow(`SELECT metadata FROM user_login WHERE bridge_id = 'googlechat' AND id = '1001'`).Scan(&meta); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(meta, fakeSID) || strings.Contains(meta, "cookies") || !strings.Contains(meta, `"revision":7`) {
		t.Errorf("database metadata = %s", meta)
	}
	if kept, err := core.secrets.Get(networks.GoogleChatCookieKey("1001")); err != nil || !strings.Contains(kept, fakeSID) {
		t.Errorf("secret store = %q, %v", kept, err)
	}
	if err = h.br.DB.UserLogin.Delete(ctx, "1001"); err != nil {
		t.Fatal(err)
	}
	if _, err := core.secrets.Get(networks.GoogleChatCookieKey("1001")); err == nil {
		t.Error("deleting the login kept its cookies")
	}
}

// TestGoogleChatNeverGetsBroadcasts checks that a person reachable only on Google Chat is not
// eligible for a broadcast (outbound.md "Ban safety").
func TestGoogleChatNeverGetsBroadcasts(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := context.Background()
	_ = c.Store.UpsertAccount(ctx, &store.Account{ID: "googlechat:1", Kind: "chat", Network: "googlechat"})
	res, err := c.Store.DB.Exec(`INSERT INTO most_person (display_name) VALUES ('Only Google Chat')`)
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := res.LastInsertId()
	ident, _, err := c.Store.EnsureIdentity(ctx, "googlechat", "100", "@googlechat_100:most.local")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = c.Store.DB.Exec(`INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto')`, pid, ident)
	conv, _, _ := c.Store.EnsureConversation(ctx, "!gchatdm-100:most.local", "googlechat:1", "dm")
	_ = c.Store.AddConversationIdentity(ctx, conv, ident)
	_, _ = c.Store.DB.Exec(`UPDATE most_conversation SET thread_kind = 'person', thread_person_id = ?, last_activity_ts = 9 WHERE id = ?`, pid, conv)
	if _, err = c.Store.InsertItem(ctx, &store.Item{AccountID: "googlechat:1", ConversationID: conv, Kind: "message",
		NativeID: "$gchat100", TS: time.Now().Add(-time.Hour).UnixMilli(), Summary: "hi"}, false); err != nil {
		t.Fatal(err)
	}

	var pv broadcastPreview
	_ = json.Unmarshal(call(t, c, "broadcast.preview", map[string]any{"person_ids": []int64{pid}, "body": "Hi"}), &pv)
	if len(pv.Recipients) != 1 || pv.Recipients[0].Eligible || pv.Recipients[0].Reason != "Google Chat chats never get broadcasts" {
		t.Fatalf("recipients = %+v", pv.Recipients)
	}
}

// TestRedactsGoogleCookies checks that Google's session cookies never reach the log, in a Cookie
// header or as keys of a cookie map (login-and-health.md).
func TestRedactsGoogleCookies(t *testing.T) {
	line := `{"level":"debug","cookie_header":"COMPASS=dynamite-ui=abc; SIDCC=sidcc1; __Host-GAPS=gaps1; NID=keep","jar":{"SID":"sid1","HSID":"hsid1","OSID":"osid1"}}`
	out, err := redactLine([]byte(line))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"dynamite-ui=abc", "sidcc1", "gaps1", "sid1", "hsid1", "osid1"} {
		if strings.Contains(string(out), secret) {
			t.Errorf("%q left in %s", secret, out)
		}
	}
}
