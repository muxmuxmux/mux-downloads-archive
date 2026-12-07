package muxfollowup

import (
	"context"
	"encoding/json"
	"errors"

	"most/core/toolbroker"
)

// The mux assistant's follow-up tools (mux-ai.md "Scheduled follow-ups").
const (
	ToolSchedule = "mux.schedule_followup"
	ToolList     = "mux.list_followups"
	ToolEdit     = "mux.edit_followup"
	ToolCancel   = "mux.cancel_followup"
)

const whenProps = `
    "in_minutes": {"type": "integer", "minimum": 1, "description": "A relative time: in 2 hours is 120. Not with time, date or repeat."},
    "time": {"type": "string", "description": "A local time of day, HH:MM, 24-hour, in the user's time zone."},
    "date": {"type": "string", "description": "today, tomorrow or YYYY-MM-DD, with time. Without it, the next time that clock time comes."},
    "repeat": {"type": "object", "additionalProperties": false, "required": ["freq"],
      "description": "A recurring follow-up. Its time of day is time, unless by_hour and by_minute are given.",
      "properties": {
        "freq": {"enum": ["daily", "weekly"]},
        "by_day": {"type": "array", "items": {"enum": ["MO", "TU", "WE", "TH", "FR", "SA", "SU"]}, "description": "Weekly needs at least one. Every weekday is daily on MO to FR."},
        "by_hour": {"type": "array", "items": {"type": "integer", "minimum": 0, "maximum": 23}},
        "by_minute": {"type": "array", "items": {"type": "integer", "minimum": 0, "maximum": 59}},
        "until": {"type": "string", "description": "Last local date, YYYY-MM-DD, inclusive. Not with count."},
        "count": {"type": "integer", "minimum": 1, "description": "Total number of runs. Not with until."}
      }}`

const instructionProp = `
    "instruction": {"type": "string", "description": "What mux does when it runs, quoted exactly from the user's message in this chat. Copy their words; do not rephrase. Leave it out to use the whole message."}`

const scheduleSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["profile_id"],
  "properties": {
    "profile_id": {"type": "string"},
    "request_id": {"type": "string"},` + instructionProp + `,` + whenProps + `,
    "context": {"type": "object", "additionalProperties": false, "description": "IDs the instruction refers to, from earlier tool results. Never content.",
      "properties": {
        "conversation_ids": {"type": "array", "items": {"type": "string"}},
        "item_ids": {"type": "array", "items": {"type": "string"}},
        "thread_ids": {"type": "array", "items": {"type": "string"}}
      }}
  }
}`

const editSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["profile_id", "id"],
  "properties": {
    "profile_id": {"type": "string"},
    "request_id": {"type": "string"},
    "id": {"type": "string"},` + instructionProp + `,` + whenProps + `
  }
}`

const idSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["profile_id", "id"],
  "properties": {"profile_id": {"type": "string"}, "request_id": {"type": "string"}, "id": {"type": "string"}}
}`

const listSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["profile_id"],
  "properties": {"profile_id": {"type": "string"}, "request_id": {"type": "string"}}
}`

// UserTextFunc returns the composer text of the interactive mux turn with this ID; ok is false
// for any other session.
type UserTextFunc func(turnID string) (text string, ok bool)

