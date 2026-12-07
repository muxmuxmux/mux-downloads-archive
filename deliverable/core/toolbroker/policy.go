package toolbroker

import (
	"encoding/json"
	"fmt"
)

// Group is the user-facing action group a tool belongs to (mux-ai.md "Tools and approvals",
// mcp-server.md "Approval settings"). The user's approval settings choose a Decision per group.
type Group string

const (
	GroupRead     Group = "read"     // search and read chats, mail, People, calendars, stories, Graph
	GroupSend     Group = "send"     // messages, email, Blast sends
	GroupOrganize Group = "organize" // reactions and edits of the user's own messages on the network
	GroupLocal    Group = "local"    // changes inside Mux that send nothing: drafts, archive, reminders, Blast audiences
	GroupContacts Group = "contacts" // creating, editing and merging contacts
	GroupDelete   Group = "delete"   // deleting messages, drafts, contacts or chats
	GroupCalendar Group = "calendar" // creating and changing events
	GroupPhone    Group = "phone"    // device tools; never reachable by MCP clients
	GroupSettings Group = "settings" // rules and other settings changes
)

// Groups lists every group in display order.
var Groups = []Group{GroupRead, GroupLocal, GroupSend, GroupOrganize, GroupContacts, GroupDelete, GroupCalendar, GroupPhone, GroupSettings}

// Valid reports whether g is a known group.
func (g Group) Valid() bool {
	for _, x := range Groups {
		if x == g {
			return true
		}
	}
	return false
}

// Decision is what happens to a group's actions.
type Decision string

const (
	DecisionAllow Decision = "allow" // run without a card
	DecisionAsk   Decision = "ask"   // show an approval card
	DecisionNever Decision = "never" // blocked: hidden from the list and refused
)

// Valid reports whether d is a known decision.
func (d Decision) Valid() bool { return d == DecisionAllow || d == DecisionAsk || d == DecisionNever }

// Policy maps groups to decisions. A missing group takes its default.
type Policy map[Group]Decision

// DefaultDecision is the default for a group: reading, changes that stay inside Mux and the
// device's own phone tools are allowed; everything that reaches other people or providers asks.
// MCP clients never hold phone tools, whatever the policy.
func DefaultDecision(g Group) Decision {
	switch g {
	case GroupRead, GroupLocal, GroupPhone:
		return DecisionAllow
	}
	return DecisionAsk
}

// Decide returns the decision for g. An unknown or empty group always asks.
func (p Policy) Decide(g Group) Decision {
	if !g.Valid() {
		return DecisionAsk
	}
	if d, ok := p[g]; ok && d.Valid() {
		return d
	}
	return DefaultDecision(g)
}

// Clone copies the policy.
func (p Policy) Clone() Policy {
	if p == nil {
		return nil
	}
	out := make(Policy, len(p))
	for k, v := range p {
		out[k] = v
	}
	return out
}

// Full returns every group with its effective decision, for settings screens.
func (p Policy) Full() Policy {
	out := Policy{}
	for _, g := range Groups {
		out[g] = p.Decide(g)
	}
	return out
}

// Check rejects unknown groups and decisions.
func (p Policy) Check() error {
	for g, d := range p {
		if !g.Valid() {
			return fmt.Errorf("unknown action group %q", g)
		}
		if !d.Valid() {
			return fmt.Errorf("unknown decision %q", d)
		}
	}
	return nil
}

// UnmarshalJSON accepts a JSON object of group to decision.
func (p *Policy) UnmarshalJSON(b []byte) error {
	var m map[Group]Decision
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	*p = m
	return nil
}

// groupFor returns the call's group: the per-call one when the tool names it, else the static one.
func (t *Tool) groupFor(c *Call) Group {
	if t.GroupOf != nil {
		if g := t.GroupOf(c); g != "" {
			return g
		}
	}
	return t.Group
}

// changes reports whether a tool has an effect (it carries Prepare and Execute).
func (t *Tool) changes() bool { return t.Prepare != nil && t.Execute != nil }

// needsCard reports whether a call in group g under decision d shows an approval card.
// listedNeedsCard is the descriptor's NeedsApproval: whether a call may need a card under the
// policy. A GroupOf tool needs one when any group it can fall in does.
func (t *Tool) listedNeedsCard(p Policy) bool {
	if t.GroupOf != nil && len(t.OtherGroups) == 0 {
		return true
	}
	if t.needsCard(t.Group, p.Decide(t.Group)) {
		return true
	}
	for _, g := range t.OtherGroups {
		if t.needsCard(g, p.Decide(g)) {
			return true
		}
	}
	return false
}

func (t *Tool) needsCard(g Group, d Decision) bool {
	if t.AlwaysCard && d != DecisionNever {
		return true
	}
	if d != DecisionAsk {
		return false
	}
	// Device reads the user turned on for the session need no card (phone-tools.md).
	if g == GroupPhone && !t.changes() && t.Approval == ApprovalNone {
		return false
	}
	return true
}
