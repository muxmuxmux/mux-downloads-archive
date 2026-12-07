package api

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"most/core/phonetools"
	tb "most/core/toolbroker"
)

func phoneCall(t *testing.T, c *Core, method string, params any) Response {
	t.Helper()
	p, _ := json.Marshal(params)
	req, _ := json.Marshal(Request{Method: method, Params: p})
	var res Response
	if err := json.Unmarshal(c.Call(req), &res); err != nil {
		t.Fatal(err)
	}
	return res
}

// TestPhoneToolBridge runs one session tool and one per-use tool through the host calls and events
// the native app uses (core-api.md "Phone tool bridge").
func TestPhoneToolBridge(t *testing.T) {
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	core, err := New(Config{DataDir: t.TempDir(), LogLevel: "warn", Networks: []string{"none"}})
	if err != nil {
		t.Fatal(err)
	}
	defer core.Shutdown()
	events := make(chan map[string]any, 64)
	core.SetEventHandler(func(b []byte) {
		var e map[string]any
		if json.Unmarshal(b, &e) == nil && strings.HasPrefix(e["type"].(string), "phone.") {
			events <- e
		}
	})
	nextEvent := func(want string) map[string]any {
		t.Helper()
		for {
			select {
			case e := <-events:
				if e["type"] == want {
					return e
				}
			case <-time.After(2 * time.Second):
				t.Fatalf("no %s event", want)
			}
		}
	}

	// Phone tools are not Core methods.
	if res := phoneCall(t, core, "phone.battery.get", map[string]any{}); res.OK {
		t.Fatal("phone.battery.get answered as a Core method")
	}
	if res := phoneCall(t, core, "phonetools.host.capabilities", map[string]any{"tools": []string{"phone.battery.get", "phone.location.current"}}); !res.OK {
		t.Fatal(res.Error)
	}
	phoneCall(t, core, "phonetools.host.state", map[string]any{"visible": true, "unlocked": true})
	dev := core.PhoneTools()
	dev.SetEgress(func(string) (phonetools.Egress, bool) {
		return phonetools.Egress{Provider: "ExampleAI", Model: "example-1"}, true
	})
	decisions := make(chan phonetools.Decision, 4)
	dev.OnDecision(func(d phonetools.Decision) { decisions <- d })
	b := core.Broker()
	scopes := []tb.Scope{"phone.battery", "phone.location"}
	// Ask exercises the native approval card; the default Allow skips it.
	ai, err := b.Open(tb.Session{Source: tb.SourceMuxAI, ID: "s1", Grant: tb.Grant{Scopes: scopes,
		Policy: tb.Policy{tb.GroupPhone: tb.DecisionAsk}}})
	if err != nil {
		t.Fatal(err)
	}
	_ = b.SetIntent(ai, scopes)

	// An MCP client of the same broker never sees phone tools.
	mcp, err := b.Open(tb.Session{Source: tb.SourceMCPClient, ID: "c1", Grant: tb.Grant{Profiles: []string{"p"}, Scopes: tb.ReadScopes}})
	if err != nil {
		t.Fatal(err)
	}
	ds, _ := b.List(context.Background(), mcp)
	for _, d := range ds {
		if strings.HasPrefix(d.Name, "phone.") {
			t.Fatalf("MCP client listed %s", d.Name)
		}
	}

	done := make(chan *tb.Result, 1)
	go func() { done <- b.Propose(context.Background(), ai, "phone.battery.get", nil) }()
	req := nextEvent("phone.request")
	res := phoneCall(t, core, "phonetools.host.complete", map[string]any{
		"request_id": req["request_id"], "outcome": "ok", "result": map[string]any{"percent": 80, "charging": false}})
	if !res.OK || res.Result.(map[string]any)["accepted"] != true {
		t.Fatalf("complete = %+v", res)
	}
	if r := <-done; r.Error != nil || !strings.Contains(string(r.Data), `"percent":80`) {
		t.Fatalf("battery = %+v %s", r.Error, r.Data)
	}

	first := b.Propose(context.Background(), ai, "phone.location.current", nil)
	ap := nextEvent("phone.approval")
	if first.Proposal == nil || ap["proposal_id"] != first.Proposal.ID || !strings.Contains(ap["summary"].(string), "ExampleAI") {
		t.Fatalf("approval = %+v", ap)
	}
	if res := phoneCall(t, core, "phonetools.approval.decide", map[string]any{"proposal_id": first.Proposal.ID, "approve": true}); res.Result.(map[string]any)["accepted"] != true {
		t.Fatalf("decide = %+v", res)
	}
	d := <-decisions
	go func() { done <- b.Invoke(context.Background(), ai, "phone.location.current", nil, d.Ref) }()
	req = nextEvent("phone.request")
	phoneCall(t, core, "phonetools.host.complete", map[string]any{"request_id": req["request_id"], "outcome": "denied"})
	if r := <-done; r.Error == nil || r.Error.Class != tb.ErrDenied {
		t.Fatalf("declined send = %+v", r.Error)
	}

	phoneCall(t, core, "phonetools.host.state", map[string]any{"visible": false, "unlocked": true})
	if r := b.Propose(context.Background(), ai, "phone.location.current", nil); r.Error == nil || r.Error.Class != tb.ErrForegroundRequired {
		t.Fatalf("background = %+v", r.Error)
	}
}
