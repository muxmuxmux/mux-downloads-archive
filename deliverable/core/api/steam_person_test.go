package api

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"testing"

	"most/core/store"
)

// Steam's ignore state is the user's last confirmed tap, and every attempt is logged in the
// person's history (people.md "On the network").
func TestSteamIgnoreStateFollowsConfirmedTaps(t *testing.T) {
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	c, err := New(Config{DataDir: t.TempDir(), Networks: []string{"none"}, SteamAndroid: true, SecretsKey: key})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Shutdown)
	const account = "steam/76561197960265770"
	call(t, c, "steam.register", map[string]any{"id": account, "account": steamCredentials{AccountName: "alice-fixture", Token: "synthetic-token"}})
	call(t, c, "steam.state", map[string]any{"id": account, "state": "CONNECTED"})
	var saved []*store.Item
	if err = json.Unmarshal(call(t, c, "steam.ingest", map[string]any{"id": account, "messages": []steamMessage{
		{Peer: "76561197960265771", Timestamp: 1700000000, Ordinal: 1, Text: "Hello"}}}), &saved); err != nil || len(saved) != 1 {
		t.Fatalf("ingest: %v", err)
	}
	conv := saved[0].ConversationID
	ctx := c.ctx
	var identity int64
	if err = c.Store.DB.QueryRow(`SELECT identity_id FROM most_conversation_identity WHERE conversation_id = ? LIMIT 1`, conv).Scan(&identity); err != nil {
		t.Fatal(err)
	}
	res, _ := c.Store.DB.Exec(`INSERT INTO most_person (display_name) VALUES ('Alice')`)
	person, _ := res.LastInsertId()
	_, _ = c.Store.DB.Exec(`DELETE FROM most_person_identity WHERE identity_id = ?`, identity)
	_, _ = c.Store.DB.Exec(`INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto')`, person, identity)
	_, _ = c.Store.DB.Exec(`UPDATE most_conversation SET kind = 'dm', thread_kind = 'person', thread_person_id = ? WHERE id = ?`, person, conv)

	f, err := c.features(conv)
	if err != nil || !f.NetworkBlock || f.NetworkBlocked || f.NetworkRemoveConnection != "Remove friend" || f.NetworkBlockReportSpam {
		t.Fatalf("features before = %+v, %v", f, err)
	}
	act := func(kind, failure string) {
		t.Helper()
		call(t, c, "steam.person_action", map[string]any{"conversation_id": conv, "kind": kind, "error": failure})
	}
	act(ActionNetworkBlock, "Steam did not confirm")
	if f, _ = c.features(conv); f.NetworkBlocked {
		t.Fatal("an unconfirmed ignore counts as ignored")
	}
	act(ActionNetworkBlock, "")
	if f, _ = c.features(conv); !f.NetworkBlocked {
		t.Fatal("a confirmed ignore is not shown")
	}
	act(ActionNetworkUnblock, "")
	if f, _ = c.features(conv); f.NetworkBlocked {
		t.Fatal("unignore left it ignored")
	}
	actions, err := c.Store.PersonActions(ctx, person)
	if err != nil || len(actions) != 3 || actions[2].Detail != "failed: Steam did not confirm" || actions[0].Network != "steam" {
		t.Fatalf("history = %+v, %v", actions, err)
	}
	raw, _ := json.Marshal(map[string]any{"method": "steam.person_action", "params": map[string]any{"conversation_id": conv, "kind": "report"}})
	var resp map[string]any
	_ = json.Unmarshal(c.Call(raw), &resp)
	if resp["error"] == nil {
		t.Fatal("a Steam report was logged")
	}
}
