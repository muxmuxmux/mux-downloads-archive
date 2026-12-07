package api

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/localmx"
	"most/core/store"
)

func reqCall(t *testing.T, c *Core, method string, params any) map[string]any {
	t.Helper()
	raw, _ := json.Marshal(params)
	req, _ := json.Marshal(map[string]any{"method": method, "params": json.RawMessage(raw)})
	var resp struct {
		OK     bool           `json:"ok"`
		Result map[string]any `json:"result"`
		Error  string         `json:"error"`
	}
	if err := json.Unmarshal(c.Call(req), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK {
		resp.Result = map[string]any{"error": resp.Error}
	}
	return resp.Result
}

// TestMessageRequestNotifiesOnceQuietly checks requests.md "Notifications": a message request's
// messages never notify as messages; its first one announces the request once, and the switch
// turns the announcement's notification off.
func TestMessageRequestNotifiesOnceQuietly(t *testing.T) {
	ctx := context.Background()
	c, events := newBareCore(t)
	st := c.Store
	_ = st.UpsertAccount(ctx, &store.Account{ID: "signal:1", Kind: "chat", Network: "signal"})
	req, _, _ := st.EnsureConversation(ctx, "!req:most.local", "signal:1", "dm")
	second, _, _ := st.EnsureConversation(ctx, "!req2:most.local", "signal:1", "dm")
	_, _ = st.SetConversationRequest(ctx, req, true)
	_, _ = st.SetConversationRequest(ctx, second, true)
	add := func(conv int64, native string) {
		it := &store.Item{AccountID: "signal:1", ConversationID: conv, Kind: "message", NativeID: native, TS: time.Now().UnixMilli(), Summary: "hello there"}
		_, _ = st.InsertItem(ctx, it, true)
		(*sink)(c).ItemAdded(ctx, it, true)
	}
	add(req, "$1")
	add(req, "$2")
	if res := reqCall(t, c, "requests.set_notify", map[string]any{"on": false}); res["notify"] != false {
		t.Fatalf("set_notify = %v", res)
	}
	add(second, "$3")
	var announced []map[string]any
	for _, evt := range events() {
		switch evt["type"] {
		case "item.added":
			if evt["notify"] == true {
				t.Fatalf("a message request's message notified: %v", evt)
			}
		case "request.new":
			announced = append(announced, evt)
		}
	}
	if len(announced) != 2 {
		t.Fatalf("request.new events = %d, want one per request", len(announced))
	}
	first := announced[0]["request"].(map[string]any)
	if announced[0]["notify"] != true || first["kind"] != "message" || first["preview"] != "hello there" || first["accept"] != "Accept" || first["decline"] != "Delete" {
		t.Fatalf("first announcement = %v", announced[0])
	}
	if announced[1]["notify"] != false {
		t.Fatalf("announcement with the switch off = %v", announced[1])
	}
}

// TestRequestsListAndActions checks the list's rows and actions (requests.md "Requests view").
func TestRequestsListAndActions(t *testing.T) {
	ctx := context.Background()
	c, _ := newBareCore(t)
	st := c.Store
	_ = st.UpsertAccount(ctx, &store.Account{ID: "messenger:1", Kind: "chat", Network: "messenger"})
	_ = st.UpsertAccount(ctx, &store.Account{ID: "github:matus", Kind: "code", Network: "github"})
	room := localmx.RoomIDFor("messenger", networkid.PortalKey{ID: "100000000000001", Receiver: "100000000000009"})
	conv, _, _ := st.EnsureConversation(ctx, string(room), "messenger:1", "dm")
	peer, _, _ := st.EnsureIdentity(ctx, "messenger", "100000000000001", "")
	_ = st.AddConversationIdentity(ctx, conv, peer)
	_, _ = st.InsertItem(ctx, &store.Item{AccountID: "messenger:1", ConversationID: conv, Kind: "message", NativeID: "$fb", TS: 5000, Summary: "hi, we met at the fair"}, true)
	_, _ = st.SetConversationRequest(ctx, conv, true)
	if _, _, err := st.ReplaceRequests(ctx, "github:matus", []string{store.RequestRepoInvite},
		[]*store.StoredRequest{{Kind: store.RequestRepoInvite, NativeID: "41", Name: "nadja", Context: "Invited you to initech/api (write)", TS: 4000}}, true); err != nil {
		t.Fatal(err)
	}
	res := reqCall(t, c, "requests.list", map[string]any{})
	if res["count"] != float64(2) {
		t.Fatalf("list = %v", res)
	}
	rows := res["requests"].([]any)
	fb, gh := rows[0].(map[string]any), rows[1].(map[string]any)
	if fb["network"] != "messenger" || fb["accept"] != "Accept" || fb["decline"] != "Delete" || fb["open_url"] != "https://www.messenger.com/t/100000000000001" ||
		fb["open_chat"] != true || fb["preview"] != "hi, we met at the fair" {
		t.Fatalf("messenger row = %v", fb)
	}
	if gh["network"] != "github" || gh["accept"] != "Accept" || gh["decline"] != "Decline" || !strings.HasPrefix(gh["id"].(string), "req:") {
		t.Fatalf("github row = %v", gh)
	}
	// Messenger is not running in this core: the tap reports it and the request stays.
	if out := reqCall(t, c, "requests.accept", map[string]any{"id": "conv:" + strconv.FormatInt(conv, 10)}); out["error"] == nil {
		t.Fatalf("accepting without Messenger running = %v", out)
	}
	if again, _ := st.GetConversation(ctx, conv); !again.Request {
		t.Fatal("a failed accept cleared the request")
	}
	// GitHub is not running in this core: the tap reports it and keeps the request.
	if out := reqCall(t, c, "requests.accept", map[string]any{"id": gh["id"]}); out["error"] == nil {
		t.Fatalf("accepting without GitHub running = %v", out)
	}
	if res = reqCall(t, c, "requests.count", map[string]any{}); res["count"] != float64(2) {
		t.Fatalf("count = %v", res)
	}
	if out := reqCall(t, c, "requests.dismiss", map[string]any{"id": gh["id"]}); out["error"] == nil {
		t.Fatal("a stored request was dismissed; only Not in contacts chats can be")
	}
}

// TestReadingARequestSendsNoReceipt checks requests.md "Requests view": opening a message request
// marks it read here only.
func TestReadingARequestSendsNoReceipt(t *testing.T) {
	c, _ := newBareCore(t)
	if m := c.chatMode(&store.Conversation{ID: 1, Network: "signal", Request: true}); m != ModeNever {
		t.Fatalf("mode of a message request = %s, want never", m)
	}
	if m := c.chatMode(&store.Conversation{ID: 1, Network: "signal"}); m != ModeNormal {
		t.Fatalf("mode of an accepted chat = %s, want normal", m)
	}
}

// TestRequestsFollowTheProfile checks requests.md "In the hub and the rail": the list and the count
// keep only the active profile's requests, by the same membership as the hub's threads. A message
// request on Work's account and a GitHub invitation to Work's organization are in Work, not in
// Personal; Everything has them all.
func TestRequestsFollowTheProfile(t *testing.T) {
	ctx := context.Background()
	c, _ := newBareCore(t)
	st := c.Store
	_ = st.UpsertAccount(ctx, &store.Account{ID: "linkedin:work", Kind: "chat", Network: "linkedin"})
	_ = st.UpsertAccount(ctx, &store.Account{ID: "messenger:1", Kind: "chat", Network: "messenger"})
	_ = st.UpsertAccount(ctx, &store.Account{ID: "github:matus", Kind: "code", Network: "github"})
	work, err := st.CreateProfile(ctx, "Work", "work", "")
	if err != nil {
		t.Fatal(err)
	}
	personal, err := st.CreateProfile(ctx, "Personal", "home", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = st.SetAccountMember(ctx, work.ID, "linkedin:work", true); err != nil {
		t.Fatal(err)
	}
	if err = st.SetAccountMember(ctx, personal.ID, "messenger:1", true); err != nil {
		t.Fatal(err)
	}
	if err = st.SetRepoMember(ctx, work.ID, "github:matus", "initech", "*", true); err != nil {
		t.Fatal(err)
	}
	mk := func(native, account string, ts int64) {
		conv, _, _ := st.EnsureConversation(ctx, native, account, "dm")
		_, _ = st.InsertItem(ctx, &store.Item{AccountID: account, ConversationID: conv, Kind: "message", NativeID: "$" + native, TS: ts, Summary: "hello"}, true)
		_, _ = st.SetConversationRequest(ctx, conv, true)
	}
	mk("!work:most.local", "linkedin:work", 3000)
	mk("!home:most.local", "messenger:1", 2000)
	if _, _, err = st.ReplaceRequests(ctx, "github:matus", []string{store.RequestRepoInvite, store.RequestOrgInvite}, []*store.StoredRequest{
		{Kind: store.RequestRepoInvite, NativeID: "41", Name: "nadja", URL: "https://github.com/initech/api/invitations", TS: 1000},
		{Kind: store.RequestRepoInvite, NativeID: "42", Name: "dave", URL: "https://github.com/hooli/web/invitations", TS: 900},
	}, true); err != nil {
		t.Fatal(err)
	}
	ids := func(profile string) []string {
		res := reqCall(t, c, "requests.list", map[string]any{"profile_id": profile})
		var out []string
		for _, r := range res["requests"].([]any) {
			row := r.(map[string]any)
			out = append(out, row["network"].(string)+":"+row["name"].(string))
		}
		if cnt := reqCall(t, c, "requests.count", map[string]any{"profile_id": profile}); cnt["count"] != float64(len(out)) {
			t.Fatalf("%s: count = %v, list has %d", profile, cnt["count"], len(out))
		}
		return out
	}
	work1 := ids(work.ID)
	if strings.Join(work1, ",") != "linkedin:,github:nadja" {
		t.Fatalf("Work = %v, want the Work account's request and the Initech invitation", work1)
	}
	if got := ids(personal.ID); strings.Join(got, ",") != "messenger:" {
		t.Fatalf("Personal = %v, want only Messenger's request", got)
	}
	// Global keeps what no custom profile claims, as the hub does.
	if got := ids(store.GlobalProfile); strings.Join(got, ",") != "github:dave" {
		t.Fatalf("Global = %v, want the unclaimed invitation", got)
	}
	if got := ids(store.EverythingProfile); len(got) != 4 {
		t.Fatalf("Everything = %v, want all four", got)
	}
	if got := ids(""); len(got) != 4 {
		t.Fatalf("no profile = %v, want all four", got)
	}
}

// TestRequestNotificationFollowsItsProfile checks requests.md "Notifications": a request on an
// account whose profile is off is announced without notifying.
func TestRequestNotificationFollowsItsProfile(t *testing.T) {
	ctx := context.Background()
	c, events := newBareCore(t)
	st := c.Store
	_ = st.UpsertAccount(ctx, &store.Account{ID: "linkedin:work", Kind: "chat", Network: "linkedin"})
	work, err := st.CreateProfile(ctx, "Work", "work", "")
	if err != nil {
		t.Fatal(err)
	}
	_ = st.SetAccountMember(ctx, work.ID, "linkedin:work", true)
	if _, err = st.DB.Exec(`UPDATE most_profile SET notify = 'off' WHERE id = ?`, work.ID); err != nil {
		t.Fatal(err)
	}
	conv, _, _ := st.EnsureConversation(ctx, "!work:most.local", "linkedin:work", "dm")
	_, _ = st.SetConversationRequest(ctx, conv, true)
	it := &store.Item{AccountID: "linkedin:work", ConversationID: conv, Kind: "message", NativeID: "$w", TS: time.Now().UnixMilli(), Summary: "hi"}
	_, _ = st.InsertItem(ctx, it, true)
	(*sink)(c).ItemAdded(ctx, it, true)
	var got []map[string]any
	for _, evt := range events() {
		if evt["type"] == "request.new" {
			got = append(got, evt)
		}
	}
	if len(got) != 1 || got[0]["notify"] != false || got[0]["profile_id"] != work.ID {
		t.Fatalf("request.new = %v, want one, not notifying, owned by Work", got)
	}
}
