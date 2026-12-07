package api

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"most/core/sources/gmail/gmailtest"
)

// TestGmailAppPasswordLogin logs in through the generic login API against a fake Gmail, then checks
// that the account syncs, the app password stays out of the database and the log, and the account
// comes back after a restart.
func TestGmailAppPasswordLogin(t *testing.T) {
	const addr, pass = "me.test@gmail.com", "abcdefghijklmnop"
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	f := gmailtest.New(t, addr, pass)
	firstUID := f.Add(&gmailtest.Msg{ThrID: 42, Labels: []string{`\Inbox`}, Raw: []byte("From: Nadja <nadja@example.com>\r\nTo: " + addr +
		"\r\nSubject: Coffee?\r\nMessage-ID: <c1@example.com>\r\nDate: Mon, 16 Nov 2026 10:00:00 +0000\r\n\r\nTomorrow at 10?\r\n")})
	testGmailServers = gmailServers{imap: f.Addr(), smtp: "127.0.0.1:1", plain: true}
	t.Cleanup(func() { testGmailServers = gmailServers{} })
	pdf := "%PDF-1.4 attachment body"
	f.Add(&gmailtest.Msg{ThrID: 43, Labels: []string{`\Inbox`}, Raw: []byte("From: Nadja <nadja@example.com>\r\nTo: " + addr +
		"\r\nSubject: Invoice\r\nMessage-ID: <inv1@example.com>\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=b\r\n\r\n" +
		"--b\r\nContent-Type: text/plain\r\n\r\nAttached.\r\n--b\r\nContent-Type: application/pdf\r\nContent-Disposition: attachment; filename=\"../in voice.pdf\"\r\n" +
		"Content-Transfer-Encoding: base64\r\n\r\n" + base64.StdEncoding.EncodeToString([]byte(pdf)) + "\r\n--b--\r\n")})
	dir := t.TempDir()
	start := func() *Core {
		core, err := New(Config{DataDir: dir, LogLevel: "debug", Networks: []string{"none"}})
		if err != nil {
			t.Fatal(err)
		}
		return core
	}
	core := start()
	call := func(c *Core, req string) Response {
		t.Helper()
		var resp Response
		if err := json.Unmarshal(c.Call([]byte(req)), &resp); err != nil {
			t.Fatal(err)
		}
		return resp
	}
	step := func(resp Response) (*LoginStepResponse, string) {
		t.Helper()
		if !resp.OK {
			t.Fatalf("login call failed: %s", resp.Error)
		}
		raw, _ := json.Marshal(resp.Result)
		var out LoginStepResponse
		_ = json.Unmarshal(raw, &out)
		var generic struct {
			Step struct {
				Type         string `json:"type"`
				StepID       string `json:"step_id"`
				Instructions string `json:"instructions"`
				UserInput    struct {
					Fields []struct {
						ID string `json:"id"`
					} `json:"fields"`
				} `json:"user_input"`
			} `json:"step"`
		}
		_ = json.Unmarshal(raw, &generic)
		if !out.Done && len(generic.Step.UserInput.Fields) != 2 {
			t.Fatalf("expected the address and app password fields: %s", raw)
		}
		return &out, generic.Step.Instructions
	}

	nets := call(core, `{"method":"networks.list"}`)
	if raw, _ := json.Marshal(nets.Result); !strings.Contains(string(raw), `"id":"gmail"`) {
		t.Fatalf("Gmail is not offered: %s", raw)
	}
	s, instr := step(call(core, `{"method":"login.start","params":{"network":"gmail","flow_id":"app_password"}}`))
	if !strings.Contains(instr, "apppasswords") {
		t.Fatalf("instructions: %q", instr)
	}
	s, instr = step(call(core, `{"method":"login.submit","params":{"login_id":"`+s.LoginID+`","step_id":"most.gmail.app_password","input":{"email":"`+addr+`","app_password":"wrongwrongwrongw"}}}`))
	if s.Done || !strings.Contains(instr, "did not accept") {
		t.Fatalf("a wrong password must ask again: %q", instr)
	}
	s, _ = step(call(core, `{"method":"login.submit","params":{"login_id":"`+s.LoginID+`","step_id":"most.gmail.app_password","input":{"email":"`+addr+`","app_password":"abcd efgh ijkl mnop"}}}`))
	if !s.Done {
		t.Fatal("login did not complete")
	}
	accs := call(core, `{"method":"accounts.list"}`)
	if raw, _ := json.Marshal(accs.Result); !strings.Contains(string(raw), `"id":"gmail:`+addr+`"`) || !strings.Contains(string(raw), `"kind":"email"`) {
		t.Fatalf("accounts: %s", raw)
	}
	waitHub := func(c *Core) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			raw, _ := json.Marshal(call(c, `{"method":"hub.list","params":{"limit":10}}`).Result)
			if strings.Contains(string(raw), `"title":"Coffee?"`) && strings.Contains(string(raw), `Tomorrow at 10?`) {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatal("the Gmail thread did not reach the hub")
	}
	waitHub(core)
	deadline := time.Now()
	var itemID int64
	_ = core.Store.DB.QueryRow(`SELECT id FROM most_item WHERE kind = 'email'`).Scan(&itemID)
	html := call(core, fmt.Sprintf(`{"method":"email.html","params":{"item_id":%d}}`, itemID))
	if raw, _ := json.Marshal(html.Result); !html.OK || !strings.Contains(string(raw), "Tomorrow at 10?") {
		t.Fatalf("email.html: %s %s", raw, html.Error)
	}
	if r := call(core, fmt.Sprintf(`{"method":"email.remote_images","params":{"item_ids":[%d],"always":true}}`, itemID)); !r.OK {
		t.Fatalf("email.remote_images: %s", r.Error)
	}
	html = call(core, fmt.Sprintf(`{"method":"email.html","params":{"item_id":%d}}`, itemID))
	if raw, _ := json.Marshal(html.Result); !strings.Contains(string(raw), `"always_remote":true`) || !strings.Contains(string(raw), "img-src data: https: http:") {
		t.Fatalf("always for this sender is not applied: %s", raw)
	}
	if r := call(core, fmt.Sprintf(`{"method":"email.view_height","params":{"item_id":%d,"key":"main/false","width":360,"height":412,"zoom":60}}`, itemID)); !r.OK {
		t.Fatalf("email.view_height: %s", r.Error)
	}
	if it, _ := core.Store.GetItem(core.ctx, itemID); !strings.Contains(string(it.Payload), `"view_heights":{"main/false":{"w":360,"h":412,"z":60}}`) {
		t.Fatalf("height not stored: %s", it.Payload)
	}
	// The composer's "Email · <address>" entries: the sender's person has their address with this
	// account as its default.
	var personID int64
	deadline = time.Now().Add(10 * time.Second)
	for personID == 0 && time.Now().Before(deadline) {
		_ = core.Store.DB.QueryRow(`SELECT pi.person_id FROM most_person_identity pi JOIN most_identity i ON i.id = pi.identity_id
			WHERE i.network = 'gmail' AND i.native_id = 'nadja@example.com'`).Scan(&personID)
		time.Sleep(30 * time.Millisecond)
	}
	addrs := call(core, fmt.Sprintf(`{"method":"email.addresses","params":{"person_id":%d}}`, personID))
	if raw, _ := json.Marshal(addrs.Result); !addrs.OK || !strings.Contains(string(raw), `"address":"nadja@example.com"`) || !strings.Contains(string(raw), `"default_account_id":"gmail:`+addr+`"`) {
		t.Fatalf("email.addresses: %s %s", raw, addrs.Error)
	}
	// The approval belongs to the person, shows in their profile and can be revoked there.
	status := call(core, fmt.Sprintf(`{"method":"email.remote_images_person","params":{"person_id":%d}}`, personID))
	if raw, _ := json.Marshal(status.Result); !status.OK || !strings.Contains(string(raw), `"always_remote":true`) {
		t.Fatalf("person approval: %s %s", raw, status.Error)
	}
	call(core, fmt.Sprintf(`{"method":"email.remote_images_person","params":{"person_id":%d,"revoke":true}}`, personID))
	html = call(core, fmt.Sprintf(`{"method":"email.html","params":{"item_id":%d}}`, itemID))
	if raw, _ := json.Marshal(html.Result); !strings.Contains(string(raw), `"always_remote":false`) {
		t.Fatalf("revoke did not apply: %s", raw)
	}
	sent := call(core, `{"method":"email.compose","params":{"to":["nadja@example.com"],"subject":"Coffee again?","body":"Next week?"}}`)
	if raw, _ := json.Marshal(sent.Result); !sent.OK || !strings.Contains(string(raw), `"account_id":"gmail:`+addr+`"`) || !strings.Contains(string(raw), `"send_status":"pending"`) {
		t.Fatalf("email.compose: %s %s", raw, sent.Error)
	}
	reply := call(core, fmt.Sprintf(`{"method":"email.compose","params":{"reply_to_item_id":%d,"body":"Yes"}}`, itemID))
	if raw, _ := json.Marshal(reply.Result); !reply.OK || !strings.Contains(string(raw), `Re: Coffee?`) {
		t.Fatalf("email.compose reply: %s %s", raw, reply.Error)
	}
	// Attachments: listed, previewed only from the cached MIME, fetched over IMAP when not cached.
	var invoiceID int64
	_ = core.Store.DB.QueryRow(`SELECT id FROM most_item WHERE kind = 'email' AND summary LIKE 'Invoice%'`).Scan(&invoiceID)
	atts := call(core, fmt.Sprintf(`{"method":"email.attachments","params":{"item_id":%d}}`, invoiceID))
	if raw, _ := json.Marshal(atts.Result); !atts.OK || !strings.Contains(string(raw), `"part":"2"`) || !strings.Contains(string(raw), `"cached":true`) {
		t.Fatalf("email.attachments: %s %s", raw, atts.Error)
	}
	got := call(core, fmt.Sprintf(`{"method":"email.attachment","params":{"item_id":%d,"part":"2","preview":true}}`, invoiceID))
	var att struct {
		Path string `json:"path"`
	}
	raw, _ := json.Marshal(got.Result)
	_ = json.Unmarshal(raw, &att)
	if data, err := os.ReadFile(att.Path); !got.OK || err != nil || string(data) != pdf || filepath.Base(att.Path) != "in voice.pdf" ||
		!strings.HasPrefix(att.Path, filepath.Join(dir, "blobs", "files")) {
		t.Fatalf("email.attachment: %s %s %v", raw, got.Error, err)
	}
	// Without the cached MIME, a preview never downloads, and a tap fetches the part over IMAP.
	it, _ := core.Store.GetItem(core.ctx, invoiceID)
	blobPath, _ := core.blobs.PathFor(core.blobs.URI(it.BlobRef))
	_ = os.Remove(blobPath)
	_ = os.RemoveAll(filepath.Dir(filepath.Dir(att.Path)))
	if r := call(core, fmt.Sprintf(`{"method":"email.attachment","params":{"item_id":%d,"part":"2","preview":true}}`, invoiceID)); r.OK {
		t.Fatal("a preview downloaded")
	}
	fetchesBefore := f.PartFetches()
	got = call(core, fmt.Sprintf(`{"method":"email.attachment","params":{"item_id":%d,"part":"2"}}`, invoiceID))
	raw, _ = json.Marshal(got.Result)
	_ = json.Unmarshal(raw, &att)
	if data, err := os.ReadFile(att.Path); !got.OK || err != nil || string(data) != pdf || f.PartFetches() <= fetchesBefore {
		t.Fatalf("email.attachment over IMAP: %s %s %v", raw, got.Error, err)
	}
	labels := call(core, fmt.Sprintf(`{"method":"email.labels","params":{"conversation_id":%d}}`, convOf(core, itemID)))
	if raw, _ := json.Marshal(labels.Result); !labels.OK || !strings.Contains(string(raw), `"Work"`) || !strings.Contains(string(raw), `"archive"`) {
		t.Fatalf("email.labels: %s %s", raw, labels.Error)
	}
	if r := call(core, fmt.Sprintf(`{"method":"email.action","params":{"item_id":%d,"action":"star"}}`, itemID)); !r.OK {
		t.Fatalf("email.action: %s", r.Error)
	}
	if r := call(core, fmt.Sprintf(`{"method":"email.action","params":{"item_id":%d,"action":"explode"}}`, itemID)); r.OK {
		t.Fatal("an unknown action is accepted")
	}
	deadline = time.Now().Add(10 * time.Second)
	for !slices.Contains(f.FlagsOf(firstUID), `\Flagged`) && time.Now().Before(deadline) {
		time.Sleep(30 * time.Millisecond)
	}
	if !slices.Contains(f.FlagsOf(firstUID), `\Flagged`) {
		t.Fatal("the star did not reach Gmail")
	}
	core.Shutdown()

	for _, name := range []string{"most.db", "most.db-wal", "settings.json", filepath.Join("logs", "most.log")} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err == nil && bytes.Contains(data, []byte(pass)) {
			t.Fatalf("the app password leaked into %s", name)
		}
	}
	if data, err := os.ReadFile(filepath.Join(dir, "secrets.json")); err != nil || !bytes.Contains(data, []byte(pass)) {
		t.Fatalf("the app password is not in the secret store: %v", err)
	}

	// After a restart the account reconnects from the secret store.
	before := f.Logins()
	core = start()
	defer core.Shutdown()
	deadline = time.Now().Add(10 * time.Second)
	for f.Logins() == before && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if f.Logins() == before {
		t.Fatal("the account did not reconnect after a restart")
	}
}

func convOf(c *Core, itemID int64) int64 {
	it, _ := c.Store.GetItem(c.ctx, itemID)
	if it == nil {
		return 0
	}
	return it.ConversationID
}
