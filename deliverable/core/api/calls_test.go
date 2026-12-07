package api

import (
	"encoding/json"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/networks"
	"most/core/store"
)

// TestWhatsAppMissedCall rings a WhatsApp DM with a fake call item, then sends whatsmeow's
// CallTerminate without CallAccept: a missed-call item follows.
func TestWhatsAppMissedCall(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	core, err := New(Config{DataDir: dir, LogLevel: "warn", Networks: []string{"whatsapp"}})
	if err != nil {
		t.Fatal(err)
	}
	defer core.Shutdown()
	var mu sync.Mutex
	var events []map[string]any
	core.SetEventHandler(func(data []byte) {
		var m map[string]any
		if json.Unmarshal(data, &m) == nil && m["type"] == "item.added" {
			mu.Lock()
			events = append(events, m)
			mu.Unlock()
		}
	})
	ctx := core.ctx
	const account = "whatsapp:4210000"
	if err = core.Store.UpsertAccount(ctx, &store.Account{ID: account, Kind: "chat", Network: "whatsapp"}); err != nil {
		t.Fatal(err)
	}
	convID, _, err := core.Store.EnsureConversation(ctx, "!whatsapp.x.y:most.local", account, "dm")
	if err != nil {
		t.Fatal(err)
	}
	ring := &store.Item{
		AccountID: account, ConversationID: convID, Kind: "call", NativeID: "$ring", EventType: "m.room.message",
		TS: time.Now().UnixMilli(), Summary: "Incoming voice call",
		Payload: json.RawMessage(`{"msgtype":"m.text","body":"Incoming call. Use the WhatsApp app to answer.","com.beeper.action_message":{"type":"call"}}`),
	}
	if _, err = core.Store.InsertItem(ctx, ring, true); err != nil {
		t.Fatal(err)
	}
	(*sink)(core).ItemAdded(ctx, ring, true)
	login := &bridgev2.UserLogin{UserLogin: &database.UserLogin{ID: networkid.UserLoginID("4210000")}}
	core.onCallEvent(networks.CallEvent{Network: "whatsapp", Login: login, Kind: "terminate", CallID: "C1", Reason: "timeout", TS: time.Now()})

	mu.Lock()
	defer mu.Unlock()
	if len(events) != 2 {
		t.Fatalf("want ring and missed events, got %d", len(events))
	}
	ringCall, _ := events[0]["call"].(map[string]any)
	if ringCall["state"] != "ringing" || ringCall["type"] != "voice" {
		t.Errorf("ring details: %v", events[0]["call"])
	}
	missed, _ := events[1]["item"].(map[string]any)
	call, _ := events[1]["call"].(map[string]any)
	if missed["kind"] != "call" || !strings.HasPrefix(missed["summary"].(string), "Missed voice call") || call["state"] != "missed" || events[1]["notify"] != true {
		t.Errorf("missed item: %v %v", missed, call)
	}
}

