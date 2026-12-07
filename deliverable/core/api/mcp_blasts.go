package api

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"most/core/store"
	tb "most/core/toolbroker"
)

// Blast reads for MCP (mcp-server.md "Tool catalog"). A Blast's audience is filtered to the
// client's grant: out-of-scope targets are left out without a count, and reply previews, which
// can come from any member's chat, are never returned.

func (c *Core) registerMuxBlastReadTools(b *tb.Broker) {
	b.MustRegister(tb.RegistryMux, tb.Tool{
		Name: "mux.list_blasts", Group: tb.GroupRead, Title: "List Blasts", Scopes: []tb.Scope{tb.ScopeBlasts}, Annotations: readOnly,
		Description: "Lists saved Blasts (named audiences) that have at least one member inside this client's access, newest activity first.",
		Input:       schema(pProfile+`,`+pPage, "profile_id"),
		Run:         c.mcpListBlasts,
	})
	b.MustRegister(tb.RegistryMux, tb.Tool{
		Name: "mux.get_blast", Group: tb.GroupRead, Title: "Get Blast", Scopes: []tb.Scope{tb.ScopeBlasts}, Annotations: readOnly,
		Description: "Returns a saved Blast's members that are inside this client's access, with their exact routes.",
		Input:       schema(pProfile+`,"blast_id":{"type":"string"}`, "profile_id", "blast_id"),
		Run:         c.mcpGetBlast,
	})
}

type mcpBlastMember struct {
	PersonID  string `json:"person_id,omitempty"`
	ChatID    string `json:"chat_id"`
	RouteRef  string `json:"route_ref"`
	Network   string `json:"network"`
	AccountID string `json:"account_id"`
	Eligible  bool   `json:"eligible"`
}

// scopedBlastMembers keeps the members whose exact chat is inside the grant.
func (c *Core) scopedBlastMembers(ctx context.Context, s *mcpScope, group *store.BlastGroup) ([]mcpBlastMember, []string, error) {
	// A Blast saved in one profile belongs to that profile.
	if group.ProfileID != "" && s.call.Profile != store.EverythingProfile && group.ProfileID != s.call.Profile {
		return nil, nil, nil
	}
	rows, lanes, err := c.blastMemberRows(group, nil, nil)
	if err != nil {
		return nil, nil, tb.Errorf(tb.ErrTemporarilyUnavailable, "Blasts are unavailable")
	}
	var out []mcpBlastMember
	var names []string
	for i, m := range rows {
		// The resolved lane names the exact chat; an address-only route has none and is left out.
		var convID int64
		if i < len(lanes) && lanes[i] != nil && lanes[i].AddressRoute == "" {
			convID = lanes[i].ConversationID
		}
		if convID == 0 {
			convID = m.ConversationID
		}
		if convID == 0 {
			convID = m.PreferredConversationID
		}
		if convID == 0 {
			continue
		}
		cv, err := c.reads.GetConversation(ctx, convID)
		if err != nil || cv == nil || !s.route(cv) {
			continue
		}
		bm := mcpBlastMember{ChatID: idStr(cv.ID), RouteRef: "chat:" + idStr(cv.ID), Network: cv.Network, AccountID: cv.AccountID, Eligible: m.Eligible}
		if m.PersonID != nil {
			bm.PersonID = idStr(*m.PersonID)
		}
		out = append(out, bm)
		names = append(names, m.Name)
	}
	return out, names, nil
}

