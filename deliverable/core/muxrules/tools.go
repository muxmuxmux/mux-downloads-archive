package muxrules

import (
	"context"
	"encoding/json"
	"errors"

	"most/core/muxai"
	"most/core/toolbroker"
)

// ToolProposeRule is the mux assistant tool that turns the user's direct request into a rule proposal.
const ToolProposeRule = "mux.propose_rule"

const proposeRuleSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["profile_id", "events", "accounts", "actions"],
  "properties": {
    "profile_id": {"type": "string"},
    "request_id": {"type": "string"},
    "rule_id": {"type": "string", "description": "Set only to propose a new revision of an existing rule."},
    "events": {"type": "array", "items": {"enum": ["incoming_mail", "incoming_message"]}},
    "accounts": {"type": "array", "items": {"type": "string"}, "description": "Exact account IDs."},
    "when": {"$ref": "#/$defs/condition"},
    "actions": {"type": "array", "maxItems": 3, "items": {
      "type": "object", "additionalProperties": false,
      "properties": {
        "group_notifications": {"type": "object", "additionalProperties": false, "required": ["window_seconds", "group_by"],
          "properties": {"window_seconds": {"type": "integer"}, "group_by": {"enum": ["account", "conversation"]}}},
        "draft_on_match": {"type": "object", "additionalProperties": false, "required": ["body"],
          "properties": {"body": {"type": "string"}}},
        "background_turn": {"type": "object", "additionalProperties": false, "required": ["account_id", "prompt"],
          "properties": {"account_id": {"type": "string"}, "prompt": {"type": "string"},
            "max_calls": {"type": "integer", "maximum": 3}, "max_tokens": {"type": "integer", "maximum": 20000}}}
      }}},
    "limits": {"type": "object", "additionalProperties": false,
      "properties": {"daily_runs": {"type": "integer", "maximum": 20}, "cooldown_seconds": {"type": "integer"}}},
    "one_shot": {"type": "boolean"},
    "expires_at": {"type": "string", "format": "date-time"}
  },
  "$defs": {"condition": {"type": "object", "additionalProperties": false, "properties": {
    "all": {"type": "array", "items": {"$ref": "#/$defs/condition"}},
    "any": {"type": "array", "items": {"$ref": "#/$defs/condition"}},
    "field": {"enum": ["account", "sender_address", "sender_provider_id", "conversation", "active_hours"]},
    "value": {"type": "string"},
    "hours": {"type": "object", "additionalProperties": false, "required": ["time_zone", "start", "end"],
      "properties": {"time_zone": {"type": "string"}, "start": {"type": "string"}, "end": {"type": "string"},
        "days": {"type": "array", "items": {"type": "integer"}}}}
  }}}
}`

type proposeArgs struct {
	ProfileID string `json:"profile_id"`
	RequestID string `json:"request_id,omitempty"`
	RuleProposal
}

// RegisterTools registers mux.propose_rule in the mux registry. It needs the rule.create scope in
// the grant and in the turn's verified intent, and always needs the user's approval. Background
// sources never see it, so a background turn cannot create, edit or enable a rule.
func RegisterTools(b *toolbroker.Broker, svc *Service) error {
	prepare := func(ctx context.Context, c *toolbroker.Call) (*Review, error) {
		if c.Source != toolbroker.SourceMuxAI {
			return nil, toolbroker.Errorf(toolbroker.ErrNotFound, "no such tool")
		}
		var in proposeArgs
		if err := c.Decode(&in); err != nil {
			return nil, err
		}
		// Whether the rule may send comes from the user's own message in this turn, never from
		// the proposal (mux-ai.md "Sending from background turns").
		text := ""
		if svc.o.UserText != nil {
			if t, ok := svc.o.UserText(c.SessionID); ok {
				text = t
			}
		}
		in.Spec.BindRequest(text)
		rv, err := svc.ReviewProposal(ctx, c.Profile, in.RuleProposal, c.AccountAllowed)
		if err != nil {
			var ve *ValidationError
			if errors.As(err, &ve) {
				return nil, toolbroker.Errorf(toolbroker.ErrInvalidArgument, "%s", ve.Msg)
			}
			return nil, err
		}
		return &rv, nil
	}
	return b.Register(toolbroker.RegistryMux, toolbroker.Tool{
		Name:  ToolProposeRule,
		Title: "Propose a rule",
		// Creating a rule changes the mux assistant's settings (mux-ai.md "Approval settings").
		Group: toolbroker.GroupSettings,
		Description: "Propose a rule the user asked for in this chat: on new incoming mail or messages in exact " +
			"accounts, matching exact senders, conversations or active hours, group notifications, leave a " +
			"draft or run a background turn. The user reviews and approves it. When the user's message asks mux to " +
			"reply or send, the rule's background turn may reply in the matched chat by itself; mux decides that " +
			"from the user's words, not from this proposal.",
		Input:    json.RawMessage(proposeRuleSchema),
		Scopes:   []toolbroker.Scope{muxai.ScopeRuleCreate},
		Profile:  toolbroker.ProfileRequired,
		Approval: toolbroker.ApprovalAlways,
		Prepare: func(ctx context.Context, c *toolbroker.Call) (*toolbroker.Review, error) {
			rv, err := prepare(ctx, c)
			if err != nil {
				return nil, err
			}
			return &toolbroker.Review{Summary: rv.Summary, Detail: rv.Detail, ResultClass: "receipt"}, nil
		},
		Execute: func(ctx context.Context, c *toolbroker.Call, _ *toolbroker.Review) (*toolbroker.Result, error) {
			// The broker has just re-prepared and matched the approved digest.
			rv, err := prepare(ctx, c)
			if err != nil {
				return nil, err
			}
			r, err := svc.SaveApproved(ctx, c.Profile, c.SessionID, *rv)
			if errors.Is(err, ErrConflict) {
				return nil, toolbroker.Errorf(toolbroker.ErrStaleReview, "the rule changed since review; propose it again")
			}
			if err != nil {
				return nil, err
			}
			res := &toolbroker.Result{}
			_ = res.SetData(map[string]any{"status": "saved", "rule_id": r.ID, "revision": r.Revision, "state": r.State})
			return res, nil
		},
	})
}
