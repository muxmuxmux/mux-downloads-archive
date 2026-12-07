package api

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestCoreStartsLinkedNetworks starts every linked network on one shared database (no logins, so
// nothing connects to a network) and exercises the request router.
func TestCoreStartsLinkedNetworks(t *testing.T) {
	dir := t.TempDir()
	// New points TMPDIR (and HOME if unset) at the core's folders; restore them for later tests.
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	core, err := New(Config{DataDir: dir, LogLevel: "warn"})
	if err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{}, 1)
	core.SetEventHandler(func(data []byte) {
		if strings.Contains(string(data), `"core.ready"`) {
			ready <- struct{}{}
		}
	})
	select {
	case <-ready:
	case <-time.After(60 * time.Second):
		t.Fatal("core did not become ready")
	}

	call := func(req string) Response {
		t.Helper()
		var resp Response
		if err := json.Unmarshal(core.Call([]byte(req)), &resp); err != nil {
			t.Fatal(err)
		}
		return resp
	}

	resp := call(`{"method":"networks.list"}`)
	if !resp.OK {
		t.Fatalf("networks.list: %s", resp.Error)
	}
	raw, _ := json.Marshal(resp.Result)
	var nets []NetworkInfo
	_ = json.Unmarshal(raw, &nets)
	byID := map[string]NetworkInfo{}
	for _, n := range nets {
		byID[n.ID] = n
	}
	for _, id := range []string{"whatsapp", "messenger", "gmessages", "linkedin", "slack"} {
		n, ok := byID[id]
		if !ok || !n.Running || len(n.Flows) == 0 {
			t.Errorf("%s not running with login flows: %+v", id, n)
		}
	}
	if d := byID["discord"]; d.Capabilities == nil || d.Capabilities.Broadcasts.Supported || d.Capabilities.Broadcasts.Reason == "" {
		t.Errorf("networks.list must carry Discord's capabilities with its broadcast refusal: %+v", d.Capabilities)
	}
	if tg := byID["telegram"]; tg.Running || tg.NeedsConfig != "telegram_api_keys" {
		t.Errorf("telegram should wait for API keys: %+v", tg)
	}

	if resp = call(`{"method":"hub.list","params":{"limit":10}}`); !resp.OK {
		t.Fatalf("hub.list: %s", resp.Error)
	}
	if resp = call(`{"method":"accounts.list"}`); !resp.OK {
		t.Fatalf("accounts.list: %s", resp.Error)
	}
	// No logins, so a wake check has nothing to check.
	resp = call(`{"method":"device.state","params":{"screen_on":true,"network":"wifi","reason":"network","wake":true}}`)
	if !resp.OK {
		t.Fatalf("device.state: %s", resp.Error)
	}
	if raw, _ := json.Marshal(resp.Result); string(raw) != `{"checked":0,"reset":0}` {
		t.Errorf("device.state with no logins = %s", raw)
	}
	// XMPP and Bonjour run without logins; without a Bonjour account nothing wants the Wi-Fi link,
	// and handing one over starts nothing (xmpp.md "Bonjour chat").
	for _, id := range []string{"xmpp", "bonjour"} {
		if n, ok := byID[id]; !ok || !n.Running || len(n.Flows) != 1 {
			t.Errorf("%s not running with one login flow: %+v", id, n)
		}
	}
	resp = call(`{"method":"lan.status"}`)
	if raw, _ := json.Marshal(resp.Result); !resp.OK || string(raw) != `{"always":false,"networks":[],"want":false}` {
		t.Errorf("lan.status = %s %s", raw, resp.Error)
	}
	resp = call(`{"method":"lan.link","params":{"active":true,"interface":"wlan0","index":30,"ipv4":["192.0.2.7"]}}`)
	if raw, _ := json.Marshal(resp.Result); !resp.OK || string(raw) != `{"active":true,"networks":1}` {
		t.Errorf("lan.link = %s %s", raw, resp.Error)
	}
	if resp = call(`{"method":"lan.link","params":{"active":false}}`); !resp.OK {
		t.Errorf("lan.link off: %s", resp.Error)
	}
	if resp = call(`{"method":"search","params":{"query":"hello"}}`); !resp.OK {
		t.Fatalf("search: %s", resp.Error)
	}
	for _, req := range []string{
		`{"method":"hub.threads","params":{"limit":10,"kinds":["person"]}}`,
		`{"method":"people.search","params":{"query":"nadja"}}`,
		`{"method":"people.suggestions"}`,
		`{"method":"people.clusters"}`,
		`{"method":"people.ops"}`,
		`{"method":"hub.reorder_pins","params":{"thread_ids":[]}}`,
	} {
		if resp = call(req); !resp.OK {
			t.Fatalf("%s: %s", req, resp.Error)
		}
	}
	for _, req := range []string{
		`{"method":"person.get","params":{"person_id":999}}`,
		`{"method":"hub.pin","params":{"thread_id":"bogus"}}`,
		`{"method":"people.merge","params":{"identity_ids":[]}}`,
		`{"method":"people.cluster_merge","params":{"person_ids":[999]}}`,
		`{"method":"people.cluster_dismiss","params":{"person_ids":[998,999]}}`,
	} {
		if resp = call(req); resp.OK {
			t.Fatalf("%s should fail", req)
		}
	}
	if resp = call(`{"method":"nope"}`); resp.OK {
		t.Fatal("unknown method succeeded")
	}
	if resp = call(`not json`); resp.OK {
		t.Fatal("invalid JSON succeeded")
	}
	if resp = call(`{"method":"channel.send","params":{"conversation_id":999,"text":"x"}}`); resp.OK {
		t.Fatal("send to a missing conversation succeeded")
	}

	// New conversations: with no logins nothing can be started, and the reasons say why.
	resp = call(`{"method":"chat.capabilities"}`)
	if !resp.OK {
		t.Fatalf("chat.capabilities: %s", resp.Error)
	}
	raw, _ = json.Marshal(resp.Result)
	var caps []NetworkChatCaps
	_ = json.Unmarshal(raw, &caps)
	capsBy := map[string]NetworkChatCaps{}
	for _, c := range caps {
		capsBy[c.Network] = c
	}
	if wa := capsBy["whatsapp"]; wa.StartChat || wa.StartReason != "Not logged in to WhatsApp" {
		t.Errorf("whatsapp caps: %+v", wa)
	}
	if tg := capsBy["telegram"]; tg.StartChat || !strings.Contains(tg.StartReason, "isn't running") {
		t.Errorf("telegram caps: %+v", tg)
	}
	for _, req := range []string{
		`{"method":"chat.start","params":{"identity_id":999}}`,
		`{"method":"chat.create_group","params":{"network":"whatsapp","identity_ids":[]}}`,
	} {
		if resp = call(req); resp.OK {
			t.Fatalf("%s should fail", req)
		}
	}
	identID, _, err := core.Store.EnsureIdentity(core.ctx, "whatsapp", "16135550123", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = core.people.Recompute(core.ctx); err != nil {
		t.Fatal(err)
	}
	var personID int64
	if err = core.Store.DB.QueryRow(`SELECT person_id FROM most_person_identity WHERE identity_id = ?`, identID).Scan(&personID); err != nil {
		t.Fatal(err)
	}
	resp = call(`{"method":"person.get","params":{"person_id":` + strconv.FormatInt(personID, 10) + `}}`)
	if !resp.OK {
		t.Fatalf("person.get: %s", resp.Error)
	}
	raw, _ = json.Marshal(resp.Result)
	var pv struct {
		NewChats []NewChatOption `json:"new_chats"`
	}
	_ = json.Unmarshal(raw, &pv)
	if len(pv.NewChats) != 1 || pv.NewChats[0].Network != "whatsapp" || pv.NewChats[0].Available || pv.NewChats[0].IdentityID != identID {
		t.Errorf("new chats: %+v", pv.NewChats)
	}
	if resp = call(`{"method":"chat.start","params":{"identity_id":` + strconv.FormatInt(identID, 10) + `}}`); resp.OK || resp.Error != "Not logged in to WhatsApp" {
		t.Errorf("chat.start without a login: %+v", resp)
	}
	core.Shutdown()

	// Restarting on the same database must work (schemas already upgraded).
	core2, err := New(Config{DataDir: dir, LogLevel: "warn", Networks: []string{"whatsapp"}})
	if err != nil {
		t.Fatal(err)
	}
	core2.Shutdown()
}
