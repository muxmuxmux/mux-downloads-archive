package api

import (
	"encoding/json"
	"testing"

	"most/core/sources/devicecalendar"
	"most/core/store"
)

func TestMacMessagesDiscoveryIsMacOnly(t *testing.T) {
	c, _ := newBareCore(t)
	found := func() *NetworkInfo {
		for _, n := range c.networkList() {
			if n.ID == "imessage" {
				return n
			}
		}
		return nil
	}
	if found() != nil {
		t.Fatal("iMessage surfaced without a Mac host")
	}
	c.cfg.MacHost = true
	entry := found()
	if entry == nil || entry.Capabilities == nil || entry.Capabilities.Broadcasts.Supported || len(entry.Flows) != 0 {
		t.Fatalf("invalid Mac iMessage capability: %+v", entry)
	}
}

func TestMacMessagesIngestUsesExactChatAndResumeCursor(t *testing.T) {
	c, _ := newBareCore(t)
	c.cfg.MacHost = true
	r := macMessage{Row: 1, GUID: "item1", Chat: "direct", Sender: "alice@example.com", Members: []string{"alice@example.com"}, Body: "Hello", Time: 1700000000000}
	group := r
	group.Chat, group.Group = "group", true
	group.Members = []string{"alice@example.com", "+16135550101"}
	out := call(t, c, "imessage.ingest", map[string]any{"rows": []macMessage{r, group}, "through": 2, "region": "CA"})
	if string(out) != "2" || string(call(t, c, "imessage.cursor", nil)) != "2" {
		t.Fatalf("cursor: %s", out)
	}
	for chat, kind := range map[string]string{"direct": "dm", "group": "group"} {
		item, err := c.Store.ItemByNativeID(c.ctx, "imessage/message/"+chat+"/item1")
		if err != nil || item == nil || item.SenderIdentityID == nil {
			t.Fatalf("item for %s: %+v %v", chat, item, err)
		}
		conv, err := c.Store.GetConversation(c.ctx, item.ConversationID)
		if err != nil || conv == nil || conv.Kind != kind || conv.UnreadCount != 0 {
			t.Fatalf("conversation: %+v %v", conv, err)
		}
		keys, err := c.Store.IdentityKeys(c.ctx, *item.SenderIdentityID)
		if err != nil || len(keys) != 1 || keys[0] != [2]string{"email", "alice@example.com"} {
			t.Fatalf("sender keys: %+v %v", keys, err)
		}
	}
	if resp := c.Call([]byte(`{"method":"imessage.ingest","params":{"after":0,"through":3}}`)); json.Valid(resp) {
		var r Response
		_ = json.Unmarshal(resp, &r)
		if r.OK {
			t.Fatalf("stale cursor accepted: %s", resp)
		}
	} else {
		t.Fatalf("invalid response: %s", resp)
	}
}

func TestMacCalendarWorkspaceIsReadOnly(t *testing.T) {
	c, _ := newBareCore(t)
	c.cfg.MacHost = true
	call(t, c, "calendar.device_sync", devicecalendar.Request{
		Network: devicecalendar.NetworkMac, Calendars: []devicecalendar.Calendar{
			{ID: "personal", AccountName: "fixture", AccountLabel: "Example", AccountType: "local", Name: "Personal", Access: 500, Visible: true},
		},
	})
	var result calendarWorkspace
	err := json.Unmarshal(call(t, c, "calendar.workspace", map[string]any{"profile_id": store.EverythingProfile}), &result)
	if err != nil || len(result.Calendars) != 1 || result.Calendars[0].Writable || !result.Calendars[0].Shown || result.DefaultID != "" {
		t.Fatalf("Mac workspace = %+v, %v", result, err)
	}
}
