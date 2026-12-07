package api

import (
	"encoding/json"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestArrivalsAPI sends a fake Quick Share folder listing and notification through the API: the
// file becomes a media item of quickshare:device that keeps its content URI, in the device's
// thread, and it never notifies.
func TestArrivalsAPI(t *testing.T) {
	// The core points TMPDIR and HOME into its data dir; restore them after.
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
	call := func(req string) any {
		t.Helper()
		var resp Response
		_ = json.Unmarshal(core.Call([]byte(req)), &resp)
		if !resp.OK {
			t.Fatalf("%s: %s", req, resp.Error)
		}
		return resp.Result
	}
	now := time.Now().UnixMilli()
	// The first scan of an empty folder, then one arrival with its notification.
	call(`{"method":"arrivals.sync","params":{"complete":true,"names":true,"files":[]}}`)
	res := call(`{"method":"arrivals.sync","params":{"complete":true,"names":true,
		"files":[{"uri":"content://media/external/file/42","name":"IMG_0042.jpg","mime":"image/jpeg","size":2048,"modified":` + itoa64(now-5000) + `,"width":4000,"height":3000}],
		"hints":[{"ts":` + itoa64(now) + `,"package":"com.samsung.android.app.sharelive","title":"Quick Share","text":"Received 1 file from Test Tablet"}]}}`).(map[string]any)
	if res["added"] != float64(1) {
		t.Fatalf("sync: %v", res)
	}

	mu.Lock()
	if len(added) != 1 {
		mu.Unlock()
		t.Fatalf("item.added events: %d", len(added))
	}
	evt := added[0]
	mu.Unlock()
	item := evt["item"].(map[string]any)
	if item["account_id"] != "quickshare:device" || item["kind"] != "message" || item["blob_ref"] != "content://media/external/file/42" ||
		item["summary"] != "Photo" || evt["notify"] == true {
		t.Fatalf("event: %v", evt)
	}

	threads, _ := json.Marshal(call(`{"method":"hub.list","params":{"limit":20}}`))
	if !strings.Contains(string(threads), "Quick Share · Test Tablet") {
		t.Fatalf("hub has no device thread: %s", threads)
	}

	call(`{"method":"arrivals.set_state","params":{"state":"off"}}`)
	call(`{"method":"account.remove","params":{"account_id":"quickshare:device"}}`)
	threads, _ = json.Marshal(call(`{"method":"hub.list","params":{"limit":20}}`))
	if strings.Contains(string(threads), "Quick Share") {
		t.Fatalf("hub still has the arrivals after removal: %s", threads)
	}
}
