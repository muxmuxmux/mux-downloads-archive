package api

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestGPhotosAPI imports a fictional Takeout part through the API by its path, as the app hands a
// picked file's descriptor: the part is read in the background, the status counts it, a folder
// listing no longer asks for it, and Forget empties the index.
func TestGPhotosAPI(t *testing.T) {
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	core, err := New(Config{DataDir: t.TempDir(), LogLevel: "warn", Networks: []string{"whatsapp"}})
	if err != nil {
		t.Fatal(err)
	}
	defer core.Shutdown()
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
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for name, data := range map[string]string{
		"Takeout/Google Photos/Photos from 2026/IMG_0001.jpg": strings.Repeat("x", 4096),
		"Takeout/Google Photos/Photos from 2026/IMG_0001.jpg.supplemental-metadata.json": `{"title":"IMG_0001.jpg","photoTakenTime":{"timestamp":"1786000000"},` +
			`"geoData":{"latitude":48.2085,"longitude":16.3721},"people":[{"name":"Alice Ford"},{"name":"Bob Roe"}]}`,
	} {
		_ = tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg})
		_, _ = tw.Write([]byte(data))
	}
	_ = tw.Close()
	_ = zw.Close()
	path := filepath.Join(t.TempDir(), "takeout-20261124T000000Z-001.tgz")
	if err = os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	pj, _ := json.Marshal(path)
	if res := call(`{"method":"gphotos.import","params":{"path":` + string(pj) + `,"name":"takeout-20261124T000000Z-001.tgz","origin":"file"}}`); res["queued"] != true {
		t.Fatalf("import: %v", res)
	}
	var stats map[string]any
	for i := 0; i < 100; i++ {
		st := call(`{"method":"gphotos.status"}`)
		stats = st["stats"].(map[string]any)
		if stats["photos"] == float64(1) && st["busy"] == false {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if stats["photos"] != float64(1) || stats["people"] != float64(2) || stats["with_geo"] != float64(1) {
		t.Fatalf("stats %v", stats)
	}
	listing := `{"method":"gphotos.folder","params":{"files":[` +
		`{"uri":"content://x/1","name":"takeout-20261124T000000Z-001.tgz","size":` + itoa64(int64(buf.Len())) + `},` +
		`{"uri":"content://x/2","name":"takeout-20261124T000000Z-002.zip","size":10},` +
		`{"uri":"content://x/3","name":"holiday.zip","size":10}]}}`
	read := call(listing)["read"].([]any)
	if len(read) != 1 || read[0] != "content://x/2" {
		t.Errorf("folder: %v", read)
	}
	// A part whose read failed is not read again on every look, only on Import now.
	if _, err = core.Store.DB.Exec(`INSERT INTO most_gphotos_part (name, size, origin, state, error, updated_ts)
		VALUES ('takeout-20261124T000000Z-002.zip', 10, 'folder', 'failed', 'Couldn''t read the archive', 0)`); err != nil {
		t.Fatal(err)
	}
	if read = call(listing)["read"].([]any); len(read) != 0 {
		t.Errorf("a failed part read again: %v", read)
	}
	forced := strings.Replace(listing, `"files":[`, `"force":true,"files":[`, 1)
	if read = call(forced)["read"].([]any); len(read) != 1 || read[0] != "content://x/2" {
		t.Errorf("Import now: %v", read)
	}
	if res := call(`{"method":"gphotos.set_settings","params":{"wifi_only":false}}`); res["wifi_only"] != false {
		t.Errorf("settings %v", res)
	}
	// The Accounts page's entry: created by the import, with the index in numbers.
	var acc map[string]any
	var resp Response
	_ = json.Unmarshal(core.Call([]byte(`{"method":"accounts.list"}`)), &resp)
	for _, a := range resp.Result.([]any) {
		if m := a.(map[string]any); m["id"] == "gphotos:takeout" {
			acc = m
		}
	}
	if acc == nil || !strings.HasPrefix(fmt.Sprint(acc["state_message"]), "1 photo · 2 people · 1 place") {
		t.Errorf("account %v", acc)
	}
	call(`{"method":"gphotos.forget"}`)
	_ = json.Unmarshal(core.Call([]byte(`{"method":"accounts.list"}`)), &resp)
	for _, a := range resp.Result.([]any) {
		if a.(map[string]any)["id"] == "gphotos:takeout" {
			t.Error("the account outlived Forget")
		}
	}
	if st := call(`{"method":"gphotos.status"}`); st["stats"].(map[string]any)["photos"] != float64(0) {
		t.Errorf("after forget %v", st["stats"])
	}
}
