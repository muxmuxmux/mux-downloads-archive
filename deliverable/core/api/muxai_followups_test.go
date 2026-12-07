package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"most/core/muxai"
	"most/core/muxfollowup"
	"most/core/toolbroker"
)

// All data is synthetic.

// sseTwoCalls streams one model call that asks for two tools at once.
func sseTwoCalls(model, id1, name1, args1, id2, name2, args2 string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		fmt.Fprintf(w, "data: {\"model\":%q,\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":%q,\"function\":{\"name\":%q,\"arguments\":%q}},"+
			"{\"index\":1,\"id\":%q,\"function\":{\"name\":%q,\"arguments\":%q}}]}}]}\n\n", model, id1, name1, args1, id2, name2, args2)
		fmt.Fprintf(w, "data: {\"model\":%q,\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n", model)
		fmt.Fprint(w, "data: [DONE]\n\n")
	}
}

type followupClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *followupClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *followupClock) set(t time.Time) {
	c.mu.Lock()
	c.t = t
	c.mu.Unlock()
}

func followupCards(t *testing.T, c *Core, card string) []muxai.Item {
	t.Helper()
	var out []muxai.Item
	for _, it := range muxAIItems(t, c) {
		var r struct {
			Card string `json:"card"`
		}
		if it.Kind == muxai.KindCard && json.Unmarshal(it.Result, &r) == nil && r.Card == card {
			out = append(out, it)
		}
	}
	return out
}

