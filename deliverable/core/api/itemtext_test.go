package api

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"most/core/store"
)

// TestItemTextsAPI stores a transcript, a translation and settings through the request router, as
// the UI does after running its on-device engines, and checks the change events.
func TestItemTextsAPI(t *testing.T) {
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	core, err := New(Config{DataDir: t.TempDir(), LogLevel: "warn"})
	if err != nil {
		t.Fatal(err)
	}
	defer core.Shutdown()
	var mu sync.Mutex
	var events []string
	ready := make(chan struct{}, 1)
	core.SetEventHandler(func(data []byte) {
		s := string(data)
		if strings.Contains(s, `"core.ready"`) {
			ready <- struct{}{}
		}
		if strings.Contains(s, `"item.text_changed"`) || strings.Contains(s, `"prefs.changed"`) {
			mu.Lock()
			events = append(events, s)
			mu.Unlock()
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

	ctx := core.ctx
	convID, _, err := core.Store.EnsureConversation(ctx, "!voice:most.local", "telegram:1", "dm")
	if err != nil {
		t.Fatal(err)
	}
	it := &store.Item{AccountID: "telegram:1", ConversationID: convID, Kind: "message", NativeID: "$v1", TS: 1, Summary: "Voice message"}
	if _, err = core.Store.InsertItem(ctx, it, false); err != nil {
		t.Fatal(err)
	}

	if resp := call(fmt.Sprintf(`{"method":"item.text.put","params":{"item_id":%d,"kind":"transcript","lang":"sk","text":"  Ahoj  ","engine":"whisper/ggml-base-q5_1"}}`, it.ID)); !resp.OK {
		t.Fatalf("put: %s", resp.Error)
	}
	if resp := call(fmt.Sprintf(`{"method":"item.text.put","params":{"item_id":%d,"kind":"nope","text":"x"}}`, it.ID)); resp.OK {
		t.Fatal("an unknown kind should fail")
	}
	resp := call(fmt.Sprintf(`{"method":"item.texts","params":{"item_ids":[%d]}}`, it.ID))
	raw, _ := json.Marshal(resp.Result)
	var texts []store.ItemText
	_ = json.Unmarshal(raw, &texts)
	if !resp.OK || len(texts) != 1 || texts[0].Text != "Ahoj" || texts[0].Lang != "sk" {
		t.Fatalf("texts: %s %s", raw, resp.Error)
	}
	if resp = call(fmt.Sprintf(`{"method":"item.text.delete","params":{"item_id":%d,"kind":"transcript"}}`, it.ID)); !resp.OK {
		t.Fatalf("delete: %s", resp.Error)
	}

	if resp = call(fmt.Sprintf(`{"method":"prefs.set","params":{"conversation_id":%d,"key":"translate.send","value":"sk"}}`, convID)); !resp.OK {
		t.Fatalf("prefs.set: %s", resp.Error)
	}
	if resp = call(`{"method":"prefs.set","params":{"key":"transcribe.auto","value":"1"}}`); !resp.OK {
		t.Fatalf("global prefs.set: %s", resp.Error)
	}
	resp = call(fmt.Sprintf(`{"method":"prefs.get","params":{"conversation_id":%d}}`, convID))
	if raw, _ = json.Marshal(resp.Result); !resp.OK || string(raw) != `{"translate.send":"sk"}` {
		t.Fatalf("conversation prefs: %s %s", raw, resp.Error)
	}
	resp = call(`{"method":"prefs.get"}`)
	if raw, _ = json.Marshal(resp.Result); !resp.OK || string(raw) != `{"transcribe.auto":"1"}` {
		t.Fatalf("global prefs: %s %s", raw, resp.Error)
	}
	if resp = call(`{"method":"prefs.get","params":{"conversation_id":999}}`); resp.OK {
		t.Fatal("prefs of a missing conversation should fail")
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		n := len(events)
		mu.Unlock()
		if n >= 4 || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(events) != 4 || !strings.Contains(events[0], fmt.Sprintf(`"item_id":%d`, it.ID)) || !strings.Contains(events[2], `"translate.send"`) {
		t.Errorf("events: %v", events)
	}
}