func (c *Core) mcpListBlasts(ctx context.Context, call *tb.Call) (*tb.Result, error) {
	var in struct {
		ProfileID string `json:"profile_id"`
		tb.Page
	}
	if err := call.Decode(&in); err != nil {
		return nil, err
	}
	s, err := c.mcpScopeFor(ctx, call)
	if err != nil {
		return nil, err
	}
	groups, err := c.reads.BlastGroups(ctx, 0)
	if err != nil {
		return nil, tb.Errorf(tb.ErrTemporarilyUnavailable, "Blasts are unavailable")
	}
	start := 0
	if in.Cursor != "" {
		if err := call.OpenCursor(in.Cursor, &start); err != nil {
			return nil, err
		}
	}
	type blast struct {
		BlastID string `json:"blast_id"`
		Members int    `json:"members_in_access"`
	}
	r := &tb.Result{}
	out := []blast{}
	for i, g := range groups {
		if i < start {
			continue
		}
		if len(out) == in.Size() {
			if r.NextCursor, err = call.SealCursor(i); err != nil {
				return nil, err
			}
			break
		}
		members, _, err := c.scopedBlastMembers(ctx, s, g)
		if err != nil {
			return nil, err
		}
		if len(members) == 0 {
			continue
		}
		out = append(out, blast{BlastID: idStr(g.ID), Members: len(members)})
		// The name is the user's own label, but it is still text, so it travels as a record.
		r.Records = append(r.Records, tb.Record{Trust: tb.TrustUntrusted, Kind: "blast", ProfileID: call.Profile,
			ItemID: idStr(g.ID), Subject: g.Name})
	}
	return r, r.SetData(map[string]any{"blasts": out})
}

func (c *Core) mcpGetBlast(ctx context.Context, call *tb.Call) (*tb.Result, error) {
	var in struct {
		ProfileID string `json:"profile_id"`
		BlastID   string `json:"blast_id"`
	}
	if err := call.Decode(&in); err != nil {
		return nil, err
	}
	id, err := parseID(in.BlastID, "Blast")
	if err != nil {
		return nil, err
	}
	s, err := c.mcpScopeFor(ctx, call)
	if err != nil {
		return nil, err
	}
	group, err := c.readBlastGroup(id)
	if err != nil || group == nil {
		return nil, tb.Errorf(tb.ErrNotFound, "no such Blast")
	}
	members, names, err := c.scopedBlastMembers(ctx, s, group)
	if err != nil {
		return nil, err
	}
	if len(members) == 0 {
		return nil, tb.Errorf(tb.ErrNotFound, "no such Blast")
	}
	r := &tb.Result{Records: []tb.Record{{Trust: tb.TrustUntrusted, Kind: "blast", ProfileID: call.Profile,
		ItemID: idStr(group.ID), Subject: group.Name}}}
	for i, m := range members {
		r.Records = append(r.Records, tb.Record{Trust: tb.TrustUntrusted, Kind: "blast_member", ProfileID: call.Profile,
			NetworkID: m.Network, SourceAccountID: m.AccountID, ConversationID: m.ChatID, ItemID: m.PersonID,
			Sender: &tb.Sender{Name: names[i]}})
	}
	return r, r.SetData(map[string]any{"blast_id": idStr(group.ID), "members": members})
}

// ---- reviewed Blast sends ----

// mcpSendBlast previews and sends a Blast through the composer's reviewed path; tests replace it.
func (c *Core) mcpSendBlast(groupID int64, body string) (int64, error) {
	c.mcp.mu.Lock()
	f := c.mcp.sendBlast
	c.mcp.mu.Unlock()
	if f != nil {
		return f(groupID, body)
	}
	pv, err := c.previewBlast(blastPreviewParams{ID: groupID, Body: body})
	if err != nil {
		return 0, err
	}
	if !pv.CanSend || pv.ReviewID == "" {
		return 0, errors.New("the Blast cannot be sent now")
	}
	b, err := c.sendReviewedBlast(blastActionParams{ID: groupID, ReviewID: pv.ReviewID})
	if err != nil || b == nil {
		return 0, err
	}
	return b.ID, nil
}

type blastSendRecipient struct {
	Name      string `json:"name"`
	Network   string `json:"network"`
	AccountID string `json:"account_id"`
	ChatID    string `json:"chat_id,omitempty"`
	Text      string `json:"text"`
}

type blastSendDetail struct {
	Action     string               `json:"action"`
	BlastID    string               `json:"blast_id"`
	Blast      string               `json:"blast"`
	Revision   int64                `json:"revision"`
	Body       string               `json:"body"`
	Recipients []blastSendRecipient `json:"recipients"`
	Warnings   []string             `json:"warnings,omitempty"`
	Seconds    int                  `json:"estimated_seconds"`
}

