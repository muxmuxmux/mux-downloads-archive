package api

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"most/core/mcpserver"
	tb "most/core/toolbroker"
)

// Local drafts owned by an MCP client or agent session (mcp-server.md "Tool catalog"). They live
// in the MCP server's own database and never reach a provider.

const mcpDraftMax = 20000

func (c *Core) mcpDraftDB() (*mcpserver.DB, error) {
	srv, err := c.mcpServer()
	if err != nil {
		return nil, tb.Errorf(tb.ErrTemporarilyUnavailable, "drafts are unavailable")
	}
	return srv.DB(), nil
}

func draftOwner(call *tb.Call) string {
	return mcpserver.DraftOwner(string(call.Source), call.SessionID)
}

func draftRecord(d *mcpserver.Draft, profile string) tb.Record {
	f, _ := json.Marshal(map[string]any{"draft_id": idStr(d.ID), "kind": d.Kind, "route_ref": d.RouteRef, "revision": d.Revision})
	return tb.Record{Trust: tb.TrustUntrusted, Kind: "draft", ProfileID: profile, ItemID: idStr(d.ID), Subject: d.Subject,
		Body: d.Body, Time: d.Updated.UnixMilli(), Fields: f}
}

func (c *Core) registerMuxDraftTools(b *tb.Broker) {
	b.MustRegister(tb.RegistryMux, tb.Tool{
		Name: "mux.list_drafts", Group: tb.GroupRead, Title: "List drafts", Scopes: []tb.Scope{tb.ScopeDrafts}, Annotations: readOnly,
		Description: "Lists the drafts this client saved in the profile, newest first.",
		Input:       schema(pProfile+`,"kind":{"type":"string","enum":["message","email"]},`+pPage, "profile_id"),
		Run:         c.mcpListDrafts,
	})
	b.MustRegister(tb.RegistryMux, tb.Tool{
		Name: "mux.get_draft", Group: tb.GroupRead, Title: "Get draft", Scopes: []tb.Scope{tb.ScopeDrafts}, Annotations: readOnly,
		Description: "Returns one of this client's drafts with its revision.",
		Input:       schema(pProfile+`,"draft_id":{"type":"string"}`, "profile_id", "draft_id"),
		Run:         c.mcpGetDraft,
	})
	b.MustRegister(tb.RegistryMux, tb.Tool{
		Name: "mux.save_draft", Group: tb.GroupLocal, Title: "Save draft", Scopes: []tb.Scope{tb.ScopeDraftsWrite}, Approval: tb.ApprovalAgent,
		Description: "Saves a local draft owned by this client. It is never sent; the user can send it from Mux. " +
			"Pass draft_id and expected_revision to replace an existing draft.",
		Input: schema(pProfile+`,"kind":{"type":"string","enum":["message","email"]},"body":{"type":"string","minLength":1},`+
			`"route_ref":{"type":"string"},"subject":{"type":"string"},"draft_id":{"type":"string"},"expected_revision":{"type":"integer"}`,
			"profile_id", "kind", "body"),
		Run:     c.mcpSaveDraft,
		Prepare: c.prepareSaveDraft,
		Execute: func(ctx context.Context, call *tb.Call, _ *tb.Review) (*tb.Result, error) {
			return c.mcpSaveDraft(ctx, call)
		},
	})
	b.MustRegister(tb.RegistryMux, tb.Tool{
		Name: "mux.delete_draft", Group: tb.GroupLocal, Title: "Delete draft", Scopes: []tb.Scope{tb.ScopeDraftsWrite}, Approval: tb.ApprovalAgent,
		Annotations: tb.Annotations{Destructive: true},
		Description: "Deletes one of this client's drafts at the expected revision.",
		Input:       schema(pProfile+`,"draft_id":{"type":"string"},"expected_revision":{"type":"integer"}`, "profile_id", "draft_id", "expected_revision"),
		Run:         c.mcpDeleteDraft,
		Prepare: func(ctx context.Context, call *tb.Call) (*tb.Review, error) {
			return &tb.Review{Summary: "Delete a draft"}, nil
		},
		Execute: func(ctx context.Context, call *tb.Call, _ *tb.Review) (*tb.Result, error) {
			return c.mcpDeleteDraft(ctx, call)
		},
	})
}

func (c *Core) mcpListDrafts(ctx context.Context, call *tb.Call) (*tb.Result, error) {
	var in struct {
		ProfileID string `json:"profile_id"`
		Kind      string `json:"kind"`
		tb.Page
	}
	if err := call.Decode(&in); err != nil {
		return nil, err
	}
	db, err := c.mcpDraftDB()
	if err != nil {
		return nil, err
	}
	var after int64
	if in.Cursor != "" {
		if err := call.OpenCursor(in.Cursor, &after); err != nil {
			return nil, err
		}
	}
	ds, err := db.Drafts(ctx, draftOwner(call), call.Profile, in.Kind, after, in.Size()+1)
	if err != nil {
		return nil, tb.Errorf(tb.ErrTemporarilyUnavailable, "drafts are unavailable")
	}
	r := &tb.Result{}
	if len(ds) > in.Size() {
		ds = ds[:in.Size()]
		if r.NextCursor, err = call.SealCursor(ds[len(ds)-1].ID); err != nil {
			return nil, err
		}
	}
	for _, d := range ds {
		r.Records = append(r.Records, draftRecord(d, call.Profile))
	}
	return r, r.SetData(map[string]any{"count": len(ds)})
}