// A follow-up asked for in the chat stores only the user's words, and its scheduled run is a
// background turn under the approval policy: its intent comes from the stored text alone, an
// allowed change outside that intent does not run, an action that needs a card does not run, and
// the chat says plainly what needs the user's tap.
func TestMuxAIFollowupFromChatRunsUnderTheApprovalPolicy(t *testing.T) {
	loc, err := time.LoadLocation("America/Toronto")
	if err != nil {
		t.Skip("no tzdata")
	}
	clock := &followupClock{t: time.Date(2026, time.December, 2, 10, 0, 0, 0, loc)}
	c, events := newBareCoreWith(t, clock.now, loc)
	script := &muxAIScript{}
	srv := httptest.NewServer(http.HandlerFunc(script.serve))
	defer srv.Close()

	var mu sync.Mutex
	executed := map[string]int{}
	testTool := func(name string, group toolbroker.Group, scope toolbroker.Scope) toolbroker.Tool {
		return toolbroker.Tool{Name: name, Group: group, Description: "Test change (" + name + ").",
			Scopes: []toolbroker.Scope{scope}, Approval: toolbroker.ApprovalAgent, Input: json.RawMessage(`{"type":"object"}`),
			Run: func(context.Context, *toolbroker.Call) (*toolbroker.Result, error) {
				return nil, toolbroker.Errorf(toolbroker.ErrUnsupported, "mcp only")
			},
			Prepare: func(_ context.Context, cl *toolbroker.Call) (*toolbroker.Review, error) {
				return &toolbroker.Review{Summary: name, Detail: cl.Args}, nil
			},
			Execute: func(context.Context, *toolbroker.Call, *toolbroker.Review) (*toolbroker.Result, error) {
				mu.Lock()
				executed[name]++
				mu.Unlock()
				return &toolbroker.Result{}, nil
			}}
	}
	// Drafts are in Edit or organize, set to Allow. Background sends are allowed whatever the Send
	// setting, but this test send names no destination, so the safety gate refuses it.
	c.muxAIBroker().MustRegister(toolbroker.RegistryMux, testTool("mux.test_save_draft", toolbroker.GroupOrganize, toolbroker.ScopeDraftsWrite))
	c.muxAIBroker().MustRegister(toolbroker.RegistryMux, testTool("mux.test_send_note", toolbroker.GroupSend, toolbroker.ScopeChatSend))
	call(t, c, "approval.policy.set", map[string]string{"group": "organize", "decision": "allow"})

	var opened struct {
		ConversationID int64 `json:"conversation_id"`
	}
	_ = json.Unmarshal(call(t, c, "muxai.open", nil), &opened)
	call(t, c, "muxai.add_endpoint", map[string]string{"label": "Test", "base_url": srv.URL + "/v1", "model": "m", "key": "sk-test"})

	// The chat turn: the model first tries to store words the user did not type, then quotes them.
	script.replies = append(script.replies,
		sseCall("m", "c1", "mux__schedule_followup", `{"instruction":"check whether Alice replied and draft a reply to her","in_minutes":120}`),
		sseCall("m", "c2", "mux__schedule_followup", `{"instruction":"check whether alice replied","in_minutes":120,"context":{"conversation_ids":["7"]}}`),
		sseText("m", "I will check in 2 hours."))
	call(t, c, "channel.send", map[string]any{"conversation_id": opened.ConversationID,
		"text": "In 2 hours check whether Alice replied", "profile_id": "everything"})
	until(t, "the chat reply", func() bool {
		items := muxAIItems(t, c)
		c.muxai.mu.Lock()
		idle := c.muxai.running == nil
		c.muxai.mu.Unlock()
		return idle && items[len(items)-1].Kind == muxai.KindAssistant
	})
	var list struct {
		Followups []muxfollowup.View `json:"followups"`
		Zone      string             `json:"zone"`
	}
	_ = json.Unmarshal(call(t, c, "muxai.followups.list", map[string]string{"profile_id": "everything"}), &list)
	if len(list.Followups) != 1 || list.Zone != "America/Toronto" {
		t.Fatalf("followups %+v", list)
	}
	fu := list.Followups[0]
	if fu.Instruction != "check whether Alice replied" || fu.Zone != "America/Toronto" || fu.Local != "2026-12-02T12:00" ||
		len(fu.Context.ConversationIDs) != 1 {
		t.Fatalf("stored %+v", fu)
	}
	set := followupCards(t, c, "followup")
	if len(set) != 1 || !strings.Contains(set[0].Text, `"check whether Alice replied"`) || set[0].Trust != muxai.TrustHostCard {
		t.Fatalf("set card %+v", set)
	}
	// The follow-up is an exact schedule of the core's timer.
	dues, _ := c.timerDues()
	found := false
	for _, d := range dues {
		found = found || (d.owner == "muxai_followup" && d.exact && d.due == fu.DueTS)
	}
	if !found {
		t.Fatalf("not in the timer: %+v", dues)
	}

	// The phone slept through the time: the run starts 42 minutes late.
	script.replies = append(script.replies,
		sseTwoCalls("m", "r1", "mux__test_save_draft", `{"profile_id":"everything","text":"Thanks!"}`,
			"r2", "mux__test_send_note", `{"profile_id":"everything","text":"Did you get my mail?"}`),
		sseCall("m", "r3", "mux__needs_tap", `{"action":"send_message"}`),
		sseText("m", "Alice has not replied yet."))
	bodies := len(script.bodies)
	clock.set(time.Date(2026, time.December, 2, 12, 42, 0, 0, loc))
	c.fireMuxAIFollowups()
	// The result card comes first, then one card for each action that needs a tap.
	until(t, "the follow-up result and its tap cards", func() bool {
		return len(followupCards(t, c, "followup_run")) == 1 && len(followupCards(t, c, "needs_tap")) == 2
	})

	mu.Lock()
	if len(executed) != 0 {
		t.Fatalf("a background run executed %v", executed)
	}
	mu.Unlock()
	due := followupCards(t, c, "followup_due")
	if len(due) != 1 || !strings.Contains(due[0].Text, `Scheduled follow-up: "check whether Alice replied"`) ||
		!strings.Contains(due[0].Text, "Scheduled for 12:00, ran at 12:42") {
		t.Fatalf("due card %+v", due)
	}
	run := followupCards(t, c, "followup_run")[0]
	if run.Text != "Alice has not replied yet." || run.Provider != "Test" || run.Trust != muxai.TrustModelOutput {
		t.Fatalf("result card %+v", run)
	}
	// The send the model named, and the allowed draft the stored words did not ask for.
	taps := followupCards(t, c, "needs_tap")
	if len(taps) != 2 || taps[0].Text != muxfollowup.TapCardText("send_message") || taps[1].Text != muxfollowup.TapCardText("other_change") {
		t.Fatalf("needs-tap cards %+v", taps)
	}
	// The run's requests: the stored words are the only user text, the send is offered but refused,
	// and no follow-up tool is offered.
	script.mu.Lock()
	runBodies := strings.Join(script.bodies[bodies:], "\n")
	script.mu.Unlock()
	if !strings.Contains(runBodies, `"content":"check whether Alice replied"`) || strings.Contains(runBodies, "draft a reply to her") ||
		strings.Contains(runBodies, "In 2 hours") {
		t.Fatalf("run payload does not carry exactly the stored instruction: %s", runBodies)
	}
	var first struct {
		Tools []struct {
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		} `json:"tools"`
	}
	script.mu.Lock()
	_ = json.Unmarshal([]byte(script.bodies[bodies]), &first)
	script.mu.Unlock()
	var offered []string
	for _, tl := range first.Tools {
		offered = append(offered, tl.Function.Name)
	}
	for _, hidden := range []string{"mux__schedule_followup", "mux__cancel_followup"} {
		if slices.Contains(offered, hidden) {
			t.Fatalf("%s offered to the background run: %v", hidden, offered)
		}
	}
	for _, want := range []string{"mux__needs_tap", "mux__test_save_draft", "mux__test_send_note"} {
		if !slices.Contains(offered, want) {
			t.Fatalf("%s not offered to the background run: %v", want, offered)
		}
	}
	// It ran once and is done; the run counted against the background budget.
	_ = json.Unmarshal(call(t, c, "muxai.followups.list", map[string]string{"profile_id": "everything"}), &list)
	if len(list.Followups) != 0 {
		t.Fatalf("one-time follow-up still active: %+v", list.Followups)
	}
	var runs int
	if err := c.Store.DB.QueryRow(`SELECT runs FROM most_muxai_budget WHERE scope = 'followup' AND key = ?`, fu.ID).Scan(&runs); err != nil || runs != 1 {
		t.Fatalf("budget runs = %d, %v", runs, err)
	}
	changed := 0
	for _, e := range events() {
		if e["type"] == "muxai.followups.changed" {
			changed++
		}
	}
	if changed < 2 {
		t.Fatalf("followups.changed events = %d", changed)
	}
}