// RegisterTools registers the follow-up tools in the mux registry.
//
// They are in the Read group, the one group whose default is Allow, because they change only
// mux's own schedule: nothing reaches another person, account or provider when a follow-up is
// saved, and every run is a background turn under the approval settings. They are Interactive, so
// only interactive mux turns see them: background turns (rule runs and follow-up runs) and MCP
// clients never do. The instruction is bound to the user's own message through userText.
func RegisterTools(b *toolbroker.Broker, svc *Service, userText UserTextFunc) error {
	interactive := func(c *toolbroker.Call) (string, error) {
		if c.Source != toolbroker.SourceMuxAI {
			return "", toolbroker.Errorf(toolbroker.ErrNotFound, "no such tool")
		}
		text, ok := userText(c.SessionID)
		if !ok {
			return "", toolbroker.Errorf(toolbroker.ErrDenied, "only the user's message in the mux chat can change follow-ups")
		}
		return text, nil
	}
	// A request the model can fix comes back as data with the reason, so it can correct itself
	// or tell the user; the broker's error classes carry no message.
	answer := func(f Followup, status string, err error) (*toolbroker.Result, error) {
		var ve *ValidationError
		switch {
		case errors.As(err, &ve):
			res := &toolbroker.Result{}
			_ = res.SetData(map[string]any{"status": "not_" + status, "reason": ve.Msg})
			return res, nil
		case errors.Is(err, ErrNotFound):
			return nil, toolbroker.Errorf(toolbroker.ErrNotFound, "no such follow-up")
		case errors.Is(err, ErrConflict):
			return nil, toolbroker.Errorf(toolbroker.ErrStaleReview, "the follow-up changed; list it again")
		case err != nil:
			return nil, err
		}
		res := &toolbroker.Result{}
		v := ViewOf(f)
		_ = res.SetData(map[string]any{"status": status, "followup": v,
			// The exact stored text, shown to the user too in the chat's card.
			"stored_instruction": f.Instruction, "when": v.When})
		return res, nil
	}
	common := func(t toolbroker.Tool) toolbroker.Tool {
		t.Group = toolbroker.GroupRead
		t.Profile = toolbroker.ProfileRequired
		t.Approval = toolbroker.ApprovalNone
		t.Interactive = true
		return t
	}
	tools := []toolbroker.Tool{
		common(toolbroker.Tool{
			Name:  ToolSchedule,
			Title: "Schedule a follow-up",
			Description: "Run mux again later with the user's own words, when the user asks: \"remind me in 2 hours to…\", " +
				"\"tomorrow at 9:00, …\", \"every weekday at 8, …\". Pass the time as structured fields, never as text. " +
				"instruction must be the user's exact words from their message. The follow-up runs as a background turn: " +
				"it reads and reports, and anything that needs the user's approval waits for their tap.",
			Input: json.RawMessage(scheduleSchema),
			Run: func(ctx context.Context, c *toolbroker.Call) (*toolbroker.Result, error) {
				text, err := interactive(c)
				if err != nil {
					return nil, err
				}
				var in struct {
					ProfileID string `json:"profile_id"`
					RequestID string `json:"request_id"`
					Request
				}
				if err := c.Decode(&in); err != nil {
					return nil, err
				}
				f, err := svc.Create(ctx, c.Profile, c.SessionID, text, in.Request)
				return answer(f, "scheduled", err)
			},
		}),
		common(toolbroker.Tool{
			Name:        ToolList,
			Title:       "List follow-ups",
			Description: "List the user's active scheduled follow-ups: ID, next run, time zone, recurrence and exact instruction.",
			Input:       json.RawMessage(listSchema),
			Run: func(ctx context.Context, c *toolbroker.Call) (*toolbroker.Result, error) {
				if _, err := interactive(c); err != nil {
					return nil, err
				}
				list, err := svc.List(ctx, c.Profile)
				if err != nil {
					return nil, err
				}
				views := make([]View, 0, len(list))
				for _, f := range list {
					views = append(views, ViewOf(f))
				}
				zone, now := svc.NowLocal()
				res := &toolbroker.Result{}
				_ = res.SetData(map[string]any{"followups": views, "zone": zone, "now_local": now})
				return res, nil
			},
		}),
		common(toolbroker.Tool{
			Name:  ToolEdit,
			Title: "Change a follow-up",
			Description: "Change a scheduled follow-up's time, recurrence or instruction when the user asks. A new instruction " +
				"must be the user's exact words from this message. A changed time keeps the follow-up's own time zone.",
			Input: json.RawMessage(editSchema),
			Run: func(ctx context.Context, c *toolbroker.Call) (*toolbroker.Result, error) {
				text, err := interactive(c)
				if err != nil {
					return nil, err
				}
				var in struct {
					ProfileID   string  `json:"profile_id"`
					RequestID   string  `json:"request_id"`
					ID          string  `json:"id"`
					Instruction *string `json:"instruction"`
					When
				}
				if err := c.Decode(&in); err != nil {
					return nil, err
				}
				f, err := svc.EditFromChat(ctx, c.Profile, in.ID, text, Edit{Instruction: in.Instruction, When: in.When})
				return answer(f, "edited", err)
			},
		}),
		common(toolbroker.Tool{
			Name:        ToolCancel,
			Title:       "Cancel a follow-up",
			Description: "Cancel a scheduled follow-up by ID when the user asks.",
			Input:       json.RawMessage(idSchema),
			Run: func(ctx context.Context, c *toolbroker.Call) (*toolbroker.Result, error) {
				if _, err := interactive(c); err != nil {
					return nil, err
				}
				var in struct {
					ProfileID string `json:"profile_id"`
					RequestID string `json:"request_id"`
					ID        string `json:"id"`
				}
				if err := c.Decode(&in); err != nil {
					return nil, err
				}
				f, err := svc.Cancel(ctx, c.Profile, in.ID)
				return answer(f, "cancelled", err)
			},
		}),
	}
	for _, t := range tools {
		if err := b.Register(toolbroker.RegistryMux, t); err != nil {
			return err
		}
	}
	return nil
}
