package api

import (
	"archive/zip"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"most/core/store"
)

func TestDirectoryImportDescriptor(t *testing.T) {
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	c, err := New(Config{DataDir: t.TempDir(), LogLevel: "warn", Networks: []string{"whatsapp"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Shutdown)
	const owner = "messenger:alice-example"
	if err = c.Store.UpsertAccount(c.ctx, &store.Account{ID: owner, Network: "messenger", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(t.TempDir(), "export.zip"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	w := zip.NewWriter(f)
	entry, err := w.Create("connections/friends/your_friends.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = entry.Write([]byte(`{"friends_v2":[{"name":"Bob Example","timestamp":1704067200}]}`)); err != nil {
		t.Fatal(err)
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = f.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	params := map[string]any{"account_id": owner}
	imported := call(t, c, "directory.import", map[string]any{"account_id": owner, "fd": int(f.Fd())})
	var status store.FileImportStatus
	if err = json.Unmarshal(imported, &status); err != nil || status.People != 1 || status.At <= 0 {
		t.Fatalf("import status: %+v %v", status, err)
	}
	wrong := filepath.Join(t.TempDir(), "wrong.json")
	if err = os.WriteFile(wrong, []byte(`{"different_data":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{"method": "directory.import", "params": map[string]any{"account_id": owner, "path": wrong}})
	var response Response
	if err = json.Unmarshal(c.Call(raw), &response); err != nil || response.OK {
		t.Fatalf("import accepted a different export: %v", err)
	}
	if checked := call(t, c, "directory.import_status", params); string(checked) != string(imported) {
		t.Fatalf("unsuccessful import changed the prior status: %s", checked)
	}
	if err = json.Unmarshal(call(t, c, "directory.remove_import", params), &status); err != nil || status.People != 0 || status.At != 0 {
		t.Fatalf("forget status: %+v %v", status, err)
	}
	if a, err := c.Store.GetAccount(c.ctx, owner); err != nil || a == nil {
		t.Fatalf("forget removed its chat account: %v", err)
	}
}

func TestInstagramDirectoryImportUsesSelectedAccount(t *testing.T) {
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	c, err := New(Config{DataDir: t.TempDir(), LogLevel: "warn", Networks: []string{"whatsapp"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Shutdown)
	const owner = "instagram:alice-example"
	const other = "instagram:eve-example"
	for _, id := range []string{owner, other} {
		if err := c.Store.UpsertAccount(c.ctx, &store.Account{ID: id, Network: "instagram", Kind: "chat"}); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(t.TempDir(), "instagram.zip")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	entry, err := z.Create("connections/followers_and_following/following.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = entry.Write([]byte(`{"relationships_following":[{"title":"bob_example","string_list_data":[{"timestamp":1704067200}]}]}`)); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	status := func(raw json.RawMessage) store.FileImportStatus {
		t.Helper()
		var s store.FileImportStatus
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	for _, id := range []string{owner, other} {
		if got := status(call(t, c, "directory.import", map[string]any{"account_id": id, "path": path})); got.People != 1 {
			t.Fatalf("import status = %+v", got)
		}
	}
	if got := status(call(t, c, "directory.remove_import", map[string]any{"account_id": owner})); got.At != 0 {
		t.Fatalf("forget status = %+v", got)
	}
	var count int
	if err := c.Store.DB.QueryRow(`SELECT count(*) FROM most_identity WHERE network = ?`, store.InstagramExportNetwork).Scan(&count); err != nil || count != 1 {
		t.Fatalf("Instagram identities after forgetting one account = %d, %v", count, err)
	}
}
