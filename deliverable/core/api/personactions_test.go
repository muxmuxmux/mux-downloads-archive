package api

import (
	"context"
	"encoding/json"
	"testing"

	"most/core/store"
)

// Block in mux silences a person's messages, even a group mention, and the person actions round
// trip through the API (people.md "Hiding, blocking and forgetting").
func TestPersonActionsBlockSilencesAndForgetRemoves(t *testing.T) {
	ctx := context.Background()
	c, events := newBareCore(t)
	st := c.Store
	_ = st.UpsertAccount(ctx, &store.Account{ID: "whatsapp:1", Kind: "chat", Network: "whatsapp", LoginID: "1"})
	alice, _, err := st.EnsureIdentity(ctx, "whatsapp", "16135550101", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = st.AddIdentitySource(ctx, alice, "whatsapp:1", store.OriginSearch, "", 0); err != nil {
		t.Fatal(err)
	}
	res, _ := st.DB.Exec(`INSERT INTO most_person (display_name) VALUES ('Alice')`)
	person, _ := res.LastInsertId()
	_, _ = st.DB.Exec(`INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto')`, person, alice)
	group, _, _ := st.EnsureConversation(ctx, "!group:most.local", "whatsapp:1", "group")

	call := func(method string, params any) map[string]any {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"method": method, "params": params})
		var resp map[string]any
		if err := json.Unmarshal(c.Call(raw), &resp); err != nil {
			t.Fatal(err)
		}
		if resp["error"] != nil {
			t.Fatalf("%s: %v", method, resp["error"])
		}
		out, _ := resp["result"].(map[string]any)
		return out
	}
	if got := call("person.mark", map[string]any{"person_id": person, "mark": "blocked", "on": true}); got["blocked"] != true {
		t.Fatalf("person.mark = %v", got)
	}
	mention, _ := json.Marshal(map[string]any{"msgtype": "m.text", "body": "@Me hi",
		"m.mentions": map[string]any{"user_ids": []string{store.OwnerMXID}}})
	it := &store.Item{ConversationID: group, AccountID: "whatsapp:1", Kind: "message", NativeID: "$m", TS: 100,
		Summary: "hi", Payload: mention, SenderIdentityID: &alice}
	if _, err = st.InsertItem(ctx, it, true); err != nil {
		t.Fatal(err)
	}
	full, _ := st.GetItem(ctx, it.ID)
	(*sink)(c).ItemAdded(ctx, full, true)
	for _, evt := range events() {
		if evt["type"] == "item.added" && evt["notify"] == true {
			t.Fatal("a blocked person's mention notified")
		}
	}
	marked := call("person.marked", map[string]any{})
	if list, _ := marked["people"].([]any); len(list) != 1 {
		t.Fatalf("person.marked = %v", marked)
	}
	call("person.mark", map[string]any{"person_id": person, "mark": "blocked", "on": false})
	if got := call("person.marks", map[string]any{"person_id": person}); got["blocked"] == true {
		t.Fatalf("still blocked: %v", got)
	}
	plan := call("person.forget_plan", map[string]any{"person_id": person})
	ids, _ := plan["identities"].([]any)
	if len(ids) != 1 || ids[0].(map[string]any)["kept"] != "groups" {
		t.Fatalf("plan = %v", plan)
	}
	done := call("person.forget", map[string]any{"person_id": person, "delete_history": true})
	if done["kept"].(float64) != 1 || done["kept_hidden"] != true {
		t.Fatalf("person.forget = %v", done)
	}
	actions := call("person.actions", map[string]any{"person_id": person})
	if list, _ := actions["actions"].([]any); len(list) != 3 {
		t.Fatalf("person.actions = %v", actions)
	}
}