func (c *Core) mcpGetDraft(ctx context.Context, call *tb.Call) (*tb.Result, error) {
	var in struct {
		ProfileID string `json:"profile_id"`
		DraftID   string `json:"draft_id"`
	}
	if err := call.Decode(&in); err != nil {
		return nil, err
	}
	d, err := c.ownDraft(ctx, call, in.DraftID)
	if err != nil {
		return nil, err
	}
	return &tb.Result{Records: []tb.Record{draftRecord(d, call.Profile)}}, nil
}

func (c *Core) ownDraft(ctx context.Context, call *tb.Call, draftID string) (*mcpserver.Draft, error) {
	id, err := parseID(draftID, "draft")
	if err != nil {
		return nil, err
	}
	db, err := c.mcpDraftDB()
	if err != nil {
		return nil, err
	}
	d, err := db.Draft(ctx, draftOwner(call), call.Profile, id)
	if err != nil {
		return nil, tb.Errorf(tb.ErrTemporarilyUnavailable, "drafts are unavailable")
	}
	if d == nil {
		return nil, tb.Errorf(tb.ErrNotFound, "no such draft")
	}
	return d, nil
}

type saveDraftArgs struct {
	ProfileID        string `json:"profile_id"`
	Kind             string `json:"kind"`
	Body             string `json:"body"`
	RouteRef         string `json:"route_ref"`
	Subject          string `json:"subject"`
	DraftID          string `json:"draft_id"`
	ExpectedRevision int64  `json:"expected_revision"`
}

func (c *Core) checkSaveDraft(ctx context.Context, call *tb.Call) (*saveDraftArgs, error) {
	var in saveDraftArgs
	if err := call.Decode(&in); err != nil {
		return nil, err
	}
	if in.Kind != "message" && in.Kind != "email" {
		return nil, tb.Errorf(tb.ErrInvalidArgument, "kind must be message or email")
	}
	if strings.TrimSpace(in.Body) == "" || !utf8.ValidString(in.Body) || len([]rune(in.Body)) > mcpDraftMax {
		return nil, tb.Errorf(tb.ErrInvalidArgument, "body must be 1 to %d characters", mcpDraftMax)
	}
	if len([]rune(in.Subject)) > 300 {
		return nil, tb.Errorf(tb.ErrInvalidArgument, "subject is too long")
	}
	if in.RouteRef != "" {
		chat, ok := strings.CutPrefix(in.RouteRef, "chat:")
		if !ok {
			return nil, tb.Errorf(tb.ErrInvalidArgument, "route_ref must come from a chat or mux_list_routes")
		}
		s, err := c.mcpScopeFor(ctx, call)
		if err != nil {
			return nil, err
		}
		if _, err := c.scopedConv(ctx, s, chat); err != nil {
			return nil, err
		}
	}
	if in.DraftID != "" && in.ExpectedRevision <= 0 {
		return nil, tb.Errorf(tb.ErrInvalidArgument, "expected_revision is required to replace a draft")
	}
	return &in, nil
}

func (c *Core) prepareSaveDraft(ctx context.Context, call *tb.Call) (*tb.Review, error) {
	in, err := c.checkSaveDraft(ctx, call)
	if err != nil {
		return nil, err
	}
	d, _ := json.Marshal(map[string]any{"action": "save_draft", "kind": in.Kind, "route_ref": in.RouteRef,
		"subject": in.Subject, "body": in.Body})
	return &tb.Review{Summary: "Save a " + in.Kind + " draft", Detail: d}, nil
}

func (c *Core) mcpSaveDraft(ctx context.Context, call *tb.Call) (*tb.Result, error) {
	in, err := c.checkSaveDraft(ctx, call)
	if err != nil {
		return nil, err
	}
	db, err := c.mcpDraftDB()
	if err != nil {
		return nil, err
	}
	d := &mcpserver.Draft{Profile: call.Profile, Kind: in.Kind, RouteRef: in.RouteRef, Subject: in.Subject, Body: in.Body}
	if in.DraftID != "" {
		if d.ID, err = parseID(in.DraftID, "draft"); err != nil {
			return nil, err
		}
	}
	saved, err := db.SaveDraft(ctx, draftOwner(call), d, in.ExpectedRevision, c.now())
	switch {
	case errors.Is(err, mcpserver.ErrRevision):
		return nil, tb.Errorf(tb.ErrStaleReview, "the draft changed or does not exist; read it again")
	case err != nil && strings.HasPrefix(err.Error(), "too many drafts"):
		return nil, tb.Errorf(tb.ErrRateLimited, "too many drafts; delete some first")
	case err != nil:
		return nil, tb.Errorf(tb.ErrTemporarilyUnavailable, "the draft was not saved")
	}
	r := &tb.Result{}
	return r, r.SetData(map[string]any{"draft_id": idStr(saved.ID), "revision": saved.Revision})
}

func (c *Core) mcpDeleteDraft(ctx context.Context, call *tb.Call) (*tb.Result, error) {
	var in struct {
		ProfileID        string `json:"profile_id"`
		DraftID          string `json:"draft_id"`
		ExpectedRevision int64  `json:"expected_revision"`
	}
	if err := call.Decode(&in); err != nil {
		return nil, err
	}
	id, err := parseID(in.DraftID, "draft")
	if err != nil {
		return nil, err
	}
	db, err := c.mcpDraftDB()
	if err != nil {
		return nil, err
	}
	if err := db.DeleteDraft(ctx, draftOwner(call), call.Profile, id, in.ExpectedRevision); err != nil {
		return nil, tb.Errorf(tb.ErrStaleReview, "the draft changed or does not exist; read it again")
	}
	r := &tb.Result{}
	return r, r.SetData(map[string]any{"deleted": true})
}