func (c *Core) registerMuxBlastWriteTools(b *tb.Broker) {
	b.MustRegister(tb.RegistryMux, tb.Tool{
		Name: "mux.blast_send", Group: tb.GroupSend, Title: "Send a Blast",
		Description: "Sends one message to every member of a saved Blast, at the Blast's expected_revision. " +
			"Every member must be inside this client's access. Sends are throttled with the usual ban-safety limits." +
			" If the user's approval settings ask for it, the call waits for their decision and returns the outcome; declined or unanswered means nothing was done.",
		Scopes:      []tb.Scope{tb.ScopeBlasts, tb.ScopeBlastsSend},
		Approval:    tb.ApprovalAlways,
		Annotations: tb.Annotations{OpenWorld: true},
		Input: schema(pProfile+`,"blast_id":{"type":"string"},"expected_revision":{"type":"integer"},"body":{"type":"string","minLength":1},`+
			`"request_id":{"type":"string"}`, "profile_id", "blast_id", "expected_revision", "body"),
		Prepare: func(ctx context.Context, call *tb.Call) (*tb.Review, error) {
			d, err := c.resolveBlastSend(ctx, call)
			if err != nil {
				return nil, err
			}
			raw, _ := json.Marshal(d)
			rv := &tb.Review{Summary: "Send a Blast to " + strconv.Itoa(len(d.Recipients)) + " chats", Detail: raw, ResultClass: "send_status"}
			for _, r := range d.Recipients {
				rv.Networks = append(rv.Networks, r.Network)
				if r.ChatID != "" {
					rv.Conversations = append(rv.Conversations, r.ChatID)
				}
			}
			return rv, nil
		},
		Execute: func(ctx context.Context, call *tb.Call, _ *tb.Review) (*tb.Result, error) {
			if !call.Approved {
				return nil, tb.Errorf(tb.ErrApprovalRequired, "the user has not approved this")
			}
			d, err := c.resolveBlastSend(ctx, call)
			if err != nil {
				return nil, err
			}
			id, _ := parseID(d.BlastID, "Blast")
			bid, err := c.mcpSendBlast(id, d.Body)
			if err != nil {
				return nil, tb.Errorf(tb.ErrTemporarilyUnavailable, "the Blast was not sent")
			}
			r := &tb.Result{}
			return r, r.SetData(map[string]any{"status": "queued", "broadcast_id": idStr(bid),
				"note": "Sends go out over time under the throttles; queued is not delivered."})
		},
	})
}