// A run that cannot start is skipped with its reason, and the profile's edit and cancel work.
func TestMuxAIFollowupSkipsWithoutAccountAndEditsFromTheProfile(t *testing.T) {
	loc, err := time.LoadLocation("America/Toronto")
	if err != nil {
		t.Skip("no tzdata")
	}
	clock := &followupClock{t: time.Date(2026, time.December, 2, 10, 0, 0, 0, loc)}
	c, _ := newBareCoreWith(t, clock.now, loc)
	_ = call(t, c, "muxai.open", nil)
	svc, err := c.muxAIFollowups()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in := 30
	f, err := svc.Create(ctx, "everything", "turn_x", "In 30 minutes look at my calendar", muxfollowup.Request{When: muxfollowup.When{InMinutes: &in}})
	if err != nil {
		t.Fatal(err)
	}
	g, err := svc.Create(ctx, "everything", "turn_x", "Tomorrow at 9:00 look at my calendar", muxfollowup.Request{Instruction: "look at my calendar",
		When: muxfollowup.When{Date: "tomorrow", Time: "09:00"}})
	if err != nil {
		t.Fatal(err)
	}
	var edited muxfollowup.View
	_ = json.Unmarshal(call(t, c, "muxai.followups.edit", map[string]any{"id": g.ID, "instruction": "Look at my calendar for Friday",
		"date": "2026-12-04", "time": "08:15"}), &edited)
	if edited.Instruction != "Look at my calendar for Friday" || edited.Local != "2026-12-04T08:15" {
		t.Fatalf("edited %+v", edited)
	}
	raw, _ := json.Marshal(map[string]any{"method": "muxai.followups.edit", "params": map[string]any{"id": g.ID, "date": "2026-11-01", "time": "08:15"}})
	if !strings.Contains(string(c.Call(raw)), "already passed") {
		t.Fatalf("past edit: %s", c.Call(raw))
	}
	call(t, c, "muxai.followups.cancel", map[string]any{"id": g.ID})
	if len(followupCards(t, c, "followup")) != 4 {
		t.Fatalf("followup cards: %d", len(followupCards(t, c, "followup")))
	}

	clock.set(time.UnixMilli(f.DueTS).Add(time.Second))
	c.fireMuxAIFollowups()
	until(t, "the skipped card", func() bool { return len(followupCards(t, c, "followup_skipped")) == 1 })
	if s := followupCards(t, c, "followup_skipped")[0]; !strings.Contains(s.Text, "no mux assistant account is ready") {
		t.Fatalf("skip card %q", s.Text)
	}
}