// TestCallAlertSwitches checks the incoming-call alert switches: on by default, and turned off
// by either the global switch or the account's. A ringing call alerts in a muted chat on a muted
// account, because only the call switches silence the alert.
func TestCallAlertSwitches(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	core, err := New(Config{DataDir: dir, LogLevel: "warn", Networks: []string{"whatsapp"}})
	if err != nil {
		t.Fatal(err)
	}
	defer core.Shutdown()
	var mu sync.Mutex
	var events []map[string]any
	core.SetEventHandler(func(data []byte) {
		var m map[string]any
		if json.Unmarshal(data, &m) == nil && m["type"] == "item.added" {
			mu.Lock()
			events = append(events, m)
			mu.Unlock()
		}
	})
	ctx := core.ctx
	const account = "whatsapp:4210001"
	if err = core.Store.UpsertAccount(ctx, &store.Account{ID: account, Kind: "chat", Network: "whatsapp", RemoteName: "+1 613 555 0101"}); err != nil {
		t.Fatal(err)
	}
	convID, _, err := core.Store.EnsureConversation(ctx, "!whatsapp.a.b:most.local", account, "dm")
	if err != nil {
		t.Fatal(err)
	}
	if err = core.Store.SetConversationMuted(ctx, convID, true); err != nil {
		t.Fatal(err)
	}
	muted := true
	if _, err = core.setAccountPrefs(account, nil, &muted, nil, nil); err != nil {
		t.Fatal(err)
	}
	n := 0
	ring := func() (map[string]any, map[string]any) {
		t.Helper()
		n++
		it := &store.Item{
			AccountID: account, ConversationID: convID, Kind: "call", NativeID: "$ring" + string(rune('a'+n)), EventType: "m.room.message",
			TS: time.Now().UnixMilli(), Summary: "Incoming voice call",
			Payload: json.RawMessage(`{"msgtype":"m.text","body":"Incoming call.","com.beeper.action_message":{"type":"call","call_type":"video"}}`),
		}
		if _, err := core.Store.InsertItem(ctx, it, true); err != nil {
			t.Fatal(err)
		}
		(*sink)(core).ItemAdded(ctx, it, true)
		mu.Lock()
		defer mu.Unlock()
		e := events[len(events)-1]
		call, _ := e["call"].(map[string]any)
		return e, call
	}

	if got, _, _ := core.handleCalls("calls.settings", nil); got.(map[string]any)["alerts"] != true {
		t.Fatalf("alerts are on by default: %v", got)
	}
	e, call := ring()
	if call["alert"] != true || e["notify"] != true || call["type"] != "video" {
		t.Fatalf("a ringing call alerts despite the chat and account mutes: notify=%v call=%v", e["notify"], call)
	}
	if call["account_id"] != account || call["account_label"] != "+1 613 555 0101" {
		t.Errorf("the call names its account: %v", call)
	}

	label := "Work"
	if _, err = core.setAccountPrefs(account, &label, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	off := false
	if _, err = core.setAccountPrefs(account, nil, nil, nil, &off); err != nil {
		t.Fatal(err)
	}
	if e, call = ring(); call["alert"] == true || e["notify"] == true || call["account_label"] != "Work" {
		t.Fatalf("the account's switch silences the alert: notify=%v call=%v", e["notify"], call)
	}
	on := true
	if _, err = core.setAccountPrefs(account, nil, nil, nil, &on); err != nil {
		t.Fatal(err)
	}
	if _, _, err = core.handleCalls("calls.set_settings", json.RawMessage(`{"alerts":false}`)); err != nil {
		t.Fatal(err)
	}
	if e, call = ring(); call["alert"] == true || e["notify"] == true {
		t.Fatalf("the global switch silences the alert: notify=%v call=%v", e["notify"], call)
	}
	if got, _, _ := core.handleCalls("calls.settings", nil); got.(map[string]any)["alerts"] != false {
		t.Fatalf("the global switch is saved: %v", got)
	}
}

// A WhatsApp CallOffer makes its ringing item a video call when it is one, and keys the ring by
// call ID, so two overlapping calls end separately; a CallReject records a declined call.
func TestWhatsAppOffersAndOverlappingCalls(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	core, err := New(Config{DataDir: dir, LogLevel: "warn", Networks: []string{"whatsapp"}})
	if err != nil {
		t.Fatal(err)
	}
	defer core.Shutdown()
	var mu sync.Mutex
	var events []map[string]any
	core.SetEventHandler(func(data []byte) {
		var m map[string]any
		if json.Unmarshal(data, &m) == nil && m["type"] == "item.added" {
			mu.Lock()
			events = append(events, m)
			mu.Unlock()
		}
	})
	ctx := core.ctx
	const account = "whatsapp:4210002"
	if err = core.Store.UpsertAccount(ctx, &store.Account{ID: account, Kind: "chat", Network: "whatsapp"}); err != nil {
		t.Fatal(err)
	}
	login := &bridgev2.UserLogin{UserLogin: &database.UserLogin{ID: networkid.UserLoginID("4210002")}}
	ring := func(room, native string, at time.Time) int64 {
		t.Helper()
		convID, _, err := core.Store.EnsureConversation(ctx, room, account, "dm")
		if err != nil {
			t.Fatal(err)
		}
		it := &store.Item{
			AccountID: account, ConversationID: convID, Kind: "call", NativeID: native, EventType: "m.room.message",
			TS: at.UnixMilli(), Summary: "Incoming voice call",
			Payload: json.RawMessage(`{"msgtype":"m.text","body":"Incoming call. Use the WhatsApp app to answer.","com.beeper.action_message":{"type":"call"}}`),
		}
		if _, err := core.Store.InsertItem(ctx, it, true); err != nil {
			t.Fatal(err)
		}
		(*sink)(core).ItemAdded(ctx, it, true)
		return convID
	}
	now := time.Now().Truncate(time.Millisecond)
	later := now.Add(10 * time.Second)
	core.onCallEvent(networks.CallEvent{Network: "whatsapp", Login: login, Kind: "offer", CallID: "CA", Video: true, TS: now})
	core.onCallEvent(networks.CallEvent{Network: "whatsapp", Login: login, Kind: "offer", CallID: "CB", TS: later})
	convA := ring("!whatsapp.a:most.local", "$a", now)
	convB := ring("!whatsapp.b:most.local", "$b", later)

	mu.Lock()
	callA, _ := events[0]["call"].(map[string]any)
	itemA, _ := events[0]["item"].(map[string]any)
	mu.Unlock()
	if callA["type"] != "video" || itemA["summary"] != "Incoming video call" {
		t.Fatalf("the video offer makes the ring a video call: %v %v", callA, itemA["summary"])
	}
	if stored, _ := core.Store.GetItem(ctx, int64(itemA["id"].(float64))); stored == nil || stored.Summary != "Incoming video call" {
		t.Fatalf("the stored ring says video: %+v", stored)
	}

	// Call B is declined on the phone; call A still rings, then goes unanswered.
	core.onCallEvent(networks.CallEvent{Network: "whatsapp", Login: login, Kind: "reject", CallID: "CB", TS: time.Now()})
	core.onCallEvent(networks.CallEvent{Network: "whatsapp", Login: login, Kind: "terminate", CallID: "CB", TS: time.Now()})
	core.onCallEvent(networks.CallEvent{Network: "whatsapp", Login: login, Kind: "terminate", CallID: "CA", TS: time.Now()})

	mu.Lock()
	defer mu.Unlock()
	if len(events) != 4 {
		t.Fatalf("want two rings, a declined and a missed call, got %d", len(events))
	}
	declined, _ := events[2]["item"].(map[string]any)
	missed, _ := events[3]["item"].(map[string]any)
	if int64(declined["conversation_id"].(float64)) != convB || declined["summary"] != "Declined voice call" {
		t.Errorf("call B: %v", declined)
	}
	if int64(missed["conversation_id"].(float64)) != convA || missed["summary"] != "Missed video call" {
		t.Errorf("call A: %v", missed)
	}
}

// A ringing call answered in another session or ended stops ringing: the core emits call.stopped
// for its conversation (core-api.md). Telegram matches by the ringing message's most.call_id;
// WhatsApp by the offer's call ID.
func TestCallStoppedWhenAnsweredElsewhere(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	core, err := New(Config{DataDir: dir, LogLevel: "warn", Networks: []string{"whatsapp", "telegram"}})
	if err != nil {
		t.Fatal(err)
	}
	defer core.Shutdown()
	var mu sync.Mutex
	var stopped []map[string]any
	core.SetEventHandler(func(data []byte) {
		var m map[string]any
		if json.Unmarshal(data, &m) == nil && m["type"] == "call.stopped" {
			mu.Lock()
			stopped = append(stopped, m)
			mu.Unlock()
		}
	})
	ctx := core.ctx
	ring := func(account, network, room, native, payload string, at time.Time) int64 {
		t.Helper()
		if err := core.Store.UpsertAccount(ctx, &store.Account{ID: account, Kind: "chat", Network: network}); err != nil {
			t.Fatal(err)
		}
		convID, _, err := core.Store.EnsureConversation(ctx, room, account, "dm")
		if err != nil {
			t.Fatal(err)
		}
		it := &store.Item{AccountID: account, ConversationID: convID, Kind: "call", NativeID: native, EventType: "m.room.message",
			TS: at.UnixMilli(), Summary: "Incoming voice call", Payload: json.RawMessage(payload)}
		if _, err := core.Store.InsertItem(ctx, it, true); err != nil {
			t.Fatal(err)
		}
		(*sink)(core).ItemAdded(ctx, it, true)
		return convID
	}
	now := time.Now().Truncate(time.Millisecond)
	tgConv := ring("telegram:5550101", "telegram", "!telegram.a:most.local", "$t",
		`{"msgtype":"m.notice","body":"Started a call","most.call_state":"ringing","most.call_id":"tg:77","com.beeper.action_message":{"type":"call","call_type":"voice"}}`, now)
	tgLogin := &bridgev2.UserLogin{UserLogin: &database.UserLogin{ID: networkid.UserLoginID("5550101")}}
	core.onCallEvent(networks.CallEvent{Network: "telegram", Login: tgLogin, Kind: "answered", CallID: "tg:99", TS: time.Now()})
	core.onCallEvent(networks.CallEvent{Network: "telegram", Login: tgLogin, Kind: "answered", CallID: "tg:77", TS: time.Now()})
	core.onCallEvent(networks.CallEvent{Network: "telegram", Login: tgLogin, Kind: "ended", CallID: "tg:77", TS: time.Now()})

	waLogin := &bridgev2.UserLogin{UserLogin: &database.UserLogin{ID: networkid.UserLoginID("4210003")}}
	core.onCallEvent(networks.CallEvent{Network: "whatsapp", Login: waLogin, Kind: "offer", CallID: "CW", TS: now})
	waConv := ring("whatsapp:4210003", "whatsapp", "!whatsapp.w:most.local", "$w",
		`{"msgtype":"m.text","body":"Incoming call. Use the WhatsApp app to answer.","com.beeper.action_message":{"type":"call"}}`, now)
	core.onCallEvent(networks.CallEvent{Network: "whatsapp", Login: waLogin, Kind: "accept", CallID: "CW", TS: time.Now()})

	mu.Lock()
	defer mu.Unlock()
	if len(stopped) != 2 {
		t.Fatalf("want one stop per call (another call's ID stops nothing, and once is enough), got %v", stopped)
	}
	if int64(stopped[0]["conversation_id"].(float64)) != tgConv || stopped[0]["state"] != "answered" {
		t.Errorf("telegram: %v", stopped[0])
	}
	if int64(stopped[1]["conversation_id"].(float64)) != waConv || stopped[1]["state"] != "answered" {
		t.Errorf("whatsapp: %v", stopped[1])
	}
}

// WhatsApp's terminate reason rejected_elsewhere (declined in the WhatsApp app) records a declined
// call, not a missed one.
func TestWhatsAppDeclinedElsewhere(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	core, err := New(Config{DataDir: dir, LogLevel: "warn", Networks: []string{"whatsapp"}})
	if err != nil {
		t.Fatal(err)
	}
	defer core.Shutdown()
	var mu sync.Mutex
	var events []map[string]any
	core.SetEventHandler(func(data []byte) {
		var m map[string]any
		if json.Unmarshal(data, &m) == nil && m["type"] == "item.added" {
			mu.Lock()
			events = append(events, m)
			mu.Unlock()
		}
	})
	ctx := core.ctx
	const account = "whatsapp:4210004"
	if err = core.Store.UpsertAccount(ctx, &store.Account{ID: account, Kind: "chat", Network: "whatsapp"}); err != nil {
		t.Fatal(err)
	}
	convID, _, err := core.Store.EnsureConversation(ctx, "!whatsapp.d:most.local", account, "dm")
	if err != nil {
		t.Fatal(err)
	}
	it := &store.Item{AccountID: account, ConversationID: convID, Kind: "call", NativeID: "$d", EventType: "m.room.message",
		TS: time.Now().UnixMilli(), Summary: "Incoming voice call",
		Payload: json.RawMessage(`{"msgtype":"m.text","body":"Incoming call. Use the WhatsApp app to answer.","com.beeper.action_message":{"type":"call"}}`)}
	if _, err = core.Store.InsertItem(ctx, it, true); err != nil {
		t.Fatal(err)
	}
	(*sink)(core).ItemAdded(ctx, it, true)
	login := &bridgev2.UserLogin{UserLogin: &database.UserLogin{ID: networkid.UserLoginID("4210004")}}
	core.onCallEvent(networks.CallEvent{Network: "whatsapp", Login: login, Kind: "terminate", CallID: "CD", Reason: "rejected_elsewhere", TS: time.Now()})
	mu.Lock()
	defer mu.Unlock()
	if len(events) != 2 {
		t.Fatalf("want the ring and its end, got %d", len(events))
	}
	if item, _ := events[1]["item"].(map[string]any); item["summary"] != "Declined voice call" {
		t.Fatalf("%v", item)
	}
}
