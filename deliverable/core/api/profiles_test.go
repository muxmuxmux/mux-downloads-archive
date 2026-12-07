package api

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"most/core/store"
)

func TestProfilesAPI(t *testing.T) {
	c, events := newBareCore(t)
	conv := groupConversation(t, c, "!g:most.local", "Fords")

	var list profileList
	_ = json.Unmarshal(call(t, c, "profiles.list", nil), &list)
	if len(list.Profiles) != 1 || list.Profiles[0].ID != store.GlobalProfile || list.Profiles[0].UnreadThreads != 1 || list.EverythingUnread != 1 {
		t.Fatalf("initial list = %+v", list)
	}

	var work store.Profile
	_ = json.Unmarshal(call(t, c, "profiles.create", map[string]any{"name": "Work", "icon": "briefcase", "color": "blue"}), &work)
	call(t, c, "profiles.set_account", map[string]any{"profile_id": work.ID, "account_id": "whatsapp:1", "member": true})
	var hub []store.Thread
	_ = json.Unmarshal(call(t, c, "hub.threads", map[string]any{"profile_id": work.ID}), &hub)
	if len(hub) != 1 {
		t.Fatalf("work hub = %+v", hub)
	}
	_ = json.Unmarshal(call(t, c, "hub.threads", map[string]any{"profile_id": store.GlobalProfile}), &hub)
	if len(hub) != 0 {
		t.Fatalf("global hub = %+v", hub)
	}

	// Assign the group to Global by its conversation, then back to automatic.
	call(t, c, "profiles.assign", map[string]any{"conversation_id": conv, "profile_id": store.GlobalProfile})
	var tp store.ThreadProfiles
	_ = json.Unmarshal(call(t, c, "profiles.of_thread", map[string]any{"conversation_id": conv}), &tp)
	if tp.Assigned != store.GlobalProfile || len(tp.Claims) != 1 {
		t.Fatalf("of_thread = %+v", tp)
	}
	call(t, c, "profiles.assign", map[string]any{"conversation_id": conv, "profile_id": ""})

	// Search is scoped: the group's message is in Work, not in Global.
	if got := string(call(t, c, "search", map[string]any{"query": "hi", "profile_id": store.GlobalProfile})); strings.Contains(got, `"item"`) {
		t.Fatalf("global search = %s", got)
	}

	// Silent: the event carries the delivery and the owning profile.
	silent := "silent"
	call(t, c, "profiles.update", map[string]any{"id": work.ID, "notify": silent})
	it := &store.Item{AccountID: "whatsapp:1", ConversationID: conv, Kind: "message", NativeID: "!g/2", TS: time.Now().UnixMilli(), Summary: "ping"}
	(*sink)(c).ItemAdded(c.ctx, it, true)
	evt := lastEvent(events(), "item.added")
	if evt["notify"] != true || evt["delivery"] != "silent" || evt["profile_id"] != work.ID || evt["profile_name"] != "Work" {
		t.Fatalf("silent event = %v", evt)
	}
	off := "off"
	call(t, c, "profiles.update", map[string]any{"id": work.ID, "notify": off})
	(*sink)(c).ItemAdded(c.ctx, it, true)
	if evt = lastEvent(events(), "item.added"); evt["notify"] != false || evt["delivery"] != "none" {
		t.Fatalf("off event = %v", evt)
	}

	// Quiet hours validate their mode.
	raw, _ := json.Marshal(map[string]any{"method": "profiles.set_quiet", "params": map[string]any{"mode": "loud"}})
	if !strings.Contains(string(c.Call(raw)), "error") {
		t.Fatal("bad quiet mode accepted")
	}
	call(t, c, "profiles.set_quiet", map[string]any{"mode": "silent",
		"windows": []map[string]any{{"days": []int{1, 2, 3, 4, 5, 6, 7}, "start": "22:00", "end": "07:00"}}})
	_ = json.Unmarshal(call(t, c, "profiles.list", nil), &list)
	if len(list.Quiet.Windows) != 1 || list.Quiet.Mode != "silent" {
		t.Fatalf("quiet = %+v", list.Quiet)
	}
	call(t, c, "device.timezone", map[string]any{"zone": "Europe/Bratislava"})
	if c.location().String() != "Europe/Bratislava" {
		t.Fatalf("zone = %v", c.location())
	}

	call(t, c, "profiles.delete", map[string]any{"id": work.ID})
	_ = json.Unmarshal(call(t, c, "profiles.list", nil), &list)
	if len(list.Profiles) != 1 {
		t.Fatalf("after delete = %+v", list.Profiles)
	}
}