func (c *Core) resolveBlastSend(ctx context.Context, call *tb.Call) (*blastSendDetail, error) {
	var in struct {
		ProfileID        string `json:"profile_id"`
		BlastID          string `json:"blast_id"`
		ExpectedRevision int64  `json:"expected_revision"`
		Body             string `json:"body"`
		RequestID        string `json:"request_id"`
	}
	if err := call.Decode(&in); err != nil {
		return nil, err
	}
	body := strings.TrimSpace(in.Body)
	if body == "" || len([]rune(body)) > mcpMessageMax {
		return nil, tb.Errorf(tb.ErrInvalidArgument, "body must be 1 to %d characters", mcpMessageMax)
	}
	id, err := parseID(in.BlastID, "Blast")
	if err != nil {
		return nil, err
	}
	s, err := c.mcpScopeFor(ctx, call)
	if err != nil {
		return nil, err
	}
	group, err := c.readBlastGroup(id)
	if err != nil || group == nil {
		return nil, tb.Errorf(tb.ErrNotFound, "no such Blast")
	}
	if group.ProfileID != "" && call.Profile != store.EverythingProfile && group.ProfileID != call.Profile {
		return nil, tb.Errorf(tb.ErrNotFound, "no such Blast")
	}
	if group.Revision != in.ExpectedRevision {
		return nil, tb.Errorf(tb.ErrStaleReview, "the Blast changed; read it again")
	}
	rows, lanes, err := c.blastMemberRows(group, nil, nil)
	if err != nil {
		return nil, tb.Errorf(tb.ErrTemporarilyUnavailable, "Blasts are unavailable")
	}
	pv := &blastPreview{broadcastPreview: broadcastPreview{Recipients: rows, Warnings: []string{}}, AvailableTokens: []string{}}
	if err := c.resolveBlastTexts(body, rows, lanes, pv); err != nil {
		return nil, tb.Errorf(tb.ErrInvalidArgument, "the message cannot be used for this Blast")
	}
	summarizeBroadcastPreview(&pv.broadcastPreview)
	d := &blastSendDetail{Action: "send_blast", BlastID: idStr(group.ID), Blast: group.Name, Revision: group.Revision,
		Body: body, Warnings: pv.Warnings, Seconds: pv.EstimatedSeconds}
	for i, row := range rows {
		lane := lanes[i]
		if !row.Eligible || lane == nil {
			return nil, tb.Errorf(tb.ErrUnsupported, "a member of this Blast cannot receive it now; review the Blast in Mux")
		}
		// Every destination must be inside the client's grant, or the proposal would reach beyond it.
		rec := blastSendRecipient{Name: row.Name, Network: lane.Network, AccountID: lane.FrozenAccountID, Text: row.Text}
		if lane.AddressRoute == "" {
			cv, err := c.reads.GetConversation(ctx, lane.ConversationID)
			if err != nil || cv == nil || !s.route(cv) {
				return nil, tb.Errorf(tb.ErrUnsupported, "this Blast includes chats outside this client's access")
			}
			rec.ChatID, rec.AccountID = idStr(cv.ID), cv.AccountID
		} else if lane.FrozenAccountID == "" || !call.AccountAllowed(lane.Network, lane.FrozenAccountID) {
			return nil, tb.Errorf(tb.ErrUnsupported, "this Blast includes chats outside this client's access")
		}
		d.Recipients = append(d.Recipients, rec)
	}
	if len(d.Recipients) == 0 {
		return nil, tb.Errorf(tb.ErrUnsupported, "this Blast has no members")
	}
	return d, nil
}

// ---- reviewed Blast audience changes ----

type blastSaveDetail struct {
	Action   string   `json:"action"`
	BlastID  string   `json:"blast_id,omitempty"`
	Name     string   `json:"name"`
	Revision int64    `json:"revision,omitempty"`
	ChatIDs  []string `json:"chat_ids"`
	Chats    []string `json:"chats"`
	params   blastGroupParams
}

// mcpSaveBlast runs the composer's save; tests replace it.
func (c *Core) mcpSaveBlast(p blastGroupParams) (int64, error) {
	c.mcp.mu.Lock()
	f := c.mcp.saveBlast
	c.mcp.mu.Unlock()
	if f != nil {
		return f(p)
	}
	g, err := c.saveBlastGroup(p)
	if err != nil || g == nil {
		return 0, err
	}
	return g.ID, nil
}

func (c *Core) registerMuxBlastSaveTools(b *tb.Broker) {
	b.MustRegister(tb.RegistryMux, tb.Tool{
		Name: "mux.blast_save", Group: tb.GroupLocal, Title: "Save a Blast audience",
		Description: "Creates a saved Blast, or replaces an existing one's audience at its expected_revision, " +
			"from exact chat routes. It sends nothing. An existing Blast can only be changed when all its members are inside this client's access. If the user's approval settings ask for it, the call waits for their decision and returns the outcome; declined or unanswered means nothing was done.",
		Scopes:   []tb.Scope{tb.ScopeBlasts, tb.ScopeBlastsWrite},
		Approval: tb.ApprovalAlways,
		Input: schema(pProfile+`,"name":{"type":"string","minLength":1},"audience_route_refs":{"type":"array","items":{"type":"string"},"minItems":1,"maxItems":100},`+
			`"blast_id":{"type":"string"},"expected_revision":{"type":"integer"},"request_id":{"type":"string"}`,
			"profile_id", "name", "audience_route_refs"),
		Prepare: func(ctx context.Context, call *tb.Call) (*tb.Review, error) {
			d, err := c.resolveBlastSave(ctx, call)
			if err != nil {
				return nil, err
			}
			raw, _ := json.Marshal(d)
			verb := "Create the Blast “"
			if d.BlastID != "" {
				verb = "Change the audience of “"
			}
			return &tb.Review{Summary: verb + d.Name + "” (" + strconv.Itoa(len(d.ChatIDs)) + " chats)", Detail: raw}, nil
		},
		Execute: func(ctx context.Context, call *tb.Call, _ *tb.Review) (*tb.Result, error) {
			if !call.Approved {
				return nil, tb.Errorf(tb.ErrApprovalRequired, "the user has not approved this")
			}
			d, err := c.resolveBlastSave(ctx, call)
			if err != nil {
				return nil, err
			}
			id, err := c.mcpSaveBlast(d.params)
			if err != nil {
				return nil, tb.Errorf(tb.ErrUnsupported, "the Blast was not saved")
			}
			r := &tb.Result{}
			return r, r.SetData(map[string]any{"status": "saved", "blast_id": idStr(id)})
		},
	})
}

