package api

import (
	"context"

	"most/core/graph"
	tb "most/core/toolbroker"
)

// Graph reads for MCP (mcp-server.md "Tool catalog"). Graph's connections combine evidence from
// every account, so they are offered only to a client granted all accounts. Evidence, exact
// addresses, map positions and provenance are never returned.

func (c *Core) registerMuxGraphReadTools(b *tb.Broker) {
	b.MustRegister(tb.RegistryMux, tb.Tool{
		Name: "mux.get_graph_state", Group: tb.GroupRead, Title: "Get Graph state", Scopes: []tb.Scope{tb.ScopeGraph}, Annotations: readOnly,
		Description: "Says whether Graph is on and which views this client may query. With Graph off there is no data.",
		Input:       schema(pProfile, "profile_id"),
		Run:         c.mcpGraphState,
	})
	b.MustRegister(tb.RegistryMux, tb.Tool{
		Name: "mux.query_graph", Group: tb.GroupRead, Title: "Query Graph", Scopes: []tb.Scope{tb.ScopeGraph, tb.ScopePeople}, Annotations: readOnly,
		Description: "Returns a person's strongest connections (view \"connections\"): the connected people, a strength and the kinds of link. No evidence or locations.",
		Input:       schema(pProfile+`,"view":{"type":"string","enum":["connections"]},"person_id":{"type":"string"},`+pPage, "profile_id", "view", "person_id"),
		Run:         c.mcpQueryGraph,
	})
}

func (c *Core) mcpGraphViews(call *tb.Call) []string {
	if call.Grant.AllAccounts && len(call.Grant.Networks) == 0 && call.Grant.HasScope(tb.ScopePeople) {
		return []string{"connections"}
	}
	return []string{}
}

func (c *Core) mcpGraphState(ctx context.Context, call *tb.Call) (*tb.Result, error) {
	if err := call.Decode(&struct {
		ProfileID string `json:"profile_id"`
	}{}); err != nil {
		return nil, err
	}
	state := graph.StateOff
	if c.graph != nil {
		state = c.graph.State()
	}
	views := c.mcpGraphViews(call)
	if state != graph.StateOn {
		views = []string{}
	}
	r := &tb.Result{}
	return r, r.SetData(map[string]any{"state": state, "views": views})
}

func (c *Core) mcpQueryGraph(ctx context.Context, call *tb.Call) (*tb.Result, error) {
	var in struct {
		ProfileID string `json:"profile_id"`
		View      string `json:"view"`
		PersonID  string `json:"person_id"`
		tb.Page
	}
	if err := call.Decode(&in); err != nil {
		return nil, err
	}
	if in.View != "connections" {
		return nil, tb.Errorf(tb.ErrInvalidArgument, "view must be connections")
	}
	if len(c.mcpGraphViews(call)) == 0 {
		return nil, tb.Errorf(tb.ErrUnsupported, "Graph combines every account, so it needs a grant of all accounts")
	}
	if c.graph == nil || !c.graph.On() {
		return nil, tb.Errorf(tb.ErrUnsupported, "Graph is off")
	}
	id, err := parseID(in.PersonID, "person")
	if err != nil {
		return nil, err
	}
	s, err := c.mcpScopeFor(ctx, call)
	if err != nil {
		return nil, err
	}
	if convs, err := c.personScope(ctx, s, id, nil); err != nil || len(convs) == 0 {
		return nil, tb.Errorf(tb.ErrNotFound, "no such person")
	}
	cs, err := c.graphProfileConnections(call.Profile, id, -1)
	if err != nil {
		return nil, tb.Errorf(tb.ErrTemporarilyUnavailable, "Graph is unavailable")
	}
	type link struct {
		PersonID string   `json:"person_id"`
		Strength float64  `json:"strength"`
		Kinds    []string `json:"kinds"`
	}
	r := &tb.Result{}
	out := []link{}
	for _, cn := range cs {
		if len(out) == in.Size() {
			r.Truncated = true
			break
		}
		if convs, err := c.personScope(ctx, s, cn.Person.ID, nil); err != nil || len(convs) == 0 {
			continue
		}
		kinds := make([]string, 0, len(cn.Kinds))
		for _, k := range cn.Kinds {
			kinds = append(kinds, k.Kind)
		}
		out = append(out, link{PersonID: idStr(cn.Person.ID), Strength: cn.Weight, Kinds: kinds})
		r.Records = append(r.Records, tb.Record{Trust: tb.TrustUntrusted, Kind: "person", ProfileID: call.Profile,
			ItemID: idStr(cn.Person.ID), Sender: &tb.Sender{Name: cn.Person.Name}})
	}
	return r, r.SetData(map[string]any{"person_id": idStr(id), "connections": out})
}