func TestProfileSummary(t *testing.T) {
	c, events := newBareCore(t)
	conv := groupConversation(t, c, "!g:most.local", "Fords")
	// The core's own goroutines read the location too (the shared timer), so set it under its lock.
	c.profiles.mu.Lock()
	c.profiles.loc = time.UTC
	c.profiles.mu.Unlock()
	var work store.Profile
	_ = json.Unmarshal(call(t, c, "profiles.create", map[string]any{"name": "Work"}), &work)
	call(t, c, "profiles.set_account", map[string]any{"profile_id": work.ID, "account_id": "whatsapp:1", "member": true})
	// A window three days away, so now is outside it and messages are held.
	day := (int(time.Now().UTC().Weekday())+3)%7 + 1
	call(t, c, "profiles.update", map[string]any{"id": work.ID, "outside": "summary",
		"schedule": []map[string]any{{"days": []int{day}, "start": "10:00", "end": "11:00"}}})
	it := &store.Item{AccountID: "whatsapp:1", ConversationID: conv, Kind: "message", NativeID: "!g/2", TS: time.Now().UnixMilli(), Summary: "ping"}
	(*sink)(c).ItemAdded(c.ctx, it, true)
	if evt := lastEvent(events(), "item.added"); evt["notify"] != false || evt["delivery"] != "held" {
		t.Fatalf("held event = %v", evt)
	}
	if c.nextProfileEdge() == 0 {
		t.Fatal("no summary edge")
	}
	p, _ := c.Store.GetProfile(c.ctx, work.ID)
	c.announceSummary(c.ctx, p, false, time.Now().Add(-2*time.Hour).UnixMilli(), time.Now().UnixMilli())
	evt := lastEvent(events(), "profiles.summary")
	if evt == nil || evt["profile_id"] != work.ID || evt["total"] != float64(1) {
		t.Fatalf("summary = %v", evt)
	}
	// Read meanwhile: nothing to announce.
	_ = c.Store.MarkConversationRead(c.ctx, conv)
	n := len(events())
	c.announceSummary(c.ctx, p, false, time.Now().Add(-2*time.Hour).UnixMilli(), time.Now().UnixMilli())
	for _, e := range events()[n:] {
		if e["type"] == "profiles.summary" {
			t.Fatalf("summary after read: %v", e)
		}
	}
}

func TestGlobalIsRenamedAndNamesItsNotifications(t *testing.T) {
	c, events := newBareCore(t)
	conv := groupConversation(t, c, "!g:most.local", "Fords")
	var g store.Profile
	_ = json.Unmarshal(call(t, c, "profiles.update", map[string]any{"id": store.GlobalProfile, "name": "Personal", "icon": "home", "color": "green"}), &g)
	if g.Name != "Personal" || g.Icon != "home" || g.Color != "green" {
		t.Fatalf("global = %+v", g)
	}
	it := &store.Item{AccountID: "whatsapp:1", ConversationID: conv, Kind: "message", NativeID: "!g/2", TS: time.Now().UnixMilli(), Summary: "ping"}
	// Without a custom profile Global stays unnamed in notifications.
	(*sink)(c).ItemAdded(c.ctx, it, true)
	if evt := lastEvent(events(), "item.added"); evt["profile_name"] != nil {
		t.Fatalf("event without custom profiles = %v", evt)
	}
	call(t, c, "profiles.create", map[string]any{"name": "Work"})
	(*sink)(c).ItemAdded(c.ctx, it, true)
	if evt := lastEvent(events(), "item.added"); evt["profile_name"] != "Personal" || evt["profile_color"] != "green" || evt["profile_id"] != nil {
		t.Fatalf("global event = %v", evt)
	}
}

func lastEvent(evts []map[string]any, typ string) map[string]any {
	for i := len(evts) - 1; i >= 0; i-- {
		if evts[i]["type"] == typ {
			return evts[i]
		}
	}
	return nil
}