func (c *Core) resolveBlastSave(ctx context.Context, call *tb.Call) (*blastSaveDetail, error) {
	var in struct {
		ProfileID        string   `json:"profile_id"`
		Name             string   `json:"name"`
		Routes           []string `json:"audience_route_refs"`
		BlastID          string   `json:"blast_id"`
		ExpectedRevision int64    `json:"expected_revision"`
		RequestID        string   `json:"request_id"`
	}
	if err := call.Decode(&in); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || len([]rune(name)) > 100 || len(in.Routes) == 0 || len(in.Routes) > 100 {
		return nil, tb.Errorf(tb.ErrInvalidArgument, "a Blast needs a name and 1 to 100 routes")
	}
	s, err := c.mcpScopeFor(ctx, call)
	if err != nil {
		return nil, err
	}
	d := &blastSaveDetail{Action: "save_blast", Name: name, ChatIDs: []string{}, Chats: []string{}}
	d.params = blastGroupParams{Name: name}
	if call.Profile != store.EverythingProfile {
		d.params.ProfileID = call.Profile
	}
	if in.BlastID != "" {
		id, err := parseID(in.BlastID, "Blast")
		if err != nil {
			return nil, err
		}
		group, err := c.readBlastGroup(id)
		if err != nil || group == nil {
			return nil, tb.Errorf(tb.ErrNotFound, "no such Blast")
		}
		if group.ProfileID != "" && call.Profile != store.EverythingProfile && group.ProfileID != call.Profile {
			return nil, tb.Errorf(tb.ErrNotFound, "no such Blast")
		}
		if group.Revision != in.ExpectedRevision {
			return nil, tb.Errorf(tb.ErrStaleReview, "the Blast changed; read it again")
		}
		members, _, err := c.scopedBlastMembers(ctx, s, group)
		if err != nil {
			return nil, err
		}
		if len(members) == 0 {
			return nil, tb.Errorf(tb.ErrNotFound, "no such Blast")
		}
		if len(members) != len(group.Members) {
			return nil, tb.Errorf(tb.ErrUnsupported, "this Blast has members outside this client's access")
		}
		d.BlastID, d.Revision = idStr(group.ID), group.Revision
		d.params.ID = group.ID
		d.params.ProfileID = group.ProfileID
	}
	seen := map[int64]bool{}
	for _, ref := range in.Routes {
		chat, ok := strings.CutPrefix(ref, "chat:")
		if !ok {
			return nil, tb.Errorf(tb.ErrInvalidArgument, "audience_route_refs must come from chats or mux_list_routes")
		}
		id, err := parseID(chat, "chat")
		if err != nil {
			return nil, err
		}
		cv, err := c.reads.GetConversation(ctx, id)
		if err != nil || cv == nil || !s.route(cv) {
			return nil, tb.Errorf(tb.ErrNotFound, "no such chat")
		}
		if seen[cv.ID] {
			continue
		}
		seen[cv.ID] = true
		convID := cv.ID
		d.ChatIDs = append(d.ChatIDs, idStr(cv.ID))
		d.Chats = append(d.Chats, cv.Title)
		d.params.Members = append(d.params.Members, struct {
			ThreadID       string `json:"thread_id"`
			ConversationID *int64 `json:"conversation_id"`
			RouteID        string `json:"route_id"`
		}{ThreadID: store.ThreadIDOf(cv), ConversationID: &convID})
	}
	return d, nil
}
