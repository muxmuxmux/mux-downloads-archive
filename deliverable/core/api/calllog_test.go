package api

import (
	"encoding/json"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestCallLogAPI sends a fake call log through the API: the calls become call items of the
// androidcalllog:device account, a missed call notifies only once the user turned that on.
func TestCallLogAPI(t *testing.T) {
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	core, err := New(Config{DataDir: t.TempDir(), LogLevel: "warn", Networks: []string{"whatsapp"}})
	if err != nil {
		t.Fatal(err)
	}
	defer core.Shutdown()
	var mu sync.Mutex
	var added []map[string]any
	core.SetEventHandler(func(data []byte) {
		var m map[string]any
		if json.Unmarshal(data, &m) == nil && m["type"] == "item.added" {
			mu.Lock()
			added = append(added, m)
			mu.Unlock()
		}
	})
	call := func(req string) map[string]any {
		t.Helper()
		var resp Response
		_ = json.Unmarshal(core.Call([]byte(req)), &resp)
		if !resp.OK {
			t.Fatalf("%s: %s", req, resp.Error)
		}
		m, _ := resp.Result.(map[string]any)
		return m
	}
	now := time.Now().UnixMilli()
	row := func(id, typ int, ago time.Duration) string {
		return `{"id":` + itoa(id) + `,"number":"613 555 0100","type":` + itoa(typ) + `,"date":` + itoa64(now-ago.Milliseconds()) + `,"duration":0}`
	}
	if st := call(`{"method":"calllog.state"}`); st["last_id"] != float64(0) || st["full_due"] != true || st["notify_missed"] != false {
		t.Fatalf("state before: %v", st)
	}
	res := call(`{"method":"calllog.sync","params":{"region":"CA","full":true,"calls":[` + row(1, 3, time.Minute) + `]}}`)
	if res["added"] != float64(1) || res["last_id"] != float64(1) {
		t.Fatalf("sync: %v", res)
	}
	call(`{"method":"calllog.set_notify","params":{"on":true}}`)
	call(`{"method":"calllog.sync","params":{"region":"CA","calls":[` + row(2, 3, time.Minute) + `]}}`)
	if st := call(`{"method":"calllog.state"}`); st["last_id"] != float64(2) || st["full_due"] != false || st["notify_missed"] != true {
		t.Fatalf("state after: %v", st)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(added) != 2 {
		t.Fatalf("item.added events: %d", len(added))
	}
	for i, evt := range added {
		item := evt["item"].(map[string]any)
		info, _ := evt["call"].(map[string]any)
		if item["kind"] != "call" || item["account_id"] != "androidcalllog:device" || !strings.HasPrefix(item["summary"].(string), "Missed call") || info["state"] != "missed" {
			t.Errorf("event %d: %v / %v", i, item, info)
		}
	}
	if added[0]["notify"] == true || added[1]["notify"] != true {
		t.Errorf("notify: %v, %v", added[0]["notify"], added[1]["notify"])
	}
}

func itoa(n int) string { return itoa64(int64(n)) }
